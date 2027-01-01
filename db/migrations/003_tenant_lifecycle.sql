-- Forward upgrade from 002. Existing creation events retain their uniqueness.
BEGIN;
ALTER TABLE platform.audit_events
    DROP CONSTRAINT audit_events_action_check,
    DROP CONSTRAINT audit_events_tenant_id_action_key,
    ADD CONSTRAINT audit_events_action_check CHECK (
        action IN ('tenant.created','tenant.updated','tenant.suspended','tenant.reactivated')
    );
CREATE UNIQUE INDEX one_creation_per_tenant ON platform.audit_events (tenant_id)
    WHERE action = 'tenant.created';

-- As in 002, enable definer rights separately after transferring ownership.
CREATE FUNCTION platform.get_tenant(p_tenant uuid)
RETURNS TABLE (id uuid, slug text, name text, status text)
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
SET app.tenant_id = ''
AS $$
BEGIN
    PERFORM set_config('app.tenant_id', p_tenant::text, true);
    RETURN QUERY SELECT t.id, t.slug, t.name, t.status
        FROM public.tenants t WHERE t.id = p_tenant;
END;
$$;
REVOKE ALL ON FUNCTION platform.get_tenant(uuid) FROM PUBLIC;

CREATE FUNCTION platform.change_tenant(p_operator uuid, p_tenant uuid, p_operation text, p_name text)
RETURNS text
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
SET app.tenant_id = ''
AS $$
DECLARE
    old_name text;
    old_status text;
    event_action text;
BEGIN
    IF p_operator IS NULL OR p_operator = '00000000-0000-0000-0000-000000000000'
        OR p_tenant IS NULL OR p_operation IS NULL
        OR p_operation NOT IN ('tenant:update','tenant:suspend','tenant:reactivate')
        OR (p_operation = 'tenant:update') <> (p_name IS NOT NULL) THEN
        RAISE EXCEPTION 'invalid lifecycle request' USING ERRCODE = '22023';
    END IF;
    PERFORM set_config('app.tenant_id', p_tenant::text, true);
    -- Serialize comparisons and writes on this tenant only. No key is changed.
    SELECT name, status INTO old_name, old_status
        FROM public.tenants WHERE id = p_tenant FOR NO KEY UPDATE;
    IF NOT FOUND THEN RETURN 'missing'; END IF;

    CASE p_operation
        WHEN 'tenant:update' THEN
            IF old_name = p_name THEN RETURN 'unchanged'; END IF;
            UPDATE public.tenants SET name = p_name WHERE id = p_tenant;
            event_action := 'tenant.updated';
        WHEN 'tenant:suspend' THEN
            IF old_status = 'suspended' THEN RETURN 'unchanged'; END IF;
            UPDATE public.tenants SET status = 'suspended' WHERE id = p_tenant;
            event_action := 'tenant.suspended';
        WHEN 'tenant:reactivate' THEN
            IF old_status = 'active' THEN RETURN 'unchanged'; END IF;
            UPDATE public.tenants SET status = 'active' WHERE id = p_tenant;
            event_action := 'tenant.reactivated';
    END CASE;
    IF NOT FOUND THEN RAISE EXCEPTION 'tenant change failed'; END IF;

    INSERT INTO platform.audit_events (tenant_id, operator_id, action, occurred_at)
        VALUES (p_tenant, p_operator, event_action, clock_timestamp());
    RETURN 'changed';
END;
$$;
REVOKE ALL ON FUNCTION platform.change_tenant(uuid, uuid, text, text) FROM PUBLIC;
COMMIT;
