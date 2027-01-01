package database

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/access"
	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The runner executes this test alone before the administrator seeds anything.
// Use the same SCRAM-only pools as the actual tests, including the runtime hook.
func TestLifecycleDestination(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_LIFECYCLE") != "1" {
		t.Skip("requires the marked lifecycle database")
	}
	cfg, err := config.Load()
	if err != nil || cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("expected disposable database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	runtime, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal("runtime configuration failed")
	}
	defer runtime.Close()
	provisioner := provisioningPool(t, ctx, cfg.DB)
	lifecycle := lifecyclePool(t, ctx, cfg.DB, 1)
	inviter := invitationPool(t, ctx, cfg.DB, 1)
	for role, pool := range map[string]*pgxpool.Pool{
		"authdock_runtime": runtime, "authdock_test_provisioner": provisioner, "authdock_test_lifecycle": lifecycle,
		"authdock_test_inviter": inviter,
	} {
		checkTestDestination(t, ctx, role, pool, cfg.DB.Port)
	}
	checkLifecyclePrivileges(t, ctx, lifecycle, runtime, provisioner)
	checkInvitationPrivileges(t, ctx, inviter)
}

func checkTestDestination(t *testing.T, ctx context.Context, role string, pool *pgxpool.Pool, port int) {
	t.Helper()
	var ok bool
	// CI publishes a dynamic host port. Inside the container the server
	// listens on 5432, and its local administrator uses a Unix socket.
	err := pool.QueryRow(ctx, `SELECT current_database()='authdock_tx_test'
			AND current_user=$1 AND session_user=current_user AND id=$2::uuid
			AND inet_server_port()=server_port
			AND CASE WHEN $3::boolean THEN endpoint='socket' AND server_port=5432
				ELSE endpoint='127.0.0.1' AND inet_server_addr()=inet '127.0.0.1' AND server_port=$4 END
			FROM authdock_test.instance`, role, os.Getenv("AUTHDOCK_TEST_INSTANCE_ID"),
		os.Getenv("AUTHDOCK_TEST_CONTAINER") == "1", port).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("check disposable destination and login for %s", role)
	}
}

func scenarioIDs(t *testing.T, ctx context.Context, pool *pgxpool.Pool, run string) (string, string) {
	t.Helper()
	var race, revoke string
	if err := pool.QueryRow(ctx, "SELECT race_id::text,revoke_id::text FROM authdock_test.runs WHERE id=$1", run).Scan(&race, &revoke); err != nil {
		t.Fatal("missing current lifecycle scenarios")
	}
	return race, revoke
}

func testTransitions(t *testing.T, ctx context.Context, single, multi *pgxpool.Pool, run string) {
	id, _ := scenarioIDs(t, ctx, single, run)
	pid := lifecyclePID(t, ctx, single)
	for round := 1; round <= 3; round++ {
		// A separate actor for each round lets the audit check catch duplicates
		// even if a different round loses one event.
		op := lifecycleOperator{fmt.Sprintf("52000000-0000-4000-8000-%012d", 100+round), id}
		service := platform.NewLifecycleService(op, NewLifecycleRepository(single))
		check := func(status string) {
			t.Helper()
			got, err := service.GetTenant(ctx, id)
			if err != nil || got != (platform.Tenant{ID: id, Slug: "m52-race-" + run, Name: "Race", Status: status}) {
				t.Fatalf("round %d expected isolated race tenant %s", round, status)
			}
		}
		check("active")
		// Reactivate first is a no-op but still holds the row lock.
		compete(t, ctx, multi, pid, op, platform.TenantReactivate, "unchanged", service.SuspendTenant)
		check("suspended")
		many := platform.NewLifecycleService(op, NewLifecycleRepository(multi))
		raceLifecycle(t, 8, 1, func(int) (bool, error) { return many.ReactivateTenant(ctx, id) })
		check("active")
		// In the opposite order both operations must commit a change.
		compete(t, ctx, multi, pid, op, platform.TenantSuspend, "changed", service.ReactivateTenant)
		check("active")
		if lifecyclePID(t, ctx, single) != pid {
			t.Fatal("waiting connection not reused cleanly")
		}
	}
}

// Hold the first transition open until PostgreSQL reports that the second
// backend is waiting for this transaction. Neither scheduling nor sleeps decide
// the order. The second operation always changes the state in these scenarios.
func compete(t *testing.T, parent context.Context, pool *pgxpool.Pool, waiter int, op lifecycleOperator,
	first platform.Operation, want string, second func(context.Context, string) (bool, error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal("begin competing transition")
	}
	defer tx.Rollback(parent)
	var result string
	if err := tx.QueryRow(ctx, "SELECT platform.change_tenant($1,$2,$3,NULL)", op.actor, op.target, string(first)).Scan(&result); err != nil || result != want {
		t.Fatalf("unexpected leading transition for %s", first)
	}
	releaseAfterWait(t, ctx, tx, waiter, time.Time{}, func(ctx context.Context) bool {
		changed, err := second(ctx, op.target)
		return changed && err == nil
	})
}

