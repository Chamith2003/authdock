-- Apply after 001 as the migration owner. No application login is enabled here.
BEGIN;
CREATE SCHEMA platform;
REVOKE ALL ON SCHEMA platform FROM PUBLIC;

-- A platform operator has no account in the new tenant. Keep this event
-- outside the tenant directory and its tenant-local actor foreign key.
CREATE TABLE platform.audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id uuid NOT NULL REFERENCES public.tenants(id),
    operator_id uuid NOT NULL CHECK (operator_id <> '00000000-0000-0000-0000-000000000000'),
    action text NOT NULL CHECK (action = 'tenant.created'),
    occurred_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, action)
);

-- Remain invoker-only until a dedicated, restricted function owner is in place.
CREATE FUNCTION platform.create_tenant(p_operator uuid, p_slug text, p_name text)
RETURNS uuid
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
SET app.tenant_id = ''
AS $$
DECLARE
    new_id uuid := gen_random_uuid();
BEGIN
    -- The function's SET clause restores the previous value even within
    -- a longer transaction. The existing forced scope_tenant policy applies.
    PERFORM set_config('app.tenant_id', new_id::text, true);
    INSERT INTO public.tenants (id, slug, name, status)
    VALUES (new_id, p_slug, p_name, 'active');
    INSERT INTO platform.audit_events (tenant_id, operator_id, action)
    VALUES (new_id, p_operator, 'tenant.created');
    RETURN new_id;
END;
$$;
REVOKE ALL ON FUNCTION platform.create_tenant(uuid, text, text) FROM PUBLIC;
COMMIT;
