package database

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
)

func TestApplicationRepository(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_TENANT_TX") != "1" {
		t.Skip("set AUTHDOCK_TEST_TENANT_TX=1 with the disposable repository fixtures")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("repository tests require authdock_tx_test")
	}
	cfg.DB.MaxConns = 1
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	pool, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	runner := NewTenantTx(pool)
	a, err := ParseTenantID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseTenantID("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	if err != nil {
		t.Fatal(err)
	}
	const audience = "shared-api"
	pid := checkUnscoped(t, ctx, pool)
	t.Logf("repository MaxConns=1, backend PID %d", pid)

	t.Run("shared audience and bidirectional isolation", func(t *testing.T) {
		for _, pair := range [][2]TenantID{{a, b}, {b, a}} {
			own, other := pair[0], pair[1]
			err := runner.Run(ctx, own, func(ctx context.Context, q DBTX) error {
				if err := checkScope(ctx, q, own, pid); err != nil {
					return err
				}
				// The fixture has one application per tenant. IDs are generated
				// by PostgreSQL and the commit test can toggle tenant A's name.
				var want ApplicationSummary
				if err := q.QueryRow(ctx, "SELECT id::text, name FROM applications WHERE tenant_id = $1", own.String()).
					Scan(&want.ID, &want.Name); err != nil {
					return err
				}
				repo := NewApplicationRepository(q)
				got, err := repo.GetByAudience(ctx, own, audience)
				if err != nil || got != want {
					return fmt.Errorf("local lookup got %+v, want %+v, err=%v", got, want, err)
				}
				// Dropping either the tenant predicate or RLS would disclose a row here.
				if err := expectMissing(ctx, repo, other, audience); err != nil {
					return err
				}
				return expectMissing(ctx, repo, own, "absent-api")
			})
			if err != nil {
				t.Fatal(err)
			}
			checkReuse(t, ctx, pool, pid)
		}
	})

	t.Run("no transaction setting", func(t *testing.T) {
		// Deliberately omit set_config to prove that an explicit ID alone fails closed.
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if err := expectMissing(ctx, NewApplicationRepository(tx), a, audience); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("reads uncommitted change then rolls back", func(t *testing.T) {
		abort := errors.New("intentional rollback")
		err := runner.Run(ctx, b, func(ctx context.Context, q DBTX) error {
			if err := changeName(ctx, q, b); err != nil {
				return err
			}
			got, err := NewApplicationRepository(q).GetByAudience(ctx, b, audience)
			if err != nil || got.Name != "must roll back" {
				return fmt.Errorf("repository missed transaction-local write: %+v, err=%v", got, err)
			}
			return abort
		})
		if !errors.Is(err, abort) {
			t.Fatalf("expected intentional rollback, got %v", err)
		}
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
	})

	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			err := runner.Run(ctx, a, func(ctx context.Context, q DBTX) error {
				// Expire only the query context after acquiring the transaction.
				var queryCtx context.Context
				var stop context.CancelFunc
				if cause == context.Canceled {
					queryCtx, stop = context.WithCancel(ctx)
					stop()
				} else {
					queryCtx, stop = context.WithTimeout(ctx, 0)
					defer stop()
				}
				_, err := NewApplicationRepository(q).GetByAudience(queryCtx, a, audience)
				return err
			})
			if !errors.Is(err, cause) {
				t.Fatalf("expected %v, got %v", cause, err)
			}
			checkUnscoped(t, ctx, pool)
		})
	}
}

func expectMissing(ctx context.Context, repo *ApplicationRepository, tenant TenantID, audience string) error {
	got, err := repo.GetByAudience(ctx, tenant, audience)
	if !errors.Is(err, ErrApplicationNotFound) || got != (ApplicationSummary{}) {
		return fmt.Errorf("expected no application, got %+v, err=%v", got, err)
	}
	return nil
}
