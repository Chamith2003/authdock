-- Once per database after 005. The executor receives only function access.
BEGIN;
GRANT USAGE ON SCHEMA public, platform TO authdock_invitation_owner;
-- Locking requires UPDATE on one column. Refuse any actual tenant rewrite.
GRANT SELECT (id,status), UPDATE (status) ON public.tenants TO authdock_invitation_owner;
CREATE POLICY invitation_lock_only ON public.tenants AS RESTRICTIVE
    FOR UPDATE TO authdock_invitation_owner USING (true) WITH CHECK (false);
GRANT SELECT (tenant_id) ON public.tenant_admins TO authdock_invitation_owner;
GRANT SELECT (tenant_id,id,purpose,invite_email,issued_at,expires_at,revoked_at,retired_at,consumed_at),
      INSERT (tenant_id,id,purpose,invite_email,secret_digest,issued_at,expires_at),
      UPDATE (retired_at,revoked_at) ON public.action_tokens TO authdock_invitation_owner;
CREATE POLICY invitation_purpose ON public.action_tokens AS RESTRICTIVE
    FOR ALL TO authdock_invitation_owner USING (purpose='owner_invite') WITH CHECK (purpose='owner_invite');
GRANT INSERT (tenant_id,operator_id,invitation_id,action,occurred_at)
    ON platform.audit_events TO authdock_invitation_owner;
GRANT CREATE ON SCHEMA platform TO authdock_invitation_owner;
ALTER FUNCTION platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer) OWNER TO authdock_invitation_owner;
REVOKE CREATE ON SCHEMA platform FROM authdock_invitation_owner;
ALTER FUNCTION platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer) SECURITY DEFINER;
GRANT USAGE ON SCHEMA platform TO authdock_inviter;
GRANT EXECUTE ON FUNCTION platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer) TO authdock_inviter;
COMMIT;
