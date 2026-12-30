\set ON_ERROR_STOP on
BEGIN READ ONLY;
\ir require_destination.sql
ROLLBACK;
