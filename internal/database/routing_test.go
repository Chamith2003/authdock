package database

import (
	"context"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"strings"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/routing"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestRouteCandidate(t *testing.T) {
	type row = dbgen.ResolveClientRow
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	good := row{TenantID: id, AppID: id}
	for _, tc := range []struct {
		rows []row
		want error
	}{
		{nil, routing.ErrUnroutable}, {[]row{good}, nil}, {[]row{good, good}, routing.ErrRoutingIntegrity},
		{[]row{{AppID: id}}, routing.ErrRoutingIntegrity},
		{[]row{{TenantID: id, AppID: pgtype.UUID{Valid: true}}}, routing.ErrRoutingIntegrity},
	} {
		got, err := routeCandidate(tc.rows)
		if err != tc.want || (err != nil && got != (routing.Candidate{})) || (err == nil && got.TenantID != id.String()) {
			t.Fatal("unexpected candidate")
		}
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		if storageError(nil, fmt.Errorf("sensitive: %w", cause)) != cause {
			t.Fatal("context identity lost")
		}
	}
}

func TestRoutingStartup(t *testing.T) {
	if r, err := OpenRouting(t.Context(), config.Routing{}); err == nil || r != nil {
		t.Fatal("invalid configuration")
	}
	cfg := config.Routing{Name: "sample", User: "sample_router", Password: "synthetic", Port: 1, MaxConns: 1, ConnectTimeout: time.Second, AcquireTimeout: time.Second, QueryTimeout: time.Second}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r, err := OpenRouting(ctx, cfg); !errors.Is(err, context.Canceled) || r != nil {
		t.Fatal("ignored startup cancellation")
	}
	t.Setenv("PGSERVICE", "unexpected")
	if r, err := OpenRouting(t.Context(), cfg); err != routing.ErrRoutingUnavailable || r != nil {
		t.Fatal("accepted alternate service")
	}
}

func TestRoutingEnvironment(t *testing.T) {
	cfg := config.Routing{Name: "sample", User: "example_router", Password: "synthetic", Port: 49160,
		MaxConns: 2, ConnectTimeout: time.Second, AcquireTimeout: time.Second, QueryTimeout: time.Second}
	for _, key := range strings.Fields("PGUSER PGHOST PGHOSTADDR PGPORT PGDATABASE PGPASSWORD PGPASSFILE PGSERVICE PGSERVICEFILE PGOPTIONS PGCONNECT_TIMEOUT PGTARGETSESSIONATTRS PGSSLMODE PGSSLKEY PGSSLROOTCERT PGCHANNELBINDING PGREQUIREAUTH PGMINPROTOCOLVERSION PGMAXPROTOCOLVERSION") {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "invalid setting")
			if pool, err := routingPoolConfig(cfg); pool != nil || err != routing.ErrRoutingUnavailable {
				t.Fatal("ambient setting accepted")
			}
		})
	}
	for _, alter := range []func(*config.Routing){
		func(c *config.Routing) { c.User = "postgres" },
		func(c *config.Routing) { c.Password = "" },
		func(c *config.Routing) { c.MaxConns = 11 },
		func(c *config.Routing) { c.Port = 65536 },
		func(c *config.Routing) { c.AcquireTimeout = 1 << 62 },
		func(c *config.Routing) { c.QueryTimeout = -1 },
		func(c *config.Routing) { c.ConnectTimeout = 0 },
	} {
		bad := cfg
		alter(&bad)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if r, err := OpenRouting(ctx, bad); r != nil || err == nil || errors.Is(err, context.Canceled) {
			t.Fatal("invalid direct configuration passed validation")
		}
	}
	var zero Router
	zero.Close()
	zero.Close()
	if got, err := zero.Resolve(t.Context(), "11111111-1111-1111-1111-111111111111"); got.Valid() || err != routing.ErrRoutingUnavailable {
		t.Fatal("zero router returned a route")
	}
}

// Return a real-looking row through the generated scanner, then lose the commit reply.
type brokenCommit struct {
	pgx.Tx
	rows                  singleCandidate
	committed, rolledBack bool
}

func (b *brokenCommit) Begin(context.Context) (pgx.Tx, error)                   { return b, nil }
func (b *brokenCommit) Query(context.Context, string, ...any) (pgx.Rows, error) { return &b.rows, nil }
func (b *brokenCommit) Commit(context.Context) error {
	b.committed = true
	return errors.New("lost reply")
}
func (b *brokenCommit) Rollback(ctx context.Context) error {
	_, b.rolledBack = ctx.Deadline()
	return pgx.ErrTxClosed
}

type singleCandidate struct {
	pgx.Rows
	scanned, closed bool
}

func (r *singleCandidate) Close()     { r.closed = true }
func (r *singleCandidate) Err() error { return nil }
func (r *singleCandidate) Next() bool { return !r.scanned }
func (r *singleCandidate) Scan(dest ...any) error {
	r.scanned = true
	for i, d := range dest {
		*d.(*pgtype.UUID) = pgtype.UUID{Bytes: [16]byte{byte(i + 1)}, Valid: true}
	}
	return nil
}

func TestRoutingCommitFailure(t *testing.T) {
	tx := new(brokenCommit)
	got, err := lookupInTransaction(t.Context(), tx, pgtype.UUID{Bytes: [16]byte{3}, Valid: true})
	if err != routing.ErrRoutingUnavailable || got != (routing.Candidate{}) || !tx.committed ||
		!tx.rolledBack || !tx.rows.scanned || !tx.rows.closed {
		t.Fatal("partial route or missing cleanup after failed commit")
	}
}
