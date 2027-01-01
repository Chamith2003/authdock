// Package database owns PostgreSQL pool construction and runtime role checks.
package database

import (
	"context"
	"errors"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open builds a lazy pool. The caller owns Close. Connectivity is checked
// on demand so a temporary database outage does not prevent HTTP startup.
func Open(ctx context.Context, db config.Database) (*pgxpool.Pool, error) {
	// Plaintext transport is confined to the loopback interface for local development.
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 port=5432 user=authdock_runtime sslmode=disable require_auth=scram-sha-256")
	if err != nil {
		return nil, errors.New("invalid PostgreSQL client settings, check PG environment variables")
	}
	cfg.ConnConfig.Database = db.Name
	cfg.ConnConfig.Port = uint16(db.Port)
	cfg.ConnConfig.Password = db.Password
	cfg.ConnConfig.ConnectTimeout = db.ConnectTimeout
	cfg.MaxConns = db.MaxConns
	cfg.MinConns = 0
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = time.Hour
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		ctx, cancel := context.WithTimeout(ctx, db.ConnectTimeout)
		defer cancel()
		return checkRuntimeRole(ctx, conn)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, errors.New("could not initialize PostgreSQL connection pool")
	}
	return pool, nil
}

// Reject privileged logins and session defaults that could survive a transaction.
func checkRuntimeRole(ctx context.Context, conn *pgx.Conn) error {
	const query = `
		SELECT current_user = 'authdock_runtime' AND session_user = current_user
		    AND nullif(current_setting('app.tenant_id', true), '') IS NULL
		    AND NOT (r.rolsuper OR r.rolbypassrls OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication)
		    AND NOT EXISTS (SELECT FROM pg_auth_members WHERE member = r.oid)
		    AND NOT has_database_privilege(current_database(), 'CREATE')
		    AND NOT has_schema_privilege('public', 'CREATE')
		    AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace = 'public'::regnamespace AND relowner = r.oid)
		FROM pg_roles r WHERE r.rolname = current_user`
	var allowed bool
	if err := conn.QueryRow(ctx, query).Scan(&allowed); err != nil || !allowed {
		return errors.New("PostgreSQL runtime role check failed")
	}
	return nil
}
