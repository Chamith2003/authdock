-- Check exactly this execution's target. No grants on audit data for Go.
BEGIN;
SELECT set_config('authdock.run_id', :'run_id', true);
DO $$
DECLARE
    target uuid := current_setting('authdock.run_id')::uuid;
    actor uuid := '52000000-0000-4000-8000-000000000001';
    race uuid;
    revoked uuid;
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'lifecycle verification requires authdock_tx_test';
    END IF;
    PERFORM set_config('app.tenant_id', target::text, true);
    IF NOT EXISTS (
        SELECT FROM public.tenants
        WHERE id=target AND slug='m52-' || target::text AND name='Concurrent'
            AND status='active' AND created_at='2020-01-01 00:00:00+00'
    ) THEN
        RAISE EXCEPTION 'wrong final tenant metadata or missing test run';
    END IF;
    IF NOT (SELECT count(*)=7
        AND count(*) FILTER (WHERE action='tenant.updated')=3
        AND count(*) FILTER (WHERE action='tenant.suspended')=2
        AND count(*) FILTER (WHERE action='tenant.reactivated')=2
        AND bool_and(operator_id=actor AND isfinite(occurred_at))
        FROM platform.audit_events WHERE tenant_id=target)
    THEN
        RAISE EXCEPTION 'missing, duplicate or incorrect lifecycle events';
    END IF;
    IF (SELECT count(*) FROM public.users WHERE tenant_id=target AND status='suspended') <> 1
       OR (SELECT count(*) FROM public.applications WHERE tenant_id=target AND NOT enabled) <> 1
       OR (SELECT count(*) FROM public.memberships WHERE tenant_id=target AND NOT enabled) <> 1
       OR (SELECT count(*) FROM public.roles WHERE tenant_id=target) <> 3
       OR (SELECT count(*) FROM public.member_roles WHERE tenant_id=target) <> 6
       OR (SELECT count(*) FROM public.permissions WHERE tenant_id=target) <> 4
       OR (SELECT count(*) FROM public.role_permissions WHERE tenant_id=target) <> 3 THEN
        RAISE EXCEPTION 'unexpected changes to tenant-local state';
    END IF;
    SELECT race_id, revoke_id INTO STRICT race, revoked FROM authdock_test.runs WHERE id=target;
    PERFORM set_config('app.tenant_id', race::text, true);
    IF NOT EXISTS (SELECT FROM public.tenants WHERE id=race AND slug='m52-race-' || target::text
                   AND name='Race' AND status='active')
       OR (SELECT count(*) FROM platform.audit_events WHERE tenant_id=race) <> 12 THEN
        RAISE EXCEPTION 'wrong concurrency state or event count';
    END IF;
    FOR round IN 101..103 LOOP
        IF NOT (SELECT count(*)=4 AND count(*) FILTER (WHERE action='tenant.suspended')=2
                AND count(*) FILTER (WHERE action='tenant.reactivated')=2 AND bool_and(isfinite(occurred_at))
                FROM platform.audit_events WHERE tenant_id=race
                  AND operator_id=('52000000-0000-4000-8000-' || lpad(round::text,12,'0'))::uuid) THEN
            RAISE EXCEPTION 'unexpected audit actions in concurrency round';
        END IF;
    END LOOP;
    PERFORM set_config('app.tenant_id', revoked::text, true);
    IF NOT EXISTS (SELECT FROM public.tenants WHERE id=revoked AND slug='m52-revoke-' || target::text
                   AND name='Revocation' AND status='active')
       OR NOT (SELECT count(*)=2 AND count(*) FILTER (WHERE action='tenant.suspended')=1
               AND count(*) FILTER (WHERE action='tenant.reactivated')=1
               AND bool_and(operator_id='52000000-0000-4000-8000-000000000002' AND isfinite(occurred_at))
               FROM platform.audit_events WHERE tenant_id=revoked) THEN
        RAISE EXCEPTION 'wrong revocation state or audit trail';
    END IF;
    RAISE NOTICE 'PASS: current lifecycle run, 7 baseline + 12 concurrency + 2 revocation events';
END $$;
COMMIT;
