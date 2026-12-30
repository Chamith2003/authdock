-- Apply as administrator only to databases serving authorization reads.
-- security_invoker checks these base columns with the caller's RLS policies.
BEGIN;
GRANT SELECT (id, status) ON public.tenants TO authdock_runtime;
GRANT SELECT (tenant_id, id, status) ON public.users TO authdock_runtime;
GRANT SELECT (tenant_id, id, audience, enabled) ON public.applications TO authdock_runtime;
GRANT SELECT (tenant_id, app_id, user_id, enabled) ON public.memberships TO authdock_runtime;
GRANT SELECT (tenant_id, app_id, user_id, role_id) ON public.member_roles TO authdock_runtime;
GRANT SELECT (tenant_id, app_id, role_id, permission_id) ON public.role_permissions TO authdock_runtime;
GRANT SELECT (tenant_id, app_id, id, code) ON public.permissions TO authdock_runtime;
GRANT SELECT (tenant_id, app_id, audience, user_id, code) ON public.effective_permissions TO authdock_runtime;
COMMIT;
