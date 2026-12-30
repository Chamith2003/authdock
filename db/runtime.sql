-- Run once as administrator on a fresh dedicated development database after
-- the migration. Set the login password separately with psql's \password.
-- This cluster-wide role needs no access to application tables for readiness.
BEGIN;
CREATE ROLE authdock_runtime LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
    NOINHERIT NOREPLICATION NOBYPASSRLS;
GRANT CONNECT ON DATABASE :"DBNAME" TO authdock_runtime;
COMMIT;