// Commit the leading transaction only after proving the other backend is
// blocked by it. An optional database deadline must fall inside the wait.
func releaseAfterWait(t *testing.T, parent context.Context, tx pgx.Tx, waiter int, expiry time.Time, second func(context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	done := make(chan bool, 1)
	go func() {
		done <- second(ctx)
		close(done)
	}()
	defer func() { cancel(); <-done }()
	for {
		var waiting bool
		if err := tx.QueryRow(ctx, "SELECT pg_backend_pid()=ANY(pg_blocking_pids($1))", waiter).Scan(&waiting); err != nil {
			t.Fatal("could not establish lock order before deadline")
		}
		if waiting {
			break
		}
		select {
		case <-done:
			t.Fatal("second transition finished before lock release")
		default:
		}
	}
	if !expiry.IsZero() {
		var pending bool
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp() < $1::timestamptz", expiry).Scan(&pending); err != nil || !pending {
			t.Fatal("waiter did not block before expiry")
		}
		if _, err := tx.Exec(ctx, "SELECT pg_sleep_until($1::timestamptz)", expiry); err != nil {
			t.Fatal("database expiry deadline")
		}
		var crossed bool
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp() >= $1::timestamptz AND pg_backend_pid()=ANY(pg_blocking_pids($2))", expiry, waiter).Scan(&crossed); err != nil || !crossed {
			t.Fatal("waiter did not span expiry")
		}
	}
	if err := tx.Commit(ctx); err != nil || !<-done {
		t.Fatal("unexpected competing result")
	}
}

// The runner commits an administrator-only grant removal between these two
// invocations. Neither phase receives administrator credentials.
func TestLifecycleRevocation(t *testing.T) {
	mode := os.Getenv("AUTHDOCK_TEST_LIFECYCLE")
	if mode == "" {
		t.Skip("requires a separate committed lifecycle grant")
	}
	cfg, err := config.Load()
	if err != nil || cfg.DB.Name != "authdock_tx_test" || (mode != "1" && mode != "revoked") {
		t.Fatal("invalid revocation setup")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool := lifecyclePool(t, ctx, cfg.DB, 1)
	run := os.Getenv("AUTHDOCK_TEST_RUN_ID")
	_, id := scenarioIDs(t, ctx, pool, run)
	target, err := ParseTenantID(id)
	if err != nil {
		t.Fatal("invalid revocation tenant")
	}
	op := lifecycleOperator{"52000000-0000-4000-8000-000000000002", id}
	service := platform.NewLifecycleService(op, NewLifecycleRepository(pool))
	want := "active"
	if mode == "revoked" {
		want = "suspended"
	}
	got, err := service.GetTenant(ctx, id)
	if err != nil || got.Slug != "m52-revoke-"+run || got.Status != want {
		t.Fatal("wrong revocation fixture or phase")
	}
	runtime, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal("runtime configuration failed")
	}
	defer runtime.Close()
	runner := NewTenantTx(runtime)
	var subject string
	if err := runner.Run(ctx, target, func(ctx context.Context, q DBTX) error {
		return q.QueryRow(ctx, "SELECT id::text FROM public.users WHERE tenant_id=$1", id).Scan(&subject)
	}); err != nil {
		t.Fatal("missing revocation subject")
	}
	auth := access.NewService(NewAuthorizationRepository(runner))
	who := access.VerifiedIdentity{Tenant: id, Subject: subject}
	check := func(want bool) {
		t.Helper()
		ok, err := auth.Authorize(ctx, who, id, "export-api", "item:export")
		if err != nil || ok != want {
			t.Fatal("unexpected fresh export decision")
		}
	}
	if mode == "1" {
		check(true)
		if changed, err := service.SuspendTenant(ctx, id); err != nil || !changed {
			t.Fatal("expected suspension")
		}
		check(false)
		return
	}
	if changed, err := service.ReactivateTenant(ctx, id); err != nil || !changed {
		t.Fatal("expected reactivation")
	}
	check(false)
	// A denial from a still-ineligible identity would be a false positive.
	principal, err := auth.Resolve(ctx, who, "export-api")
	if err != nil || len(principal.Permissions) != 0 {
		t.Fatal("expected eligible member with no grants")
	}
}
