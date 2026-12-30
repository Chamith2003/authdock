-- Once on the isolated test cluster. Never use this login with real data.
BEGIN;
DO $$
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'lifecycle tests require authdock_tx_test';
    END IF;
END $$;
CREATE ROLE authdock_test_lifecycle LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    INHERIT NOREPLICATION NOBYPASSRLS IN ROLE authdock_lifecycle;
GRANT CONNECT ON DATABASE authdock_tx_test TO authdock_test_lifecycle;
COMMIT;
