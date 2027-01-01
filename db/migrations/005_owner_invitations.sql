-- No legacy owner enrollment was implemented in 001. Refuse an ambiguous
-- upgrade rather than discard or reinterpret a user-bound owner credential.
BEGIN;
ALTER TABLE public.action_tokens
    -- The composite user FK is skipped when user_id is NULL. Keep the
    -- tenant reference mandatory even before a user exists.
    ADD CONSTRAINT action_tokens_tenant_fk FOREIGN KEY (tenant_id) REFERENCES public.tenants(id),
    ALTER COLUMN user_id DROP NOT NULL,
    ADD COLUMN invite_email text,
    ADD COLUMN issued_at timestamptz,
    ADD COLUMN revoked_at timestamptz,
    ADD COLUMN retired_at timestamptz,
    ADD CONSTRAINT action_token_purpose_fields CHECK (
        CASE WHEN purpose = 'owner_invite' THEN
            user_id IS NULL AND invite_email IS NOT NULL AND issued_at IS NOT NULL
            AND isfinite(issued_at) AND isfinite(expires_at) AND expires_at > issued_at
            AND octet_length(secret_digest) = 32
            AND num_nonnulls(revoked_at,retired_at,consumed_at) <= 1
            AND octet_length(invite_email) <= 254
            AND octet_length(split_part(invite_email,'@',1)) BETWEEN 1 AND 64
            AND invite_email COLLATE "C" ~ '^[a-z0-9!#$%&''*+/=?^_{|}~@.-]+$'
            AND invite_email COLLATE "C" ~ '^[^@.]+([.][^@.]+)*@[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?([.][a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'
        ELSE user_id IS NOT NULL AND invite_email IS NULL AND issued_at IS NULL
            AND revoked_at IS NULL AND retired_at IS NULL END
    );

-- Expiry is evaluated after locking. Retire expired rows before inserting.
CREATE UNIQUE INDEX one_open_owner_invitation ON public.action_tokens (tenant_id)
    WHERE purpose='owner_invite' AND consumed_at IS NULL
      AND revoked_at IS NULL AND retired_at IS NULL;

ALTER TABLE platform.audit_events
    ADD COLUMN invitation_id uuid,
    ADD FOREIGN KEY (tenant_id, invitation_id) REFERENCES public.action_tokens(tenant_id,id),
    DROP CONSTRAINT audit_events_action_check,
    ADD CONSTRAINT audit_events_action_check CHECK (
        (invitation_id IS NULL AND action IN ('tenant.created','tenant.updated','tenant.suspended','tenant.reactivated'))
        OR (invitation_id IS NOT NULL AND action IN ('owner_invitation.issued','owner_invitation.revoked','owner_invitation.reissued'))
    );

CREATE FUNCTION platform.owner_invitation(
    p_operator uuid, p_tenant uuid, p_operation text, p_id uuid,
    p_email text, p_digest bytea, p_seconds integer
) RETURNS TABLE (
    invitation_id uuid, invitation_state text, issued timestamptz, expires timestamptz,
    usable boolean, changed boolean, recipient text
)
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
SET app.tenant_id = ''
AS $$
DECLARE
    active boolean;
    owned boolean;
    stamp timestamptz;
    mailbox text;
    creating boolean := p_operation IN ('owner_invitation:issue','owner_invitation:reissue');
    action_name text;
    zero_id constant uuid := '00000000-0000-0000-0000-000000000000';
