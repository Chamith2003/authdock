-- Apply after 007, before first activation or directly on an activated 007.
-- ALTER preserves the function identity, owner, execution mode, body and ACL.
BEGIN;
SET LOCAL search_path = pg_catalog, pg_temp;
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    resolver pg_proc%ROWTYPE;
    installer oid := current_user::regrole;
    original constant text[] := ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id='];
BEGIN
    SELECT * INTO STRICT resolver FROM pg_proc WHERE oid='routing.resolve_client(uuid)'::regprocedure;
    IF (SELECT nspowner FROM pg_namespace WHERE oid='routing'::regnamespace) <> installer
       OR (SELECT relowner FROM pg_class WHERE oid='routing.client_tenants'::regclass) <> installer
       OR (SELECT proowner FROM pg_proc WHERE oid='routing.guard_reservation()'::regprocedure) <> installer
       OR resolver.proowner IS DISTINCT FROM
          (CASE WHEN resolver.prosecdef THEN to_regrole('authdock_routing_owner')::oid ELSE installer END)
       OR (resolver.proconfig IS DISTINCT FROM original AND
           resolver.proconfig IS DISTINCT FROM array_append(original,'row_security=on')) THEN
        RAISE EXCEPTION 'unexpected routing installer, resolver owner or configuration';
    END IF;
END $$;

ALTER FUNCTION routing.resolve_client(uuid) SET row_security TO on;

DO $$
BEGIN
    IF (SELECT proconfig FROM pg_proc WHERE oid='routing.resolve_client(uuid)'::regprocedure)
       IS DISTINCT FROM ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id=','row_security=on'] THEN
        RAISE EXCEPTION 'resolver configuration mismatch';
    END IF;
END $$;
COMMIT;
