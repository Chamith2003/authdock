-- Once per database as administrator after 003 and lifecycle_roles.sql.
BEGIN;
GRANT USAGE ON SCHEMA public, platform TO authdock_lifecycle_owner;
GRANT SELECT (id, slug, name, status), UPDATE (name, status)
    ON public.tenants TO authdock_lifecycle_owner;
GRANT INSERT (tenant_id, operator_id, action, occurred_at)
    ON platform.audit_events TO authdock_lifecycle_owner;

GRANT CREATE ON SCHEMA platform TO authdock_lifecycle_owner;
ALTER FUNCTION platform.get_tenant(uuid) OWNER TO authdock_lifecycle_owner;
ALTER FUNCTION platform.change_tenant(uuid, uuid, text, text) OWNER TO authdock_lifecycle_owner;
REVOKE CREATE ON SCHEMA platform FROM authdock_lifecycle_owner;
ALTER FUNCTION platform.get_tenant(uuid) SECURITY DEFINER;
ALTER FUNCTION platform.change_tenant(uuid, uuid, text, text) SECURITY DEFINER;
GRANT USAGE ON SCHEMA platform TO authdock_lifecycle;
GRANT EXECUTE ON FUNCTION platform.get_tenant(uuid),
    platform.change_tenant(uuid, uuid, text, text) TO authdock_lifecycle;
COMMIT;
