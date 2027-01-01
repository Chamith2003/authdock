-- Test administrator only. Restore is idempotent, including on a failed run.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SELECT set_config('authdock.run_id', :'run_id', true) AS run \gset
SELECT set_config('authdock.grant_step', :'grant_step', true) AS step \gset
DO $$
DECLARE
    run uuid := current_setting('authdock.run_id')::uuid;
    target uuid;
    app uuid;
    reader uuid;
    perm uuid;
    state text;
BEGIN
    SELECT revoke_id INTO STRICT target FROM authdock_test.runs WHERE id = run;
    PERFORM set_config('app.tenant_id', target::text, true);
    SELECT t.status, a.id, r.id, p.id INTO STRICT state, app, reader, perm
        FROM public.tenants t JOIN public.applications a ON a.tenant_id = t.id
        JOIN public.roles r ON (r.tenant_id,r.app_id) = (t.id,a.id)
        JOIN public.permissions p ON (p.tenant_id,p.app_id) = (t.id,a.id)
        WHERE t.id = target AND t.slug = 'm52-revoke-' || run::text
          AND a.audience = 'export-api' AND r.code = 'reader' AND p.code = 'item:export';
    CASE current_setting('authdock.grant_step')
        WHEN 'revoke' THEN
            IF state <> 'suspended' THEN RAISE EXCEPTION 'expected suspended fixture'; END IF;
            DELETE FROM public.role_permissions
                WHERE (tenant_id,app_id,role_id,permission_id) = (target,app,reader,perm);
            IF NOT FOUND THEN RAISE EXCEPTION 'missing independent grant'; END IF;
        WHEN 'restore' THEN
            INSERT INTO public.role_permissions VALUES (target,app,reader,perm) ON CONFLICT DO NOTHING;
        ELSE RAISE EXCEPTION 'invalid grant step';
    END CASE;
END $$;
COMMIT;
