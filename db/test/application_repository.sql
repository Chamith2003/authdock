-- Repeatable after the tenant transaction fixtures. Never apply to a runtime database.
BEGIN;
DO $$
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'repository fixtures require authdock_tx_test';
    END IF;
END $$;

-- tenant_transactions.sql already grants SELECT (tenant_id, name).
GRANT SELECT (id, audience) ON public.applications TO authdock_runtime;
COMMIT;
