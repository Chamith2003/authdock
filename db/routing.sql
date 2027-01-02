-- Once per database after 008 and routing_roles.sql. Keep writers and consumers
-- offline until this transaction and the restricted-login checks succeed.
BEGIN ISOLATION LEVEL READ COMMITTED;
SET LOCAL search_path = pg_catalog, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL row_security = off;
LOCK TABLE public.clients, routing.client_tenants IN SHARE ROW EXCLUSIVE MODE;

DO $$
DECLARE
    principal regrole;
BEGIN
    IF (SELECT nspowner FROM pg_namespace WHERE oid='routing'::regnamespace) <> current_user::regrole
       OR (SELECT relowner FROM pg_class WHERE oid='routing.client_tenants'::regclass) <> current_user::regrole THEN
        RAISE EXCEPTION 'unexpected routing schema or registry owner' USING ERRCODE='AD604';
    END IF;
    FOREACH principal IN ARRAY ARRAY['authdock_routing_owner','authdock_routing_writer',
        'authdock_routing_maintainer','authdock_router']::regrole[] LOOP
        IF EXISTS (SELECT FROM pg_roles WHERE oid=principal AND (rolsuper OR rolcanlogin
            OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication OR rolinherit))
           OR EXISTS (SELECT FROM pg_auth_members WHERE member=principal OR roleid=principal)
           OR has_database_privilege(principal,current_database(),'CREATE')
           OR has_parameter_privilege(principal,'session_replication_role','SET')
           OR EXISTS (SELECT FROM pg_namespace WHERE nspname IN ('public','platform','routing')
                      AND has_schema_privilege(principal,oid,'CREATE'))
           OR EXISTS (SELECT FROM pg_class WHERE relnamespace IN
                      ('public'::regnamespace,'platform'::regnamespace,'routing'::regnamespace)
                      AND relkind IN ('r','v') AND (relowner=principal
                          OR has_any_column_privilege(principal,oid,'SELECT,INSERT,UPDATE,REFERENCES')
                          OR has_table_privilege(principal,oid,'DELETE,TRUNCATE,TRIGGER')))
           OR EXISTS (SELECT FROM pg_proc WHERE pronamespace IN ('routing'::regnamespace,'platform'::regnamespace)
                      AND has_function_privilege(principal,oid,'EXECUTE')) THEN
            RAISE EXCEPTION 'unexpected initial routing privileges';
        END IF;
    END LOOP;
    IF (SELECT count(*) FROM pg_proc WHERE pronamespace='routing'::regnamespace)<>4
       OR EXISTS (SELECT FROM pg_proc p WHERE pronamespace='routing'::regnamespace AND
            (prosecdef OR proowner<>current_user::regrole OR
             EXISTS (SELECT FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner)))
                     WHERE grantee<>p.proowner)))
       OR EXISTS (SELECT FROM pg_class c, LATERAL aclexplode(c.relacl) g
                  WHERE c.oid='routing.client_tenants'::regclass AND g.grantee<>c.relowner)
       OR EXISTS (SELECT FROM pg_attribute WHERE attrelid='routing.client_tenants'::regclass
                  AND attacl IS NOT NULL)
       OR EXISTS (SELECT FROM pg_namespace n, LATERAL aclexplode(n.nspacl) g
                  WHERE n.nspname='routing' AND g.grantee<>n.nspowner) THEN
        RAISE EXCEPTION 'expected closed routing installation';
    END IF;
END $$;

GRANT USAGE ON SCHEMA public TO authdock_routing_owner;
GRANT USAGE ON SCHEMA routing TO authdock_routing_owner, authdock_routing_writer, authdock_routing_maintainer;
GRANT SELECT (client_id,tenant_id) ON routing.client_tenants TO authdock_routing_owner, authdock_routing_maintainer;
GRANT SELECT (client_id,tenant_id,app_id,enabled) ON public.clients TO authdock_routing_owner;
GRANT SELECT (tenant_id,id,enabled) ON public.applications TO authdock_routing_owner;
GRANT SELECT (id,status) ON public.tenants TO authdock_routing_owner;
GRANT INSERT (client_id,tenant_id) ON routing.client_tenants TO authdock_routing_writer;
GRANT UPDATE (tenant_id) ON routing.client_tenants TO authdock_routing_maintainer;

GRANT CREATE ON SCHEMA routing TO authdock_routing_owner, authdock_routing_writer, authdock_routing_maintainer;
ALTER FUNCTION routing.resolve_client(uuid) OWNER TO authdock_routing_owner;
ALTER FUNCTION routing.register_client() OWNER TO authdock_routing_writer;
ALTER FUNCTION routing.maintain_client() OWNER TO authdock_routing_maintainer;
REVOKE CREATE ON SCHEMA routing FROM authdock_routing_owner, authdock_routing_writer, authdock_routing_maintainer;
ALTER FUNCTION routing.resolve_client(uuid) SECURITY DEFINER;
ALTER FUNCTION routing.register_client() SECURITY DEFINER;
ALTER FUNCTION routing.maintain_client() SECURITY DEFINER;

