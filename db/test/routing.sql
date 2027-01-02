-- One session, synthetic cases only. Injected drift and every fixture roll back.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SET LOCAL lock_timeout='3s';
SET LOCAL statement_timeout='15s';
CREATE TEMP TABLE clients (dummy boolean);
CREATE TEMP TABLE client_tenants (dummy boolean);
CREATE FUNCTION pg_temp.expect_route(key_id uuid, expected_tenant uuid, expected_app uuid)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    prior text := nullif(current_setting('app.tenant_id',true),'');
    original text := current_setting('row_security');
    mode text;
    got record;
    matches integer;
BEGIN
    IF current_user<>'authdock_test_router' THEN RAISE EXCEPTION 'expected router'; END IF;
    FOREACH mode IN ARRAY ARRAY['on','off'] LOOP
        PERFORM set_config('row_security',mode,true);
        matches := 0;
        FOR got IN SELECT * FROM routing.resolve_client(key_id) LOOP
            matches := matches+1;
            IF (got.tenant_id,got.app_id) IS DISTINCT FROM (expected_tenant,expected_app) THEN
                RAISE EXCEPTION 'incorrect route';
            END IF;
        END LOOP;
        IF matches<>(expected_tenant IS NOT NULL)::int OR current_setting('row_security')<>mode
           OR nullif(current_setting('app.tenant_id',true),'') IS DISTINCT FROM prior THEN
            RAISE EXCEPTION 'incorrect routing cardinality or caller scope';
        END IF;
    END LOOP;
    PERFORM set_config('row_security',original,true);
END $$;
CREATE FUNCTION pg_temp.nested_route(outer_id uuid, key_id uuid, expected_tenant uuid, expected_app uuid)
RETURNS void LANGUAGE plpgsql SET app.tenant_id='' AS $$
BEGIN
    PERFORM set_config('app.tenant_id',outer_id::text,true);
    PERFORM pg_temp.expect_route(key_id,expected_tenant,expected_app);
END $$;

DO $$
DECLARE
    a uuid := gen_random_uuid(); b uuid := gen_random_uuid(); app uuid := gen_random_uuid();
    sibling uuid := gen_random_uuid(); web uuid := gen_random_uuid(); mobile uuid := gen_random_uuid();
    pos uuid := gen_random_uuid(); other uuid := gen_random_uuid(); spare uuid := gen_random_uuid();
    zero_id uuid := '00000000-0000-0000-0000-000000000000';
    cmd text; target record; violated text;
    baseline bigint := (SELECT count(*) FROM platform.audit_events);
