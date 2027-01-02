-- A real restricted TCP session. No administrator role switching here.
\set ON_ERROR_STOP on
BEGIN READ ONLY;
SET LOCAL statement_timeout='5s';
SELECT set_config('authdock.instance_id', :'instance_id', true) AS marker,
       set_config('authdock.expected_port', :'expected_port', true) AS port,
       set_config('authdock.expected_host', :'expected_host', true) AS host \gset
DO $$
BEGIN
    IF current_database()<>'authdock_tx_test' OR session_user<>'authdock_test_router'
       OR current_user<>session_user OR inet_server_addr() IS DISTINCT FROM inet '127.0.0.1'
       OR NOT EXISTS (SELECT FROM authdock_test.instance
           WHERE id=current_setting('authdock.instance_id')::uuid
             AND endpoint=current_setting('authdock.expected_host')
             AND server_port=current_setting('authdock.expected_port')::integer
             AND server_port=inet_server_port())
       OR nullif(current_setting('app.tenant_id',true),'') IS NOT NULL THEN
        RAISE EXCEPTION 'unexpected router destination or context';
    END IF;
    IF EXISTS (SELECT FROM routing.resolve_client(NULL)) THEN RAISE EXCEPTION 'NULL route'; END IF;
    BEGIN
        PERFORM client_id FROM routing.client_tenants;
        RAISE EXCEPTION 'direct registry access';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
    BEGIN
        SET LOCAL ROLE authdock_routing_owner;
        RAISE EXCEPTION 'router assumed ownership';
    EXCEPTION WHEN insufficient_privilege THEN NULL;
    END;
END $$;
ROLLBACK;
SELECT 'PASS router session';
