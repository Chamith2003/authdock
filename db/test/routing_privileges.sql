-- No enduring grants, fixtures or role changes.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
SET LOCAL statement_timeout='15s';
DO $$
DECLARE
    actor regrole;
    obj record;
    allowed boolean;
    cmd text;
    lookup regprocedure := 'routing.resolve_client(uuid)';
    router regrole := 'authdock_test_router';
    owner_id regrole := 'authdock_routing_owner';
    writer regrole := 'authdock_routing_writer';
    maint regrole := 'authdock_routing_maintainer';
BEGIN
    IF (SELECT nspowner FROM pg_namespace WHERE oid='routing'::regnamespace) <> current_user::regrole
       OR (SELECT relowner FROM pg_class WHERE oid='routing.client_tenants'::regclass) <> current_user::regrole
       OR EXISTS (
           SELECT FROM (VALUES (lookup,owner_id,true),
               ('routing.register_client()'::regprocedure,writer,true),
               ('routing.maintain_client()'::regprocedure,maint,true),
               ('routing.guard_reservation()'::regprocedure,current_user::regrole,false)
           ) v(fn,owner,definer) JOIN pg_proc p ON p.oid=v.fn
           WHERE p.proowner<>v.owner OR p.prosecdef<>v.definer OR p.provolatile<>'v'
              OR p.proconfig IS DISTINCT FROM CASE WHEN v.fn=lookup THEN
                 ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id=','row_security=on']
                 ELSE ARRAY['search_path=pg_catalog, pg_temp'] END
       ) THEN RAISE EXCEPTION 'routing ownership or function configuration mismatch'; END IF;
    IF (SELECT count(*) FROM pg_class WHERE relnamespace='public'::regnamespace
        AND relkind='r' AND relrowsecurity AND relforcerowsecurity)<>14
       OR (SELECT array_agg(attname::text ORDER BY attnum) FROM pg_attribute
           WHERE attrelid='routing.client_tenants'::regclass AND attnum>0 AND NOT attisdropped)
           IS DISTINCT FROM ARRAY['client_id','tenant_id']
       OR EXISTS (SELECT FROM pg_proc p, LATERAL aclexplode(coalesce(p.proacl,acldefault('f',p.proowner))) g
                  WHERE pronamespace='routing'::regnamespace AND g.grantee=0)
       OR (SELECT count(*) FROM pg_auth_members WHERE member=router)<>1
       OR NOT EXISTS (SELECT FROM pg_auth_members m WHERE member=router AND roleid='authdock_router'::regrole
           AND NOT admin_option AND coalesce((to_jsonb(m)->>'set_option')::boolean,false)=false)
       OR EXISTS (SELECT FROM pg_auth_members WHERE roleid IN (owner_id,writer,maint,router)
                  OR (roleid='authdock_router'::regrole AND member<>router)) THEN
        RAISE EXCEPTION 'unexpected RLS, PUBLIC or membership';
    END IF;

    -- Compare every column and operation, including privileges from PUBLIC and groups.
    FOREACH actor IN ARRAY ARRAY[owner_id,writer,maint,'authdock_router'::regrole,router] LOOP
        IF EXISTS (SELECT FROM pg_roles WHERE oid=actor AND
              (rolsuper OR rolbypassrls OR rolreplication OR rolcreatedb OR rolcreaterole
               OR rolcanlogin<>(actor=router) OR rolinherit<>(actor=router)))
           OR (actor<>router AND EXISTS (SELECT FROM pg_auth_members WHERE member=actor))
           OR has_database_privilege(actor,current_database(),'CREATE')
           OR EXISTS (SELECT FROM pg_namespace WHERE nspname IN ('routing','public','platform','authdock_test')
                      AND has_schema_privilege(actor,oid,'CREATE'))
           OR has_parameter_privilege(actor,'session_replication_role','SET')
           OR EXISTS (SELECT FROM pg_class WHERE relnamespace IN ('routing'::regnamespace,'public'::regnamespace,
                      'platform'::regnamespace) AND relkind IN ('r','v')
                      AND (relowner=actor OR has_table_privilege(actor,oid,'DELETE,TRUNCATE,TRIGGER')))
           OR EXISTS (SELECT FROM pg_proc WHERE pronamespace='platform'::regnamespace
                      AND has_function_privilege(actor,oid,'EXECUTE')) THEN
            RAISE EXCEPTION 'excessive role privileges for %',actor;
        END IF;
        FOR obj IN SELECT c.oid, n.nspname||'.'||c.relname AS rel, a.attname AS col, op
            FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
            JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped
            CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','REFERENCES']) op
            WHERE n.nspname IN ('public','platform','routing','authdock_test') AND c.relkind IN ('r','v')
        LOOP
            allowed := (actor=owner_id AND obj.op='SELECT' AND (
                obj.rel='routing.client_tenants'
                OR (obj.rel='public.clients' AND obj.col IN ('client_id','tenant_id','app_id','enabled'))
                OR (obj.rel='public.applications' AND obj.col IN ('tenant_id','id','enabled'))
                OR (obj.rel='public.tenants' AND obj.col IN ('id','status'))))
                OR (actor=writer AND obj.rel='routing.client_tenants' AND obj.op='INSERT')
                OR (actor=maint AND obj.rel='routing.client_tenants'
                    AND (obj.op='SELECT' OR (obj.op='UPDATE' AND obj.col='tenant_id')))
                OR (actor=router AND obj.rel='authdock_test.instance' AND obj.op='SELECT'
                    AND obj.col IN ('id','server_port','endpoint'));
            IF has_column_privilege(actor,obj.oid,obj.col,obj.op) IS DISTINCT FROM allowed THEN
                RAISE EXCEPTION 'unexpected % on %.% for %',obj.op,obj.rel,obj.col,actor;
            END IF;
        END LOOP;
    END LOOP;

    FOREACH actor IN ARRAY ARRAY['authdock_runtime','authdock_test_provisioner','authdock_test_lifecycle',
        'authdock_test_inviter','authdock_provisioner','authdock_lifecycle','authdock_inviter',
        'authdock_tenant_creator','authdock_invitation_owner','authdock_lifecycle_owner',
        'authdock_router','authdock_test_router']::regrole[] LOOP
        IF has_function_privilege(actor,lookup,'EXECUTE') IS DISTINCT FROM
              (actor IN (router,'authdock_router'::regrole))
           OR EXISTS (SELECT FROM pg_proc WHERE pronamespace='routing'::regnamespace
                      AND oid<>lookup AND has_function_privilege(actor,oid,'EXECUTE'))
           OR has_any_column_privilege(actor,'routing.client_tenants','SELECT,UPDATE,INSERT,REFERENCES')
           OR has_table_privilege(actor,'routing.client_tenants','TRUNCATE,TRIGGER,DELETE')
           OR has_table_privilege(actor,'public.clients','TRUNCATE,TRIGGER,DELETE')
           OR has_any_column_privilege(actor,'public.clients','SELECT,UPDATE,INSERT')
           OR has_parameter_privilege(actor,'session_replication_role','SET') THEN
            RAISE EXCEPTION 'capability overlap for %',actor;
        END IF;
        EXECUTE format('SET LOCAL ROLE %I',actor);
        IF actor NOT IN (router,'authdock_router'::regrole) THEN
            BEGIN
                PERFORM routing.resolve_client(NULL);
                RAISE EXCEPTION 'unexpected routing access for %',actor;
            EXCEPTION WHEN insufficient_privilege THEN NULL;
            END;
        END IF;
        IF actor=router THEN
            BEGIN
                UPDATE public.tenants SET status='suspended' WHERE false;
                RAISE EXCEPTION 'router could modify tenant';
            EXCEPTION WHEN insufficient_privilege THEN NULL;
            END;
            BEGIN
                PERFORM email FROM public.users;
                RAISE EXCEPTION 'router could read users';
            EXCEPTION WHEN insufficient_privilege THEN NULL;
            END;
        END IF;
        FOREACH cmd IN ARRAY ARRAY['SELECT client_id FROM routing.client_tenants',
            'INSERT INTO routing.client_tenants DEFAULT VALUES',
            'UPDATE routing.client_tenants SET tenant_id=NULL WHERE false',
            'DELETE FROM routing.client_tenants WHERE false','TRUNCATE routing.client_tenants',
            'TRUNCATE public.clients','ALTER TABLE public.clients DISABLE TRIGGER register_client'] LOOP
            BEGIN
                EXECUTE cmd;
                RAISE EXCEPTION 'expected permission denial for %',actor;
            EXCEPTION WHEN insufficient_privilege THEN NULL;
            END;
        END LOOP;
        RESET ROLE;
    END LOOP;
END $$;
ROLLBACK;
SELECT 'PASS routing privileges';
