-- One-time setup on the dedicated test cluster. Never install this login on
-- a cluster where authdock_provisioner has privileges on real data.
BEGIN;
DO $$
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'provisioning fixtures require authdock_tx_test';
    END IF;
END $$;
CREATE ROLE authdock_test_provisioner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    INHERIT NOREPLICATION NOBYPASSRLS IN ROLE authdock_provisioner;
GRANT CONNECT ON DATABASE authdock_tx_test TO authdock_test_provisioner;

-- A real check failure on the second insert, after the tenant insert succeeds.
ALTER TABLE platform.audit_events ADD CONSTRAINT test_reject_audit
    CHECK (operator_id <> 'f0000000-0000-4000-8000-000000000002');
COMMIT;
