\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SELECT set_config('authdock.run_id', :'run_id', true) AS run \gset
DO $$
DECLARE
    run uuid := current_setting('authdock.run_id')::uuid;
    target uuid;
    scenario text;
    member uuid;
BEGIN
    FOREACH scenario IN ARRAY ARRAY['basic','other','owned','expired','race','mixed','pause','wait','timeout','ordered'] LOOP
        target := gen_random_uuid();
        PERFORM set_config('app.tenant_id',target::text,true);
        INSERT INTO public.tenants (id,slug,name) VALUES (target,'m53-' || scenario || '-' || run::text,'Invitation');
        INSERT INTO authdock_test.invitation_cases VALUES (run,scenario,target);
        IF scenario='owned' THEN
            INSERT INTO public.users (tenant_id,email,display_name,status,verified_at)
                VALUES (target,'admin@example.test','Fixture','active',now()) RETURNING id INTO member;
            INSERT INTO public.tenant_admins VALUES (target,member);
        ELSIF scenario='expired' THEN
            INSERT INTO public.action_tokens (tenant_id,id,purpose,invite_email,secret_digest,issued_at,expires_at)
                VALUES (target,run,'owner_invite','first.last+tag@example.test',sha256(uuid_send(gen_random_uuid())),
                        now()-interval '2 days',now()-interval '1 day');
        END IF;
    END LOOP;
END $$;
COMMIT;
