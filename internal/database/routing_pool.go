package database

import (
	"context"
	"os"
	"strings"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/routing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Reject libpq/pgx inputs before parsing, including empty settings. A
// nonempty dummy password suppresses pgx's default passfile lookup. pgx may
// stat default TLS paths, but TLS and client certificate loading are disabled.
func routingPoolConfig(c config.Routing) (*pgxpool.Config, error) {
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(strings.ToUpper(key), "PG") {
			return nil, routing.ErrRoutingUnavailable
		}
	}
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 port=5432 user=unused password=~ sslmode=disable sslcertmode=disable require_auth=scram-sha-256")
	if err != nil {
		return nil, routing.ErrRoutingUnavailable
	}
	cc := cfg.ConnConfig
	cc.Database, cc.Port, cc.User, cc.Password = c.Name, uint16(c.Port), c.User, c.Password
	cc.ConnectTimeout = c.ConnectTimeout
	cc.Fallbacks = nil
	cc.RuntimeParams = map[string]string{"search_path": "pg_catalog, pg_temp", "default_transaction_isolation": "read committed"}
	cfg.MaxConns = c.MaxConns
	// Every checkout, including the initial Ping, must be clean and restricted.
	// false + error tells pgxpool to discard the connection and fail this request.
	cfg.PrepareConn = func(ctx context.Context, conn *pgx.Conn) (bool, error) {
		var ok bool
		if err := conn.QueryRow(ctx, routingRoleSQL, c.User, c.Name).Scan(&ok); err != nil || !ok {
			return false, routing.ErrRoutingUnavailable
		}
		return true, nil
	}
	return cfg, nil
}

func openRoutingPool(ctx context.Context, c config.Routing) (*pgxpool.Pool, error) {
	cfg, err := routingPoolConfig(c)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, routing.ErrRoutingUnavailable
	}
	startup, cancel := context.WithTimeout(ctx, c.ConnectTimeout)
	defer cancel()
	if err := pool.Ping(startup); err != nil || startup.Err() != nil {
		pool.Close()
		return nil, storageError(startup.Err(), err)
	}
	return pool, nil
}

