package database

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTenantTransactions(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_TENANT_TX") != "1" {
		t.Skip("set AUTHDOCK_TEST_TENANT_TX=1 with the disposable authdock_tx_test database")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("refusing to change fixtures outside authdock_tx_test")
	}
	a, err := ParseTenantID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseTenantID("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	if err != nil {
		t.Fatal(err)
	}
	open := func(t *testing.T, maxConns int32) *pgxpool.Pool {
		t.Helper()
		db := cfg.DB
		db.MaxConns = maxConns
		pool, err := Open(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}

	pool := open(t, 1)
	runner := NewTenantTx(pool)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pid := checkUnscoped(t, ctx, pool)
	t.Logf("MaxConns=1, PostgreSQL backend PID %d", pid)

	t.Run("isolation both directions", func(t *testing.T) {
		for _, pair := range [][2]TenantID{{a, b}, {b, a}} {
			own, other := pair[0], pair[1]
			err := runner.Run(ctx, own, func(ctx context.Context, q DBTX) error {
				if err := checkScope(ctx, q, own, pid); err != nil {
					return err
				}
				tag, err := q.Exec(ctx, "UPDATE applications SET name = 'forbidden' WHERE tenant_id = $1", other.String())
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 0 {
					return errors.New("cross-tenant update succeeded")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("commit and reuse", func(t *testing.T) {
		var committed string
		err := runner.Run(ctx, a, func(ctx context.Context, q DBTX) error {
			if err := checkScope(ctx, q, a, pid); err != nil {
				return err
			}
			// Toggle the value so a repeat run also proves that a change persisted.
			return q.QueryRow(ctx, `UPDATE applications SET name = CASE name WHEN 'A' THEN 'A2' ELSE 'A' END
				WHERE tenant_id = $1 RETURNING name`, a.String()).Scan(&committed)
		})
		if err != nil {
			t.Fatal(err)
		}
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
		checkName(t, ctx, runner, a, committed, pid)
	})

	t.Run("rollback and reuse", func(t *testing.T) {
		failure := errors.New("application failure")
		err := runner.Run(ctx, b, func(ctx context.Context, q DBTX) error {
			if err := changeName(ctx, q, b); err != nil {
				return err
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatalf("callback error lost: %v", err)
		}
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
	})

	t.Run("aborted commit", func(t *testing.T) {
		err := runner.Run(ctx, b, func(ctx context.Context, q DBTX) error {
			if err := changeName(ctx, q, b); err != nil {
				return err
			}
			// Simulate a caller accidentally swallowing a statement error.
			_, _ = q.Exec(ctx, "SELECT 1 / 0")
			return nil
		})
		if !errors.Is(err, pgx.ErrTxCommitRollback) {
			t.Fatalf("expected aborted commit, got %v", err)
		}
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
	})

	t.Run("panic rolls back", func(t *testing.T) {
		failure := errors.New("panic in callback")
		func() {
			defer func() {
				if recover() != failure {
					t.Fatal("expected the original panic")
				}
			}()
			_ = runner.Run(ctx, b, func(ctx context.Context, q DBTX) error {
				if err := changeName(ctx, q, b); err != nil {
					return err
				}
				panic(failure)
			})
		}()
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
	})

	t.Run("cancel before commit", func(t *testing.T) {
		request, stop := context.WithCancel(ctx)
		defer stop()
		err := runner.Run(request, b, func(ctx context.Context, q DBTX) error {
			if err := changeName(ctx, q, b); err != nil {
				return err
			}
			stop()
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context cancellation, got %v", err)
		}
		checkReuse(t, ctx, pool, pid)
		checkName(t, ctx, runner, b, "B", pid)
	})

	t.Run("deadline during query", func(t *testing.T) {
		request, stop := context.WithTimeout(ctx, 500*time.Millisecond)
		defer stop()
		var wrote bool
		err := runner.Run(request, b, func(ctx context.Context, q DBTX) error {
			if err := changeName(ctx, q, b); err != nil {
				return err
			}
			wrote = true
			_, err := q.Exec(ctx, "SELECT pg_sleep(5)")
			return err
		})
		if !wrote || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline during query, got %v", err)
		}
		// pgx may discard the socket when canceling an in-flight statement.
		nextPID := checkUnscoped(t, ctx, pool)
		checkName(t, ctx, runner, b, "B", nextPID)
	})

	t.Run("concurrent tenants", func(t *testing.T) {
		parallel := NewTenantTx(open(t, 2))
		overlap, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		entered := make(chan int, 2)
		release := make(chan struct{})
		done := make(chan error, 2)
		for _, tenant := range []TenantID{a, b} {
			go func() {
				done <- parallel.Run(overlap, tenant, func(ctx context.Context, q DBTX) error {
					var pid int
					if err := q.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
						return err
					}
					entered <- pid
					select {
					case <-release:
						return checkScope(ctx, q, tenant, pid)
					case <-ctx.Done():
						return ctx.Err()
					}
				})
			}()
		}
		// Both transactions must be open before either reads a tenant record.
		var pids [2]int
		for i := range pids {
			select {
			case pids[i] = <-entered:
			case err := <-done:
				t.Fatalf("transaction ended before overlap: %v", err)
			case <-overlap.Done():
				t.Fatal(overlap.Err())
			}
		}
		close(release)
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if pids[0] == pids[1] {
			t.Fatal("expected two simultaneous PostgreSQL connections")
		}
		t.Logf("overlapping backend PIDs %v", pids)
	})

	t.Run("reject session default", func(t *testing.T) {
		t.Setenv("PGOPTIONS", "-c app.tenant_id="+a.String())
		if open(t, 1).Ping(ctx) == nil {
			t.Fatal("accepted a session-wide tenant default")
		}
	})
}

// These probes deliberately omit tenant filters to exercise PostgreSQL RLS.
func checkUnscoped(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var pid, visible int
	var clean bool
	err := pool.QueryRow(ctx, `SELECT pg_backend_pid(), count(tenant_id),
		current_user = 'authdock_runtime' AND nullif(current_setting('app.tenant_id', true), '') IS NULL
		FROM applications`).Scan(&pid, &visible, &clean)
	if err != nil || !clean || visible != 0 {
		t.Fatalf("unscoped connection: clean=%v visible=%d err=%v", clean, visible, err)
	}
	tag, err := pool.Exec(ctx, "UPDATE applications SET name = 'forbidden'")
	if err != nil || tag.RowsAffected() != 0 {
		t.Fatalf("unscoped update: rows=%d err=%v", tag.RowsAffected(), err)
	}
	return pid
}

func checkReuse(t *testing.T, ctx context.Context, pool *pgxpool.Pool, pid int) {
	t.Helper()
	if next := checkUnscoped(t, ctx, pool); next != pid {
		t.Fatalf("connection changed from PID %d to %d", pid, next)
	}
}

func checkScope(ctx context.Context, q DBTX, id TenantID, pid int) error {
	var ok bool
	err := q.QueryRow(ctx, `SELECT pg_backend_pid() = $1 AND count(tenant_id) = 1
		AND bool_and(tenant_id = $2) FROM applications`, pid, id.String()).Scan(&ok)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("wrong physical connection or visible tenant for %s", id)
	}
	return nil
}

func changeName(ctx context.Context, q DBTX, id TenantID) error {
	tag, err := q.Exec(ctx, "UPDATE applications SET name = 'must roll back' WHERE tenant_id = $1", id.String())
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("expected to update exactly one fixture")
	}
	return nil
}

func checkName(t *testing.T, ctx context.Context, runner *TenantTx, id TenantID, want string, pid int) {
	t.Helper()
	var got string
	err := runner.Run(ctx, id, func(ctx context.Context, q DBTX) error {
		if err := checkScope(ctx, q, id, pid); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT name FROM applications WHERE tenant_id = $1", id.String()).Scan(&got)
	})
	if err != nil || got != want {
		t.Fatalf("expected %q, got %q, err=%v", want, got, err)
	}
}
