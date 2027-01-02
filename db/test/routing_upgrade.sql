-- Only the throwaway 006 installation created by routing_isolated.py.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
DO $$
DECLARE
    tenant uuid; app uuid := gen_random_uuid(); actor uuid := gen_random_uuid();
BEGIN
    IF to_regnamespace('routing') IS NOT NULL OR EXISTS (SELECT FROM public.tenants) THEN
        RAISE EXCEPTION 'expected empty pre-routing fixture';
    END IF;
    FOR n IN 1..3 LOOP
        tenant := platform.create_tenant(actor,'upgrade-'||n,'Upgrade');
        INSERT INTO public.users(tenant_id,email,display_name)
            VALUES (tenant,'synthetic@example.test','Existing');
        INSERT INTO public.applications(tenant_id,id,name,audience,enabled)
            VALUES (tenant,app,'Existing','shared-api',n<>2);
        INSERT INTO public.clients(tenant_id,app_id,redirect_uri,enabled)
            SELECT tenant,app,'https://upgrade.test',flag FROM unnest(ARRAY[true,false]) flag;
        PERFORM platform.owner_invitation(actor,tenant,'owner_invitation:issue',NULL,
            'Test@Example.test',sha256(uuid_send(gen_random_uuid())),3600);
        IF n=3 THEN PERFORM platform.change_tenant(actor,tenant,'tenant:suspend',NULL); END IF;
    END LOOP;
END $$;
COMMIT;