BEGIN
    INSERT INTO public.tenants(id,slug,name) VALUES (a,'rt-'||a,'A'),(b,'rt-'||b,'B');
    INSERT INTO public.applications(tenant_id,id,name,audience) VALUES
        (a,app,'Web','shared-api'),(a,sibling,'POS','pos-api'),(b,app,'Other','shared-api');

    -- Exercise source writes with neither registry rights nor an RLS bypass.
    CREATE ROLE authdock_client_probe NOLOGIN;
    GRANT SELECT,INSERT,UPDATE,DELETE ON public.clients TO authdock_client_probe;
    SET LOCAL ROLE authdock_client_probe;
    PERFORM set_config('app.tenant_id',a::text,true);
    INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri) VALUES
        (a,app,web,'https://web.test'),(a,app,mobile,'https://mobile.test'),(a,sibling,pos,'https://pos.test');
    BEGIN
        INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
            VALUES (b,app,other,'https://other.test');
        RAISE EXCEPTION 'cross-tenant insert';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    PERFORM set_config('app.tenant_id',b::text,true);
    INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
        VALUES (b,app,other,'https://other.test');
    IF (SELECT count(*) FROM public.clients)<>1 THEN RAISE EXCEPTION 'scoped client read'; END IF;
    PERFORM set_config('app.tenant_id','',true);
    IF EXISTS (SELECT FROM public.clients) THEN RAISE EXCEPTION 'unscoped client read'; END IF;
    RESET ROLE;
    IF (SELECT count(*) FROM routing.client_tenants m JOIN public.clients c USING (client_id,tenant_id)
        WHERE c.tenant_id IN (a,b))<>4 THEN RAISE EXCEPTION 'registration mismatch'; END IF;

    SET LOCAL ROLE authdock_routing_owner;
    IF EXISTS (SELECT client_id FROM public.clients) THEN RAISE EXCEPTION 'unscoped owner read'; END IF;
    PERFORM set_config('app.tenant_id',b::text,true);
    IF (SELECT count(client_id) FROM public.clients)<>1 OR
       NOT EXISTS (SELECT client_id FROM public.clients WHERE client_id=other) THEN
        RAISE EXCEPTION 'lookup owner escaped RLS';
    END IF;
    PERFORM set_config('app.tenant_id','',true);
    RESET ROLE;
    BEGIN
        INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
            VALUES (a,app,zero_id,'https://invalid.test');
        RAISE EXCEPTION 'zero client key';
    EXCEPTION WHEN check_violation THEN
        GET STACKED DIAGNOSTICS violated=CONSTRAINT_NAME;
        IF violated<>'client_tenants_client_id_check' THEN RAISE; END IF;
    END;
    SET LOCAL ROLE authdock_test_router;
    PERFORM pg_temp.expect_route(web,a,app);
    PERFORM pg_temp.expect_route(mobile,a,app);
    PERFORM pg_temp.expect_route(pos,a,sibling);
    PERFORM set_config('app.tenant_id',a::text,true);
    PERFORM pg_temp.expect_route(other,b,app);
    PERFORM pg_temp.expect_route(NULL,NULL,NULL);
    PERFORM pg_temp.expect_route(zero_id,NULL,NULL);
    PERFORM pg_temp.expect_route(spare,NULL,NULL);
    PERFORM pg_temp.nested_route(b,web,a,app);
    IF current_setting('app.tenant_id')::uuid IS DISTINCT FROM a THEN RAISE EXCEPTION 'nested leak'; END IF;
    RESET ROLE;
    -- The candidate read still succeeds. Only the scoped join needs this column.
    -- The exception subtransaction restores the grant, role and outer settings.
    BEGIN
        REVOKE SELECT (enabled) ON public.clients FROM authdock_routing_owner;
        SET LOCAL ROLE authdock_test_router;
        PERFORM routing.resolve_client(other);
        RAISE EXCEPTION 'expected scoped read to error';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    SET LOCAL ROLE authdock_test_router;
    IF current_setting('app.tenant_id')::uuid IS DISTINCT FROM a THEN RAISE EXCEPTION 'exception leak'; END IF;
    PERFORM pg_temp.expect_route(other,b,app);
    RESET ROLE;

    PERFORM set_config('app.tenant_id',b::text,true);
    UPDATE public.clients SET enabled=false WHERE client_id=mobile;
    UPDATE public.applications SET enabled=false WHERE tenant_id=a AND id=sibling;
    UPDATE public.tenants SET status='suspended' WHERE id=a;
    SET LOCAL ROLE authdock_test_router;
    PERFORM pg_temp.expect_route(web,NULL,NULL);
    PERFORM pg_temp.expect_route(other,b,app);
    RESET ROLE;
    UPDATE public.tenants SET status='active' WHERE id=a;
    SET LOCAL ROLE authdock_test_router;
    PERFORM pg_temp.expect_route(web,a,app);
    PERFORM pg_temp.expect_route(mobile,NULL,NULL);
    PERFORM pg_temp.expect_route(pos,NULL,NULL);
    RESET ROLE;
    UPDATE public.clients SET enabled=true WHERE client_id=mobile;
    UPDATE public.applications SET enabled=true WHERE tenant_id=a AND id=sibling;
    SET LOCAL ROLE authdock_test_router;
    PERFORM pg_temp.expect_route(mobile,a,app);
    PERFORM pg_temp.expect_route(pos,a,sibling);
    RESET ROLE;

    FOREACH cmd IN ARRAY ARRAY['client_id=$2','tenant_id=$3','app_id=$4'] LOOP
        BEGIN
            EXECUTE 'UPDATE public.clients SET '||cmd||' WHERE client_id=$1' USING web,spare,b,sibling;
            RAISE EXCEPTION 'mutable identity';
        EXCEPTION WHEN SQLSTATE 'AD601' THEN NULL;
        END;
    END LOOP;
    BEGIN
        DELETE FROM public.clients WHERE client_id=web;
        RAISE EXCEPTION 'simulated later failure' USING ERRCODE='AD699';
    EXCEPTION WHEN SQLSTATE 'AD699' THEN NULL;
    END;
    IF NOT EXISTS (SELECT FROM public.clients JOIN routing.client_tenants USING (client_id,tenant_id)
                   WHERE client_id=web) THEN RAISE EXCEPTION 'delete rollback'; END IF;
    SET LOCAL ROLE authdock_client_probe;
    PERFORM set_config('app.tenant_id',a::text,true);
    DELETE FROM public.clients WHERE client_id=mobile;
    RESET ROLE;
    IF NOT EXISTS (SELECT FROM routing.client_tenants WHERE client_id=mobile AND tenant_id IS NULL)
       OR NOT EXISTS (SELECT FROM routing.client_tenants WHERE client_id=web AND tenant_id=a) THEN
        RAISE EXCEPTION 'incorrect retirement';
    END IF;
    FOR target IN SELECT * FROM (VALUES (a,app),(a,sibling),(b,app)) v(t,x) LOOP
        BEGIN
            INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri)
                VALUES (target.t,target.x,mobile,'https://reuse.test');
            RAISE EXCEPTION 'retired key reused';
        EXCEPTION WHEN unique_violation THEN
            GET STACKED DIAGNOSTICS violated=CONSTRAINT_NAME;
            IF violated<>'client_tenants_pkey' THEN RAISE; END IF;
        END;
    END LOOP;
    IF EXISTS (SELECT FROM public.clients WHERE client_id=mobile) THEN RAISE EXCEPTION 'partial insert'; END IF;
    SET LOCAL ROLE authdock_test_router;
    PERFORM pg_temp.expect_route(mobile,NULL,NULL);
    RESET ROLE;
    FOREACH cmd IN ARRAY ARRAY['UPDATE routing.client_tenants SET client_id=$3 WHERE client_id=$1',
        'UPDATE routing.client_tenants SET tenant_id=$4 WHERE client_id=$1',
        'UPDATE routing.client_tenants SET tenant_id=$4 WHERE client_id=$2',
        'DELETE FROM routing.client_tenants WHERE client_id=$2',
        'TRUNCATE public.clients','TRUNCATE routing.client_tenants'] LOOP
        BEGIN
            EXECUTE cmd USING web,mobile,spare,b;
            RAISE EXCEPTION 'reservation guard bypass';
        EXCEPTION WHEN SQLSTATE 'AD603' THEN NULL;
        END;
    END LOOP;

    -- Installer-only corruption simulation. Each subtransaction rolls back its DDL too.
    FOREACH cmd IN ARRAY ARRAY['DELETE FROM routing.client_tenants WHERE client_id=$1',
        'UPDATE routing.client_tenants SET tenant_id=$2 WHERE client_id=$1',
        'UPDATE routing.client_tenants SET tenant_id=NULL WHERE client_id=$1'] LOOP
        BEGIN
            ALTER TABLE routing.client_tenants DISABLE TRIGGER guard_reservation;
            EXECUTE cmd USING web,b;
            ALTER TABLE routing.client_tenants ENABLE TRIGGER guard_reservation;
            SET LOCAL ROLE authdock_test_router;
            PERFORM set_config('app.tenant_id',spare::text,true);
            PERFORM pg_temp.expect_route(web,NULL,NULL);
            RESET ROLE;
            BEGIN
                UPDATE public.clients SET enabled=false WHERE client_id=web;
                RAISE EXCEPTION 'drift accepted on update';
            EXCEPTION WHEN SQLSTATE 'AD602' THEN NULL;
            END;
            BEGIN
                DELETE FROM public.clients WHERE client_id=web;
                RAISE EXCEPTION 'drift accepted on delete';
            EXCEPTION WHEN SQLSTATE 'AD602' THEN NULL;
            END;
            IF NOT EXISTS (SELECT FROM public.clients WHERE client_id=web AND enabled) THEN
                RAISE EXCEPTION 'partial mutation';
            END IF;
            RAISE EXCEPTION 'restore fixture' USING ERRCODE='AD699';
        EXCEPTION WHEN SQLSTATE 'AD699' THEN NULL;
        END;
    END LOOP;
    -- A later tombstone conflict must undo the earlier insert and its mapping.
    BEGIN
        INSERT INTO public.clients(tenant_id,app_id,client_id,redirect_uri) VALUES
            (a,app,spare,'https://batch.test'),(b,app,mobile,'https://reserved.test');
        RAISE EXCEPTION 'mixed batch reused a key';
    EXCEPTION WHEN unique_violation THEN
        GET STACKED DIAGNOSTICS violated=CONSTRAINT_NAME;
        IF violated<>'client_tenants_pkey' THEN RAISE; END IF;
    END;
    IF EXISTS (SELECT FROM public.clients WHERE client_id IN (spare,mobile))
       OR EXISTS (SELECT FROM routing.client_tenants WHERE client_id=spare)
       OR NOT EXISTS (SELECT FROM routing.client_tenants WHERE client_id=mobile AND tenant_id IS NULL)
    THEN RAISE EXCEPTION 'partial batch'; END IF;

    UPDATE public.clients SET enabled=false WHERE client_id IN (web,pos);
    IF (SELECT count(*) FROM public.clients JOIN routing.client_tenants USING (client_id,tenant_id)
        WHERE client_id IN (web,pos) AND tenant_id=a AND NOT enabled)<>2
    THEN RAISE EXCEPTION 'batch update'; END IF;
    DELETE FROM public.clients WHERE client_id IN (web,pos);
    IF EXISTS (SELECT FROM public.clients WHERE client_id IN (web,pos))
       OR (SELECT count(*) FROM routing.client_tenants WHERE client_id IN (web,pos) AND tenant_id IS NULL)<>2
       OR NOT EXISTS (SELECT FROM public.clients JOIN routing.client_tenants USING (client_id,tenant_id)
                      WHERE client_id=other AND tenant_id=b AND enabled)
    THEN RAISE EXCEPTION 'batch retirement or unrelated tenant change'; END IF;
    IF (SELECT count(*) FROM platform.audit_events)<>baseline THEN RAISE EXCEPTION 'unexpected audit'; END IF;
END $$;
ROLLBACK;
SELECT 'PASS routing lifecycle';