DO $$
BEGIN
    CASE current_setting('authdock.routing_mode',true)
        WHEN 'fresh' THEN
            IF EXISTS (SELECT FROM public.clients) THEN RAISE EXCEPTION 'unexpected fresh clients'; END IF;
            CREATE TEMP TABLE routing_retired (client_id uuid PRIMARY KEY) ON COMMIT DROP;
        WHEN 'upgrade' THEN
            PERFORM client_id FROM pg_temp.routing_retired;
        ELSE RAISE EXCEPTION 'confirm routing history before activation';
    END CASE;
    IF EXISTS (
        SELECT FROM public.clients c FULL JOIN routing.client_tenants m USING (client_id)
        WHERE c.tenant_id IS DISTINCT FROM m.tenant_id
    ) OR EXISTS (
        SELECT FROM pg_temp.routing_retired h FULL JOIN
            (SELECT client_id FROM routing.client_tenants WHERE tenant_id IS NULL) r USING (client_id)
        WHERE h.client_id IS NULL OR r.client_id IS NULL
    ) OR EXISTS (
        SELECT FROM public.clients c
        LEFT JOIN public.applications a ON (a.tenant_id,a.id)=(c.tenant_id,c.app_id)
        LEFT JOIN public.tenants t ON t.id=c.tenant_id
        WHERE a.id IS NULL OR t.id IS NULL OR c.app_id='00000000-0000-0000-0000-000000000000'
    ) THEN RAISE EXCEPTION 'routing reconciliation failed'; END IF;

    IF (SELECT count(*) FROM pg_class c WHERE relnamespace='public'::regnamespace
        AND relkind='r' AND relrowsecurity AND relforcerowsecurity
        AND EXISTS (SELECT FROM pg_policy WHERE polrelid=c.oid AND polname='scope_tenant'))<>14
       OR current_setting('session_replication_role')<>'origin'
       OR EXISTS (SELECT FROM pg_roles WHERE rolname IN
           ('authdock_runtime','authdock_provisioner','authdock_lifecycle','authdock_inviter')
           AND (has_table_privilege(oid,'public.clients','TRUNCATE,TRIGGER,DELETE')
                OR has_any_column_privilege(oid,'public.clients','INSERT,UPDATE,SELECT')
                OR has_parameter_privilege(oid,'session_replication_role','SET'))) THEN
        RAISE EXCEPTION 'unexpected row or trigger security';
    END IF;

    -- pg_trigger.tgtype encodes ROW=1, BEFORE=2, INSERT=4, DELETE=8, UPDATE=16, TRUNCATE=32.
    -- Exactly five application triggers. Leave PostgreSQL's internal FK triggers alone.
    IF (SELECT count(*) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid IN
        ('public.clients'::regclass,'routing.client_tenants'::regclass)) <> 5 OR EXISTS (
        SELECT FROM (VALUES
            ('public.clients','register_client',5,'routing.register_client()'),
            ('public.clients','maintain_client',25,'routing.maintain_client()'),
            ('routing.client_tenants','guard_reservation',27,'routing.guard_reservation()'),
            ('routing.client_tenants','guard_truncate',34,'routing.guard_reservation()'),
            ('public.clients','guard_truncate',34,'routing.guard_reservation()')
        ) v(rel,name,kind,fn)
        WHERE NOT EXISTS (SELECT FROM pg_trigger WHERE tgrelid=v.rel::regclass AND tgname=v.name
            AND NOT tgisinternal AND tgtype=v.kind AND tgfoid=v.fn::regprocedure AND tgenabled='O' AND NOT tgdeferrable
            AND tgoldtable IS NULL AND tgnewtable IS NULL AND tgnargs=0 AND tgqual IS NULL AND cardinality(tgattr)=0)
    ) THEN RAISE EXCEPTION 'routing trigger mismatch' USING ERRCODE='AD605'; END IF;

    IF EXISTS (
        SELECT FROM (VALUES
            ('routing.resolve_client(uuid)','authdock_routing_owner',true),
            ('routing.register_client()','authdock_routing_writer',true),
            ('routing.maintain_client()','authdock_routing_maintainer',true),
            ('routing.guard_reservation()',current_user::text,false)
        ) v(fn,owner,definer) JOIN pg_proc p ON p.oid=v.fn::regprocedure
        WHERE p.proowner<>v.owner::regrole OR p.prosecdef<>v.definer OR p.provolatile<>'v'
            OR p.proconfig IS DISTINCT FROM CASE WHEN p.proname='resolve_client'
                THEN ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id=','row_security=on']
                ELSE ARRAY['search_path=pg_catalog, pg_temp'] END
            OR (v.definer AND has_schema_privilege(p.proowner,'routing','CREATE'))
    ) THEN RAISE EXCEPTION 'routing function mismatch' USING ERRCODE='AD606'; END IF;
END $$;

GRANT USAGE ON SCHEMA routing TO authdock_router;
GRANT EXECUTE ON FUNCTION routing.resolve_client(uuid) TO authdock_router;
DO $$
BEGIN
    IF NOT has_schema_privilege('authdock_router','routing','USAGE')
       OR NOT has_function_privilege('authdock_router','routing.resolve_client(uuid)','EXECUTE')
       OR EXISTS (SELECT FROM pg_proc p, LATERAL aclexplode(p.proacl) g
           WHERE pronamespace='routing'::regnamespace AND g.grantee<>p.proowner
           AND NOT (p.oid='routing.resolve_client(uuid)'::regprocedure
                    AND g.grantee='authdock_router'::regrole AND NOT g.is_grantable)) THEN
        RAISE EXCEPTION 'unexpected routing executor';
    END IF;
END $$;
COMMIT;