// Check the login, its only membership, the installed 008 resolver and effective
// privileges (including PUBLIC and inherited grants). No application data reads.
const routingRoleSQL = `
WITH relations AS (
    SELECT c.oid, c.relowner, c.relname, n.nspname, c.relacl, c.relrowsecurity, c.relforcerowsecurity
    FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
    WHERE n.nspname IN ('public','platform','routing','authdock_test')
      AND c.relkind IN ('r','p','v','m','f','S')
), expected(schema_name,table_name,column_name) AS (
    VALUES ('routing','client_tenants','client_id'), ('routing','client_tenants','tenant_id'),
           ('public','clients','client_id'), ('public','clients','tenant_id'),
           ('public','clients','app_id'), ('public','clients','enabled'),
           ('public','applications','tenant_id'), ('public','applications','id'),
           ('public','applications','enabled'), ('public','tenants','id'), ('public','tenants','status')
), column_grants AS (
    SELECT c.nspname::text AS schema_name,c.relname::text AS table_name,a.attname::text AS column_name,
           acl.grantee,acl.privilege_type,acl.is_grantable
    FROM relations c JOIN pg_attribute a ON a.attrelid=c.oid
    CROSS JOIN LATERAL aclexplode(a.attacl) acl
    WHERE a.attnum>0 AND NOT a.attisdropped
)
SELECT current_database()=$2 AND current_user=$1 AND session_user=current_user
 AND NOT pg_is_in_recovery() AND current_setting('transaction_isolation')='read committed'
 AND nullif(current_setting('app.tenant_id',true),'') IS NULL
 AND current_setting('row_security')='on'
 AND r.rolcanlogin AND r.rolinherit AND NOT g.rolcanlogin AND NOT g.rolinherit
 AND NOT EXISTS (SELECT FROM pg_roles WHERE oid IN (r.oid,g.oid,p.proowner)
     AND (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication))
 AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member IN (g.oid,p.proowner)
       OR roleid IN (r.oid,p.proowner) OR (member=r.oid AND roleid<>g.oid))
 AND (SELECT count(*) FROM pg_auth_members WHERE member=r.oid)=1
 AND EXISTS (SELECT FROM pg_auth_members m WHERE member=r.oid AND roleid=g.oid
     AND NOT admin_option AND coalesce((to_jsonb(m)->>'inherit_option')::boolean,true)
     AND NOT coalesce((to_jsonb(m)->>'set_option')::boolean,false))
 AND NOT has_database_privilege(current_database(),'CREATE')
 AND NOT has_parameter_privilege('session_replication_role','SET')
 AND NOT has_database_privilege(p.proowner,current_database(),'CREATE')
 AND NOT has_parameter_privilege(p.proowner,'session_replication_role','SET')
 AND NOT EXISTS (SELECT FROM pg_namespace WHERE nspname !~ '^pg_(toast_)?temp_'
     AND (nspowner IN (r.oid,g.oid,p.proowner) OR has_schema_privilege(oid,'CREATE')
          OR has_schema_privilege(p.proowner,oid,'CREATE')))
 AND has_schema_privilege(p.proowner,'routing','USAGE')
 AND has_schema_privilege(p.proowner,'public','USAGE')
 AND has_schema_privilege('routing','USAGE')
 AND has_function_privilege(p.oid,'EXECUTE')
 AND has_function_privilege(g.oid,p.oid,'EXECUTE')
 AND p.prosecdef AND p.provolatile='v' AND p.proowner='authdock_routing_owner'::regrole
 AND NOT (SELECT rolcanlogin OR rolinherit FROM pg_roles WHERE oid=p.proowner)
 AND p.proconfig=ARRAY['search_path=pg_catalog, pg_temp','app.tenant_id=','row_security=on']
 AND NOT EXISTS (SELECT FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner)))
     WHERE grantee NOT IN (p.proowner,g.oid) OR is_grantable)
 AND NOT EXISTS (SELECT FROM pg_proc f JOIN pg_namespace n ON n.oid=f.pronamespace
     WHERE n.nspname IN ('routing','platform') AND f.oid<>p.oid
       AND (has_function_privilege(f.oid,'EXECUTE') OR has_function_privilege(p.proowner,f.oid,'EXECUTE')))
 AND (SELECT count(*) FROM relations WHERE nspname='public'
      AND relname IN ('clients','applications','tenants') AND relrowsecurity AND relforcerowsecurity)=3
 AND EXISTS (SELECT FROM relations WHERE nspname='routing' AND relname='client_tenants'
      AND NOT relrowsecurity AND NOT relforcerowsecurity)
 -- No membership paths remain beyond the executor. Check direct, group and
 -- PUBLIC ACLs. This also rejects MAINTAIN without naming a PG17-only privilege.
 AND NOT EXISTS (SELECT FROM relations WHERE relowner IN (r.oid,g.oid,p.proowner))
 AND NOT EXISTS (SELECT FROM relations c CROSS JOIN LATERAL aclexplode(c.relacl) acl
     WHERE acl.grantee IN (0,r.oid,g.oid,p.proowner))
 AND NOT EXISTS (
     SELECT FROM column_grants a LEFT JOIN expected USING(schema_name,table_name,column_name)
     WHERE grantee IN (0,r.oid,g.oid,p.proowner) AND
       (is_grantable OR privilege_type<>'SELECT' OR NOT (
          (grantee=p.proowner AND expected.column_name IS NOT NULL)
          OR (grantee=r.oid AND r.rolname='authdock_test_router'
              AND schema_name='authdock_test' AND table_name='instance'
              AND column_name IN ('id','server_port','endpoint')))))
 AND NOT EXISTS (SELECT * FROM expected EXCEPT
     SELECT schema_name,table_name,column_name FROM column_grants WHERE grantee=p.proowner)
FROM pg_roles r CROSS JOIN pg_roles g CROSS JOIN pg_proc p
WHERE r.rolname=current_user AND g.rolname='authdock_router'
  AND p.oid='routing.resolve_client(uuid)'::regprocedure`
