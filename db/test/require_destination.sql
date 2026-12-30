-- Include inside each administrator transaction, before any fixture writes.
\ir check_server.sql
SELECT set_config('authdock.instance_id', :'instance_id', true) AS marker \gset
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT FROM authdock_test.instance i CROSS JOIN pg_control_system() c
        WHERE i.id = current_setting('authdock.instance_id')::uuid
          AND i.cluster_id = c.system_identifier
          AND i.server_port = current_setting('port')::integer
          AND i.endpoint = current_setting('authdock.expected_host')
    ) OR NOT EXISTS (
        SELECT FROM pg_constraint WHERE conrelid = 'public.tenants'::regclass
          AND conname = 'tenants_name_content_check' AND convalidated
    ) THEN
        RAISE EXCEPTION 'wrong disposable instance or missing migration 004';
    END IF;
END $$;
