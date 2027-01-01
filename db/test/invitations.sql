-- One-time test installation only on a registered M5.2 database.
\set ON_ERROR_STOP on
BEGIN;
\ir require_destination.sql
CREATE ROLE authdock_test_inviter LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    INHERIT NOREPLICATION NOBYPASSRLS IN ROLE authdock_inviter;
GRANT CONNECT ON DATABASE authdock_tx_test TO authdock_test_inviter;
GRANT USAGE ON SCHEMA authdock_test TO authdock_test_inviter;
GRANT SELECT (id,server_port,endpoint) ON authdock_test.instance TO authdock_test_inviter;

CREATE TABLE authdock_test.invitation_cases (
    run_id uuid REFERENCES authdock_test.runs(id),
    scenario text,
    tenant_id uuid UNIQUE NOT NULL REFERENCES public.tenants(id),
    PRIMARY KEY (run_id,scenario)
);
GRANT SELECT ON authdock_test.invitation_cases TO authdock_test_inviter;

-- Test login only. Compare a one-way fingerprint of the stored digest with
-- the delivery buffer on a separate connection, without exposing any digest.
CREATE VIEW authdock_test.invitation_proofs WITH (security_barrier=true) AS
    SELECT c.run_id, c.tenant_id, x.id, sha256(x.secret_digest) AS proof
    FROM authdock_test.invitation_cases c JOIN public.action_tokens x ON x.tenant_id=c.tenant_id
    WHERE x.purpose='owner_invite';
GRANT SELECT ON authdock_test.invitation_proofs TO authdock_test_inviter;
COMMIT;
