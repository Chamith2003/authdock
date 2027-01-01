\set ON_ERROR_STOP on
BEGIN READ ONLY;
\ir require_destination.sql
SELECT set_config('authdock.run_id', :'run_id', true) AS run \gset
DO $$
DECLARE
    run uuid := current_setting('authdock.run_id')::uuid;
    c record;
    issues integer;
    suspensions integer;
    reactivations integer;
    replacements integer;
    revocations integer;
    open_count integer;
BEGIN
    IF (SELECT count(*) FROM authdock_test.invitation_cases WHERE run_id=run)<>10 THEN
        RAISE EXCEPTION 'missing current invitation fixtures';
    END IF;
    FOR c IN SELECT * FROM authdock_test.invitation_cases WHERE run_id=run LOOP
        PERFORM set_config('app.tenant_id',c.tenant_id::text,true);
        IF NOT EXISTS (SELECT FROM public.tenants WHERE id=c.tenant_id
            AND slug='m53-' || c.scenario || '-' || run::text
            AND status=CASE WHEN c.scenario='pause' THEN 'suspended' ELSE 'active' END)
           OR (SELECT count(*) FROM public.users WHERE tenant_id=c.tenant_id)<>(c.scenario='owned')::int
           OR (SELECT count(*) FROM public.tenant_admins WHERE tenant_id=c.tenant_id)<>(c.scenario='owned')::int
           OR EXISTS (SELECT FROM public.memberships WHERE tenant_id=c.tenant_id)
           OR EXISTS (SELECT FROM public.member_roles WHERE tenant_id=c.tenant_id)
           OR EXISTS (SELECT FROM public.permissions WHERE tenant_id=c.tenant_id) THEN
            RAISE EXCEPTION 'unexpected directory change';
        END IF;
        SELECT count(*) FILTER (WHERE action='owner_invitation.reissued'),
               count(*) FILTER (WHERE action='owner_invitation.revoked')
            INTO replacements,revocations FROM platform.audit_events WHERE tenant_id=c.tenant_id;
        SELECT i,s,r INTO STRICT issues,suspensions,reactivations FROM (VALUES
            ('basic',1,0,0), ('other',1,0,0), ('owned',0,0,0), ('expired',1,0,0),
            ('race',1,0,0), ('mixed',1,0,0), ('pause',1,3,2), ('wait',2,0,0),
            ('timeout',1,1,1), ('ordered',2,0,0)
        ) AS totals(scenario,i,s,r) WHERE scenario=c.scenario;
        IF (SELECT count(*) FROM platform.audit_events WHERE tenant_id=c.tenant_id
             AND action='owner_invitation.issued')<>issues
           OR (CASE WHEN c.scenario='mixed' THEN replacements+revocations<>1
                   ELSE replacements<>(c.scenario IN ('basic','race','other','ordered'))::int
                     OR revocations<>(c.scenario IN ('basic','race','pause','ordered'))::int END)
           OR (SELECT count(*) FROM platform.audit_events WHERE tenant_id=c.tenant_id
               AND action='tenant.suspended')<>suspensions
           OR (SELECT count(*) FROM platform.audit_events WHERE tenant_id=c.tenant_id
               AND action='tenant.reactivated')<>reactivations
           OR EXISTS (SELECT FROM platform.audit_events e WHERE e.tenant_id=c.tenant_id
                AND (operator_id<>'53000000-0000-4000-8000-000000000001' OR NOT isfinite(occurred_at)))
           OR (SELECT count(*) FROM platform.audit_events WHERE tenant_id=c.tenant_id AND invitation_id IS NULL)
                 <> suspensions+reactivations THEN
            RAISE EXCEPTION 'wrong invitation events or actor for %',c.scenario;
        END IF;
        SELECT count(*) FILTER (WHERE retired_at IS NULL AND revoked_at IS NULL)
            INTO open_count FROM public.action_tokens WHERE tenant_id=c.tenant_id;
        -- Reissue exchanges one open row for another. Only 'wait' retires
        -- an expired row issued in this run. The 'expired' seed predates it.
        IF open_count<>issues-revocations-(c.scenario='wait')::int
           OR open_count>1
           OR (SELECT count(*) FROM public.action_tokens WHERE tenant_id=c.tenant_id)
                  <> issues+replacements+(c.scenario='expired')::int
           OR EXISTS (
                SELECT FROM public.action_tokens x WHERE x.tenant_id=c.tenant_id AND (
                    x.purpose<>'owner_invite' OR lower(x.invite_email)<>'first.last+tag@example.test'
                    OR x.invite_email<>CASE WHEN x.id=run THEN 'first.last+tag@example.test'
                                           ELSE 'First.Last+Tag@Example.TEST' END
                    OR (c.scenario='wait' AND x.retired_at IS NOT NULL AND x.expires_at>x.retired_at)
                    OR (c.scenario='timeout' AND (x.expires_at>clock_timestamp()
                        OR NOT EXISTS (SELECT FROM platform.audit_events e WHERE e.tenant_id=c.tenant_id
                            AND action='tenant.suspended' AND occurred_at<x.expires_at)
                        OR NOT EXISTS (SELECT FROM platform.audit_events e WHERE e.tenant_id=c.tenant_id
                            AND action='tenant.reactivated' AND occurred_at>=x.expires_at)))
                    OR x.user_id IS NOT NULL OR x.consumed_at IS NOT NULL OR octet_length(x.secret_digest)<>32
                    OR (x.id=run AND (c.scenario<>'expired' OR x.retired_at IS NULL OR x.expires_at>x.retired_at))
                    OR (x.id<>run AND (SELECT count(*) FROM platform.audit_events e
                        WHERE (e.tenant_id,e.invitation_id)=(x.tenant_id,x.id)
                          AND e.action IN ('owner_invitation.issued','owner_invitation.reissued')
                          AND e.occurred_at=x.issued_at)<>1)
                    OR (SELECT count(*) FROM platform.audit_events e
                        WHERE (e.tenant_id,e.invitation_id)=(x.tenant_id,x.id)
                          AND e.action='owner_invitation.revoked' AND e.occurred_at=x.revoked_at)
                          <>(x.revoked_at IS NOT NULL)::int
                )) THEN
            RAISE EXCEPTION 'wrong invitation records or event links for %',c.scenario;
        END IF;
    END LOOP;
    RAISE NOTICE 'PASS: current run, 10 invitation tenants, 20 invitation events and 7 status changes';
END $$;
ROLLBACK;