BEGIN
    IF p_operator IS NULL OR p_operator=zero_id OR p_tenant IS NULL OR p_tenant=zero_id
       OR p_operation IS NULL OR p_operation NOT IN ('owner_invitation:issue','owner_invitation:read',
          'owner_invitation:revoke','owner_invitation:reissue')
       OR (p_operation='owner_invitation:issue') <> (p_id IS NULL)
       OR (p_operation='owner_invitation:issue') <> (p_email IS NOT NULL)
       OR p_id IS NOT DISTINCT FROM zero_id
       OR (creating AND (p_digest IS NULL OR octet_length(p_digest)<>32
                         OR p_seconds IS NULL OR p_seconds NOT BETWEEN 1 AND 604800))
       OR (NOT creating AND (p_digest IS NOT NULL OR p_seconds IS NOT NULL)) THEN
        RAISE EXCEPTION 'invalid invitation operation' USING ERRCODE='22023';
    END IF;
    PERFORM set_config('app.tenant_id', p_tenant::text, true);
    -- Same first lock as lifecycle changes and future owner acceptance.
    SELECT t.status='active' INTO active FROM public.tenants t
        WHERE t.id=p_tenant FOR NO KEY UPDATE;
    IF NOT FOUND THEN RAISE EXCEPTION 'missing tenant' USING ERRCODE='AD501'; END IF;
    stamp := clock_timestamp();
    owned := EXISTS (SELECT FROM public.tenant_admins a WHERE a.tenant_id=p_tenant);
    IF creating AND NOT active THEN RAISE EXCEPTION 'tenant suspended' USING ERRCODE='AD502'; END IF;
    IF creating AND owned THEN RAISE EXCEPTION 'owner exists' USING ERRCODE='AD503'; END IF;
    changed := false;
    recipient := '';

    IF p_operation='owner_invitation:issue' THEN
        IF EXISTS (SELECT FROM public.action_tokens x WHERE x.tenant_id=p_tenant
            AND x.purpose='owner_invite' AND x.revoked_at IS NULL AND x.retired_at IS NULL
            AND x.consumed_at IS NULL AND x.expires_at>stamp) THEN
            RAISE EXCEPTION 'invitation pending' USING ERRCODE='AD504';
        END IF;
        mailbox := p_email;
        action_name := 'owner_invitation.issued';
    ELSE
        SELECT x.id,x.invite_email,x.issued_at,x.expires_at,
            CASE WHEN x.consumed_at IS NOT NULL THEN 'consumed'
                 WHEN x.revoked_at IS NOT NULL THEN 'revoked'
                 WHEN x.expires_at<=coalesce(x.retired_at,stamp) THEN 'expired'
                 WHEN x.retired_at IS NOT NULL THEN 'replaced'
                 ELSE 'pending' END
        INTO invitation_id,mailbox,issued,expires,invitation_state
        FROM public.action_tokens x
        WHERE x.tenant_id=p_tenant AND x.id=p_id AND x.purpose='owner_invite';
        IF NOT FOUND THEN RAISE EXCEPTION 'missing invitation' USING ERRCODE='AD505'; END IF;
        usable := active AND NOT owned AND invitation_state='pending';
        IF p_operation='owner_invitation:read' OR
           (p_operation='owner_invitation:revoke' AND invitation_state='revoked') THEN
            RETURN NEXT;
            RETURN;
        END IF;
        IF invitation_state<>'pending' THEN
            RAISE EXCEPTION 'stale invitation' USING ERRCODE='AD506';
        END IF;
        action_name := 'owner_invitation.reissued';
    END IF;

    IF creating THEN
        UPDATE public.action_tokens x SET retired_at=stamp
            WHERE x.tenant_id=p_tenant AND x.purpose='owner_invite' AND x.consumed_at IS NULL
            AND x.revoked_at IS NULL AND x.retired_at IS NULL;
        invitation_id := gen_random_uuid();
        issued := stamp;
        expires := stamp + make_interval(secs => p_seconds);
        invitation_state := 'pending';
        usable := true;
        recipient := mailbox;
        INSERT INTO public.action_tokens(tenant_id,id,purpose,invite_email,secret_digest,issued_at,expires_at)
            VALUES (p_tenant,invitation_id,'owner_invite',mailbox,p_digest,issued,expires);
    ELSE
        UPDATE public.action_tokens x SET revoked_at=stamp
            WHERE x.tenant_id=p_tenant AND x.id=p_id AND x.purpose='owner_invite';
        invitation_state := 'revoked';
        usable := false;
        action_name := 'owner_invitation.revoked';
    END IF;
    changed := true;
    INSERT INTO platform.audit_events (tenant_id,operator_id,invitation_id,action,occurred_at)
        VALUES (p_tenant,p_operator,invitation_id,action_name,stamp);
    RETURN NEXT;
END;
$$;
REVOKE ALL ON FUNCTION platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer) FROM PUBLIC;
COMMIT;
