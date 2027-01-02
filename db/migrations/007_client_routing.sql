-- After 006. Keep all writers drained through db/routing.sql. See docs/SETUP.md
-- for the required explicit fresh/upgrade choice and approved retirement list.
BEGIN ISOLATION LEVEL READ COMMITTED;
SET LOCAL search_path = pg_catalog, pg_temp;
SET LOCAL lock_timeout = '5s';
SET LOCAL row_security = off;
LOCK TABLE public.clients IN SHARE ROW EXCLUSIVE MODE;

-- Read only after the lock is held. A filtered inventory must fail, even if empty.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid='public.action_tokens'::regclass
        AND conname='action_token_purpose_fields' AND convalidated
        AND strpos(pg_get_constraintdef(oid),'A-Za-z0-9') > 0) THEN
        RAISE EXCEPTION 'routing requires migration 006';
    END IF;
    CASE current_setting('authdock.routing_mode', true)
        WHEN 'fresh' THEN
            IF EXISTS (SELECT FROM public.clients) THEN
                RAISE EXCEPTION 'unexpected clients on fresh installation';
            END IF;
            CREATE TEMP TABLE routing_retired (client_id uuid PRIMARY KEY) ON COMMIT DROP;
        WHEN 'upgrade' THEN
            PERFORM client_id FROM pg_temp.routing_retired;
        ELSE RAISE EXCEPTION 'confirm routing history before installation';
    END CASE;
    IF EXISTS (
        SELECT FROM public.clients c
        LEFT JOIN public.applications a ON (a.tenant_id,a.id)=(c.tenant_id,c.app_id)
        LEFT JOIN public.tenants t ON t.id=c.tenant_id
        WHERE a.id IS NULL OR t.id IS NULL
           OR '00000000-0000-0000-0000-000000000000'::uuid IN (c.client_id,c.tenant_id,c.app_id)
    ) THEN RAISE EXCEPTION 'invalid client inventory'; END IF;
END $$;

CREATE SCHEMA routing;
REVOKE ALL ON SCHEMA routing FROM PUBLIC;
CREATE TABLE routing.client_tenants (
    client_id uuid PRIMARY KEY CHECK (client_id <> '00000000-0000-0000-0000-000000000000'),
    tenant_id uuid REFERENCES public.tenants(id) ON DELETE RESTRICT
        CHECK (tenant_id <> '00000000-0000-0000-0000-000000000000')
);
REVOKE ALL ON routing.client_tenants FROM PUBLIC;

-- The installer alone attaches the triggers. All four functions start unprivileged.
CREATE FUNCTION routing.resolve_client(p_client uuid)
RETURNS TABLE (tenant_id uuid, app_id uuid)
LANGUAGE plpgsql VOLATILE SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
SET app.tenant_id = ''
AS $$
DECLARE
    candidate uuid;
    zero_id constant uuid := '00000000-0000-0000-0000-000000000000';
BEGIN
    IF p_client IS NULL OR p_client=zero_id THEN RETURN; END IF;
    SELECT m.tenant_id INTO candidate FROM routing.client_tenants m WHERE m.client_id=p_client;
    IF candidate IS NULL OR candidate=zero_id THEN RETURN; END IF;

    PERFORM pg_catalog.set_config('app.tenant_id', candidate::text, true);
    -- Only this final snapshot can establish eligibility. All joins use unique keys.
    RETURN QUERY
        SELECT c.tenant_id, c.app_id
        FROM routing.client_tenants m
        JOIN public.clients c ON (c.client_id,c.tenant_id)=(m.client_id,m.tenant_id)
        JOIN public.applications a ON (a.tenant_id,a.id)=(c.tenant_id,c.app_id)
        JOIN public.tenants t ON t.id=c.tenant_id
        WHERE m.client_id=p_client AND m.tenant_id=candidate
          AND c.tenant_id=candidate AND c.app_id<>zero_id
          AND c.enabled AND a.enabled AND t.status='active';
END $$;
REVOKE ALL ON FUNCTION routing.resolve_client(uuid) FROM PUBLIC;

CREATE FUNCTION routing.register_client() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF TG_TABLE_SCHEMA<>'public' OR TG_TABLE_NAME<>'clients' OR TG_NARGS<>0
       OR TG_WHEN<>'AFTER' OR TG_LEVEL<>'ROW' OR TG_OP<>'INSERT' THEN
        RAISE EXCEPTION 'invalid registration trigger';
    END IF;
    IF NEW.app_id='00000000-0000-0000-0000-000000000000' THEN
        RAISE EXCEPTION 'invalid client application' USING ERRCODE='23514';
    END IF;
    INSERT INTO routing.client_tenants(client_id,tenant_id) VALUES (NEW.client_id,NEW.tenant_id);
    IF NOT FOUND THEN RAISE EXCEPTION 'missing reservation'; END IF;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION routing.register_client() FROM PUBLIC;

