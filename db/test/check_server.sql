-- Include inside a transaction. Only the CI container uses a Unix socket.
SELECT set_config('authdock.expected_port', :'expected_port', true) AS port,
       set_config('authdock.expected_host', :'expected_host', true) AS host \gset
DO $$
DECLARE
    endpoint text := current_setting('authdock.expected_host');
    port integer := current_setting('authdock.expected_port')::integer;
BEGIN
    IF current_database() <> 'authdock_tx_test' OR current_user <> 'postgres'
       OR session_user <> current_user OR current_setting('port')::integer <> port
       OR NOT ((endpoint = 'socket' AND inet_server_addr() IS NULL)
          OR (endpoint = '127.0.0.1' AND inet_server_addr() IS NOT DISTINCT FROM inet '127.0.0.1'
              AND inet_server_port() IS NOT DISTINCT FROM port)) THEN
        RAISE EXCEPTION 'unexpected disposable database, administrator or server endpoint';
    END IF;
END $$;
