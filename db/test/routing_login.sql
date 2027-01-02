-- Once on the registered disposable cluster. Set a distinct password separately.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
CREATE ROLE authdock_test_router LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE
    NOREPLICATION NOBYPASSRLS;
DO $$
BEGIN
    IF current_setting('server_version_num')::int >= 160000 THEN
        EXECUTE 'GRANT authdock_router TO authdock_test_router WITH INHERIT TRUE, SET FALSE';
    ELSE
        GRANT authdock_router TO authdock_test_router;
    END IF;
END $$;
GRANT CONNECT ON DATABASE authdock_tx_test TO authdock_test_router;
GRANT USAGE ON SCHEMA authdock_test TO authdock_test_router;
GRANT SELECT (id,server_port,endpoint) ON authdock_test.instance TO authdock_test_router;
COMMIT;
