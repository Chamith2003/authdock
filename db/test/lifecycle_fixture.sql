-- Administrator only. The run UUID is also the fixture tenant ID. A collision
-- aborts setup, so tests never reset or mutate an earlier run's directory.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SELECT set_config('authdock.run_id', :'run_id', true);
DO $$
DECLARE
    target uuid := current_setting('authdock.run_id')::uuid;
    member_id uuid;
    paused_id uuid;
    app uuid;
    reader uuid;
    perm uuid;
    api text;
    race_id uuid;
    revoke_id uuid;
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'lifecycle fixtures require authdock_tx_test';
    END IF;
    INSERT INTO authdock_test.runs (id) VALUES (target)
        RETURNING runs.race_id, runs.revoke_id INTO race_id, revoke_id;
    PERFORM set_config('app.tenant_id', race_id::text, true);
    INSERT INTO public.tenants (id, slug, name)
        VALUES (race_id, 'm52-race-' || target::text, 'Race');
    PERFORM set_config('app.tenant_id', target::text, true);
    INSERT INTO public.tenants (id, slug, name, created_at)
        VALUES (target, 'm52-' || target::text, 'Lifecycle', '2020-01-01 00:00:00+00');
    -- Global subject IDs must also be distinct across repeated runs.
    member_id := gen_random_uuid();
    paused_id := gen_random_uuid();
    INSERT INTO public.users(tenant_id,id,email,display_name,status,verified_at) VALUES
        (target,member_id,'member@example.test','Member','active',now()),
        (target,paused_id,'paused@example.test','Paused','suspended',now());
    FOREACH api IN ARRAY ARRAY['life-api','off-api','former-api'] LOOP
        app := gen_random_uuid();
        reader := gen_random_uuid();
        perm := gen_random_uuid();
        INSERT INTO public.applications (tenant_id,id,name,audience,enabled)
            VALUES (target,app,api,api,api <> 'off-api');
        INSERT INTO public.memberships(tenant_id,app_id,user_id,enabled) VALUES
            (target,app,member_id,api <> 'former-api'),(target,app,paused_id,true);
        INSERT INTO public.roles VALUES (target,app,reader,'reader');
        INSERT INTO public.member_roles VALUES (target,app,member_id,reader),(target,app,paused_id,reader);
        INSERT INTO public.permissions VALUES (target,app,perm,'item:read');
        INSERT INTO public.role_permissions VALUES (target,app,reader,perm);
        IF api = 'life-api' THEN
            perm := gen_random_uuid();
            INSERT INTO public.permissions VALUES (target,app,perm,'item:export');
            INSERT INTO public.role_permissions VALUES (target,app,reader,perm);
            DELETE FROM public.role_permissions WHERE tenant_id=target AND app_id=app
                AND role_id=reader AND permission_id=perm;
        END IF;
    END LOOP;

    -- This grant commits before the first real authorization check.
    PERFORM set_config('app.tenant_id', revoke_id::text, true);
    INSERT INTO public.tenants (id, slug, name)
        VALUES (revoke_id, 'm52-revoke-' || target::text, 'Revocation');
    member_id := gen_random_uuid();
    app := gen_random_uuid();
    reader := gen_random_uuid();
    perm := gen_random_uuid();
    INSERT INTO public.users(tenant_id,id,email,display_name,status,verified_at)
        VALUES (revoke_id,member_id,'reader@example.test','Reader','active',now());
    INSERT INTO public.applications (tenant_id,id,name,audience)
        VALUES (revoke_id,app,'Export','export-api');
    INSERT INTO public.memberships VALUES (revoke_id,app,member_id,true);
    INSERT INTO public.roles VALUES (revoke_id,app,reader,'reader');
    INSERT INTO public.member_roles VALUES (revoke_id,app,member_id,reader);
    INSERT INTO public.permissions VALUES (revoke_id,app,perm,'item:export');
    INSERT INTO public.role_permissions VALUES (revoke_id,app,reader,perm);
END $$;
COMMIT;
