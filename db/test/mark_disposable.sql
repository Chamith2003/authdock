-- Explicit one-time administrator opt-in AFTER installation. Never run from
-- the Windows test runner. Keep the returned UUID with this cluster's port.
\set ON_ERROR_STOP on
BEGIN;
\ir check_server.sql
CREATE SCHEMA authdock_test;
REVOKE ALL ON SCHEMA authdock_test FROM PUBLIC;
CREATE TABLE authdock_test.instance (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    cluster_id bigint NOT NULL,
    server_port integer NOT NULL,
    endpoint text NOT NULL
);
INSERT INTO authdock_test.instance (cluster_id, server_port, endpoint)
    SELECT system_identifier, current_setting('port')::integer, :'expected_host'
    FROM pg_control_system();
CREATE TABLE authdock_test.runs (
    id uuid PRIMARY KEY,
    race_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
    revoke_id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid()
);
GRANT USAGE ON SCHEMA authdock_test TO authdock_runtime, authdock_test_provisioner, authdock_test_lifecycle;
GRANT SELECT (id, server_port, endpoint) ON authdock_test.instance
    TO authdock_runtime, authdock_test_provisioner, authdock_test_lifecycle;
GRANT SELECT ON authdock_test.runs TO authdock_test_lifecycle;
COMMIT;
SELECT id AS instance_id FROM authdock_test.instance;
