-- Once per provisioning database after 002 and platform_roles.sql, as admin.
BEGIN;
GRANT USAGE ON SCHEMA public, platform TO authdock_tenant_creator;
GRANT INSERT (id, slug, name, status) ON public.tenants TO authdock_tenant_creator;
GRANT INSERT (tenant_id, operator_id, action) ON platform.audit_events TO authdock_tenant_creator;

-- Ownership transfer needs CREATE. Remove it before enabling definer rights.
GRANT CREATE ON SCHEMA platform TO authdock_tenant_creator;
ALTER FUNCTION platform.create_tenant(uuid, text, text) OWNER TO authdock_tenant_creator;
REVOKE CREATE ON SCHEMA platform FROM authdock_tenant_creator;
ALTER FUNCTION platform.create_tenant(uuid, text, text) SECURITY DEFINER;
GRANT USAGE ON SCHEMA platform TO authdock_provisioner;
GRANT EXECUTE ON FUNCTION platform.create_tenant(uuid, text, text) TO authdock_provisioner;
COMMIT;
