-- One-time administrator setup in a disposable, migrated database only.
-- authdock_runtime already exists at cluster level. Leave RLS policies intact.
BEGIN;
DO $$
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'tenant transaction fixtures require authdock_tx_test';
    END IF;
END $$;

GRANT CONNECT ON DATABASE authdock_tx_test TO authdock_runtime;
GRANT SELECT (tenant_id, name), UPDATE (name) ON public.applications TO authdock_runtime;

SELECT set_config('app.tenant_id', 'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', true);
INSERT INTO tenants (id, slug, name)
VALUES ('aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', 'test-a', 'Test A');
INSERT INTO applications (tenant_id, audience, name)
VALUES ('aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa', 'shared-api', 'A');

SELECT set_config('app.tenant_id', 'bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb', true);
INSERT INTO tenants (id, slug, name)
VALUES ('bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb', 'test-b', 'Test B');
INSERT INTO applications (tenant_id, audience, name)
VALUES ('bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb', 'shared-api', 'B');
COMMIT;
