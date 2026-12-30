-- Run as the disposable cluster administrator after TestProvisioning.
-- Neither service login needs cross-tenant reads to inspect the test results.
DO $$
BEGIN
    IF current_database() <> 'authdock_tx_test' THEN
        RAISE EXCEPTION 'provisioning checks require authdock_tx_test';
    END IF;
    IF NOT EXISTS (SELECT FROM public.tenants WHERE slug LIKE 'm51-ok-%')
       OR NOT EXISTS (SELECT FROM public.tenants WHERE slug LIKE 'm51-race-%')
       OR NOT EXISTS (SELECT FROM public.tenants WHERE slug LIKE 'm51-retry-%') THEN
        RAISE EXCEPTION 'missing successful test cases';
    END IF;
    IF EXISTS (
        SELECT FROM public.tenants t
        LEFT JOIN platform.audit_events e ON e.tenant_id = t.id
        WHERE t.slug LIKE 'm51-%' AND (
            t.slug !~ '^m51-(ok|race|retry)-' OR t.name <> 'Test Directory'
            OR t.status <> 'active' OR e.id IS NULL
            OR e.operator_id <> 'f0000000-0000-4000-8000-000000000001'
            OR e.action <> 'tenant.created' OR e.occurred_at <> t.created_at
        )
    ) THEN
        RAISE EXCEPTION 'unexpected tenant or mismatched platform audit event';
    END IF;
    RAISE NOTICE 'PASS: committed tenants have matching platform creation events';
END $$;
