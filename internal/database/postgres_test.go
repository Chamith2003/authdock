package database

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
)

func TestConnectionTimeout(t *testing.T) {
	// A listening socket without a PostgreSQL handshake exercises the driver timeout.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	db := config.Database{
		Name: "authdock_test", Password: "fixture @:/", Port: ln.Addr().(*net.TCPAddr).Port,
		MaxConns: 2, ConnectTimeout: 200 * time.Millisecond,
	}
	pool, err := Open(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	cfg := pool.Config()
	if cfg.MaxConns != 2 || cfg.MinConns != 0 || cfg.ConnConfig.ConnectTimeout != db.ConnectTimeout ||
		cfg.ConnConfig.User != "authdock_runtime" || cfg.ConnConfig.Password != db.Password ||
		strings.Contains(cfg.ConnString(), db.Password) {
		t.Fatal("unexpected pool configuration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	start := time.Now()
	if err := pool.Ping(ctx); err == nil || ctx.Err() != nil || time.Since(start) < db.ConnectTimeout/2 {
		t.Fatal("expected the driver to time out before the outer request deadline")
	}
}

func TestPostgresConnectivity(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_POSTGRES") != "1" {
		t.Skip("set AUTHDOCK_TEST_POSTGRES=1 with a migrated disposable database and runtime login")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	pool, err := Open(t.Context(), cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(t.Context(), cfg.DB.PingTimeout)
	defer cancel()
	if pool.Ping(ctx) != nil {
		t.Fatal("database ping failed, check PostgreSQL, SCRAM login and runtime privileges")
	}
	var restricted bool
	err = pool.QueryRow(ctx, `
		SELECT current_user = 'authdock_runtime'
		   AND NOT has_table_privilege('public.users', 'SELECT,INSERT,UPDATE,DELETE')
		   AND NOT has_column_privilege('public.users', 'email', 'SELECT')
		   AND NOT has_any_column_privilege('public.credentials', 'SELECT')
	`).Scan(&restricted)
	if err != nil || !restricted {
		t.Fatal("expected the migrated database with a restricted runtime role")
	}
}