CREATE FUNCTION routing.maintain_client() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    IF TG_TABLE_SCHEMA<>'public' OR TG_TABLE_NAME<>'clients' OR TG_NARGS<>0
       OR TG_WHEN<>'AFTER' OR TG_LEVEL<>'ROW' OR TG_OP NOT IN ('UPDATE','DELETE') THEN
        RAISE EXCEPTION 'invalid maintenance trigger';
    END IF;
    IF TG_OP='UPDATE' THEN
        IF (NEW.client_id,NEW.tenant_id,NEW.app_id) IS DISTINCT FROM
           (OLD.client_id,OLD.tenant_id,OLD.app_id) THEN
            RAISE EXCEPTION 'immutable client binding' USING ERRCODE='AD601';
        END IF;
        PERFORM 1 FROM routing.client_tenants m
            WHERE m.client_id=OLD.client_id AND m.tenant_id=OLD.tenant_id;
    ELSE
        UPDATE routing.client_tenants SET tenant_id=NULL
            WHERE client_id=OLD.client_id AND tenant_id=OLD.tenant_id;
    END IF;
    -- The primary key rules out a second match.
    IF NOT FOUND THEN RAISE EXCEPTION 'inconsistent client binding' USING ERRCODE='AD602'; END IF;
    RETURN NULL;
END $$;
REVOKE ALL ON FUNCTION routing.maintain_client() FROM PUBLIC;

CREATE FUNCTION routing.guard_reservation() RETURNS trigger
LANGUAGE plpgsql SECURITY INVOKER
SET search_path = pg_catalog, pg_temp
AS $$
BEGIN
    -- Deny deletes, both statement-level truncations and unexpected calls.
    IF TG_TABLE_SCHEMA='routing' AND TG_TABLE_NAME='client_tenants' AND TG_NARGS=0
       AND TG_WHEN='BEFORE' AND TG_LEVEL='ROW' AND TG_OP='UPDATE' THEN
        IF NEW.client_id=OLD.client_id AND OLD.tenant_id IS NOT NULL AND NEW.tenant_id IS NULL THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'permanent client reservation' USING ERRCODE='AD603';
END $$;
REVOKE ALL ON FUNCTION routing.guard_reservation() FROM PUBLIC;

INSERT INTO routing.client_tenants(client_id,tenant_id) SELECT client_id,tenant_id FROM public.clients;
DO $$
BEGIN
    INSERT INTO routing.client_tenants(client_id) SELECT client_id FROM pg_temp.routing_retired;
END $$;

CREATE TRIGGER register_client AFTER INSERT ON public.clients
    FOR EACH ROW EXECUTE FUNCTION routing.register_client();
CREATE TRIGGER maintain_client AFTER UPDATE OR DELETE ON public.clients
    FOR EACH ROW EXECUTE FUNCTION routing.maintain_client();
CREATE TRIGGER guard_reservation BEFORE UPDATE OR DELETE ON routing.client_tenants
    FOR EACH ROW EXECUTE FUNCTION routing.guard_reservation();
CREATE TRIGGER guard_truncate BEFORE TRUNCATE ON routing.client_tenants
    FOR EACH STATEMENT EXECUTE FUNCTION routing.guard_reservation();
CREATE TRIGGER guard_truncate BEFORE TRUNCATE ON public.clients
    FOR EACH STATEMENT EXECUTE FUNCTION routing.guard_reservation();

DO $$
BEGIN
    -- Unique keys plus a full join detect missing, surplus and swapped pairs.
    IF EXISTS (
        SELECT FROM public.clients c FULL JOIN routing.client_tenants m USING (client_id)
        WHERE c.tenant_id IS DISTINCT FROM m.tenant_id
    ) OR EXISTS (
        SELECT FROM pg_temp.routing_retired h FULL JOIN
            (SELECT client_id FROM routing.client_tenants WHERE tenant_id IS NULL) r USING (client_id)
        WHERE h.client_id IS NULL OR r.client_id IS NULL
    ) THEN RAISE EXCEPTION 'routing backfill mismatch'; END IF;

    -- Reject non-owner default grants, including named roles.
    IF EXISTS (
        SELECT FROM (
            SELECT proowner AS owner, proacl AS acl FROM pg_proc WHERE pronamespace='routing'::regnamespace
            UNION ALL SELECT relowner,relacl FROM pg_class WHERE oid='routing.client_tenants'::regclass
            UNION ALL SELECT nspowner,nspacl FROM pg_namespace WHERE nspname='routing'
        ) objects, LATERAL aclexplode(acl) grants WHERE grantee<>owner
    ) THEN RAISE EXCEPTION 'unexpected default routing grants'; END IF;
END $$;
COMMIT;
