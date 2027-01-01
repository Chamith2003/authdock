package database

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/access"
	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type lifecycleOperator struct{ actor, target string }

var invalidDatabaseNames = []string{" ", "\u00a0\u2003\u3000", "\u2028\u2029", "a\nb", "x\u007fy", "x\u0085y", "x\u009fy"}

func (o lifecycleOperator) Authorize(_ context.Context, op platform.Operation, target string) (platform.Decision, error) {
	return platform.Decision{OperatorID: o.actor, Audience: "authdock-platform", Operation: op,
		Allowed: target == o.target && op != platform.TenantCreate}, nil
}

func lifecyclePool(t *testing.T, ctx context.Context, db config.Database, max int32) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 user=authdock_test_lifecycle sslmode=disable require_auth=scram-sha-256")
	if err != nil {
		t.Fatal("invalid lifecycle test configuration")
	}
	password := os.Getenv("AUTHDOCK_TEST_LIFECYCLE_PASSWORD")
	if password == "" || password == db.Password || password == os.Getenv("AUTHDOCK_TEST_PROVISIONER_PASSWORD") {
		t.Fatal("use separate lifecycle test credentials")
	}
	cfg.ConnConfig.Database = db.Name
	cfg.ConnConfig.Port = uint16(db.Port)
	cfg.ConnConfig.Password = password
	cfg.ConnConfig.ConnectTimeout = db.ConnectTimeout
	cfg.MaxConns = max
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("lifecycle pool setup failed")
	}
	t.Cleanup(pool.Close)
	if pool.Ping(ctx) != nil {
		t.Fatal("check disposable lifecycle login")
	}
	return pool
}

func checkLifecyclePrivileges(t *testing.T, ctx context.Context, lifecycle, runtime, provisioner *pgxpool.Pool) {
	t.Helper()
	var safe bool
	err := lifecycle.QueryRow(ctx, `
		SELECT current_user='authdock_test_lifecycle' AND session_user=current_user
		 AND NOT pg_has_role('authdock_lifecycle_owner','MEMBER')
		 AND NOT pg_has_role('authdock_provisioner','MEMBER')
		 AND NOT has_function_privilege('platform.create_tenant(uuid,text,text)','EXECUTE')
		 AND NOT has_schema_privilege('platform','CREATE')
		 AND NOT has_schema_privilege('authdock_lifecycle_owner','platform','CREATE')
		 AND NOT EXISTS (
		    SELECT FROM pg_roles WHERE rolname IN (current_user,'authdock_lifecycle_owner','authdock_lifecycle')
		    AND (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication
		         OR (rolname<>current_user AND rolcanlogin)))
		 AND NOT EXISTS (
		    SELECT FROM pg_class WHERE relnamespace IN ('public'::regnamespace,'platform'::regnamespace)
		    AND relkind IN ('r','v') AND (has_any_column_privilege(oid,'SELECT,INSERT,UPDATE')
		        OR has_table_privilege(oid,'DELETE,TRUNCATE')))
		 AND NOT has_column_privilege('authdock_lifecycle_owner','public.tenants','slug','UPDATE')
		 AND NOT has_column_privilege('authdock_lifecycle_owner','public.tenants','id','UPDATE')
		 AND NOT has_column_privilege('authdock_lifecycle_owner','public.tenants','created_at','UPDATE')
		 AND NOT has_any_column_privilege('authdock_lifecycle_owner','public.users','SELECT,UPDATE,INSERT')
		 AND NOT has_any_column_privilege('authdock_lifecycle_owner','platform.audit_events','SELECT,UPDATE')
		 AND (SELECT relforcerowsecurity AND relrowsecurity FROM pg_class WHERE oid='public.tenants'::regclass)
		 AND count(*)=2 AND bool_and(
		     p.prosecdef AND p.proowner='authdock_lifecycle_owner'::regrole
		     AND coalesce('search_path=pg_catalog, pg_temp'=ANY(p.proconfig),false)
		     AND EXISTS (SELECT FROM unnest(p.proconfig) setting WHERE setting LIKE 'app.tenant_id=%')
		     AND has_function_privilege(p.oid,'EXECUTE')
		     AND NOT has_function_privilege('authdock_runtime',p.oid,'EXECUTE')
		     AND NOT has_function_privilege('authdock_test_provisioner',p.oid,'EXECUTE')
		     AND NOT EXISTS (SELECT FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner))) a
		                     WHERE a.grantee=0 AND a.privilege_type='EXECUTE'))
		FROM pg_proc p WHERE p.pronamespace='platform'::regnamespace
		    AND proname IN ('get_tenant','change_tenant')`).Scan(&safe)
	if err != nil || !safe {
		t.Fatalf("lifecycle privileges or function security check failed: %v", err)
	}
	for _, pool := range []*pgxpool.Pool{runtime, provisioner} {
		err = pool.QueryRow(ctx, `SELECT NOT pg_has_role('authdock_lifecycle','MEMBER')
		     AND NOT has_any_column_privilege('public.tenants','INSERT,UPDATE')`).Scan(&safe)
		if err != nil || !safe {
			t.Fatal("unexpected lifecycle authority")
		}
	}
}

func TestLifecycle(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_LIFECYCLE") != "1" {
		t.Skip("enable with the disposable lifecycle fixture")
	}
	cfg, err := config.Load()
	if err != nil || cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("lifecycle requires authdock_tx_test")
	}
	id := os.Getenv("AUTHDOCK_TEST_RUN_ID")
	target, err := ParseTenantID(id)
	if err != nil || target.String() != id {
		t.Fatal("use the current fixture's canonical AUTHDOCK_TEST_RUN_ID")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	runtime, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	pool := lifecyclePool(t, ctx, cfg.DB, 1)
	checkLifecyclePrivileges(t, ctx, pool, runtime, provisioningPool(t, ctx, cfg.DB))
	op := lifecycleOperator{"52000000-0000-4000-8000-000000000001", id}
	repo := NewLifecycleRepository(pool)
	service := platform.NewLifecycleService(op, repo)
	checkTenant := func(name, status string) {
		t.Helper()
		got, err := service.GetTenant(ctx, id)
		if err != nil || got != (platform.Tenant{ID: id, Slug: "m52-" + id, Name: name, Status: status}) {
			t.Fatalf("unexpected tenant state, use a freshly seeded run: %v", err)
		}
	}
	// Never mutate shared M4 fixtures, even if the wrong ID is supplied.
	checkTenant("Lifecycle", "active")
	pid := lifecyclePID(t, ctx, pool)
	t.Run("database name validation", func(t *testing.T) {
		for _, name := range invalidDatabaseNames {
			_, err := pool.Exec(ctx, "SELECT platform.change_tenant($1,$2,'tenant:update',$3)", op.actor, id, name)
			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Code != "23514" || pg.ConstraintName != "tenants_name_content_check" {
				t.Fatal("expected database name constraint")
			}
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal("could not begin Unicode check")
		}
		defer tx.Rollback(ctx)
		var outcome string
		if err := tx.QueryRow(ctx, "SELECT platform.change_tenant($1,$2,'tenant:update',$3)", op.actor, id, "Café\u2003世界").Scan(&outcome); err != nil || outcome != "changed" {
			t.Fatal("valid Unicode name rejected")
		}
	})
	checkTenant("Lifecycle", "active")
	t.Run("missing, unauthorized and unapproved", func(t *testing.T) {
		missing := "52000000-0000-4000-8000-000000000099"
		if _, err := service.GetTenant(ctx, missing); err != platform.ErrDenied {
			t.Fatal("unexpected authority")
		}
		other := platform.NewLifecycleService(lifecycleOperator{op.actor, missing}, repo)
		if got, err := other.GetTenant(ctx, missing); got != (platform.Tenant{}) || err != platform.ErrTenantNotFound {
			t.Fatal("missing read")
		}
		if changed, err := other.SuspendTenant(ctx, missing); changed || err != platform.ErrTenantNotFound {
			t.Fatal("missing mutation")
		}
		if _, err := repo.LookupTenant(ctx, platform.LifecycleRequest{}); err != platform.ErrDenied {
			t.Fatal("empty read accepted")
		}
		if _, err := repo.ChangeTenant(ctx, platform.LifecycleRequest{}); err != platform.ErrDenied {
			t.Fatal("empty change accepted")
		}
	})
	requireChange := func(want bool) func(bool, error) {
		return func(changed bool, err error) {
			t.Helper()
			if err != nil || changed != want {
				t.Fatalf("changed=%t want %t, err=%v", changed, want, err)
			}
		}
	}
	changed, unchanged := requireChange(true), requireChange(false)
	changed(service.UpdateTenantName(ctx, id, "  Renamed  "))
	unchanged(service.UpdateTenantName(ctx, id, "Renamed"))
	unchanged(service.ReactivateTenant(ctx, id))
	checkTenant("Renamed", "active")

	// The M5.1 test constraint refuses this actor only at audit insertion.
	reject := platform.NewLifecycleService(lifecycleOperator{string(rejectedAudit), id}, repo)
	if changed, err := reject.SuspendTenant(ctx, id); changed || err != platform.ErrLifecycle {
		t.Fatal("expected audit failure")
	}
	if changed, err := reject.UpdateTenantName(ctx, id, "Rejected"); changed || err != platform.ErrLifecycle {
		t.Fatal("expected audit failure")
	}
	checkTenant("Renamed", "active")
	if lifecyclePID(t, ctx, pool) != pid {
		t.Fatal("expected connection reuse after commit and rollback")
	}

	checkAccess := lifecycleAccess(t, ctx, runtime, target)
	checkAccess(true)
	multi := lifecyclePool(t, ctx, cfg.DB, 4)
	concurrent := platform.NewLifecycleService(op, NewLifecycleRepository(multi))
	raceLifecycle(t, 8, 1, func(int) (bool, error) { return concurrent.SuspendTenant(ctx, id) })
	checkTenant("Renamed", "suspended")
	checkAccess(false)
	unchanged(service.SuspendTenant(ctx, id))
	changed(service.UpdateTenantName(ctx, id, "Paused"))
	checkTenant("Paused", "suspended")
	if changed, err := reject.ReactivateTenant(ctx, id); changed || err != platform.ErrLifecycle {
		t.Fatal("expected audit failure")
	}
	checkTenant("Paused", "suspended")
	changed(service.ReactivateTenant(ctx, id))
	unchanged(service.ReactivateTenant(ctx, id))
	checkAccess(true)

	// A name update and a status update must each survive either lock order.
	raceLifecycle(t, 2, 2, func(i int) (bool, error) {
		if i == 0 {
			return concurrent.UpdateTenantName(ctx, id, "Concurrent")
		}
		return concurrent.SuspendTenant(ctx, id)
	})
	checkTenant("Concurrent", "suspended")
	changed(service.ReactivateTenant(ctx, id))
	checkTenant("Concurrent", "active")
	checkAccess(true)
	if !t.Run("serialized transitions", func(t *testing.T) {
		testTransitions(t, ctx, pool, multi, id)
	}) {
		return
	}
	checkTenant("Concurrent", "active")
	checkAccess(true)

	stopped, stop := context.WithCancel(ctx)
	stop()
	if changed, err := service.SuspendTenant(stopped, id); changed || err != context.Canceled {
		t.Fatal("cancellation ignored")
	}
	t.Run("timeout while waiting for the tenant row", func(t *testing.T) {
		tx, err := multi.Begin(ctx)
		if err != nil {
			t.Fatal("could not start blocker")
		}
		defer tx.Rollback(ctx)
		// A function must restore even a nonempty caller setting before
		// the outer transaction ends. This transaction always rolls back.
		if _, err = tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", op.actor); err != nil {
			t.Fatal("could not bind test setting")
		}
		if _, err = tx.Exec(ctx, "SELECT platform.change_tenant($1,$2,'tenant:suspend',NULL)", op.actor, id); err != nil {
			t.Fatal("could not lock test tenant")
		}
		var status, restored string
		if err = tx.QueryRow(ctx, "SELECT status FROM platform.get_tenant($1)", id).Scan(&status); err != nil || status != "suspended" {
			t.Fatal("function did not bind the selected tenant")
		}
		if err = tx.QueryRow(ctx, "SELECT current_setting('app.tenant_id')").Scan(&restored); err != nil || restored != op.actor {
			t.Fatal("function changed the caller's tenant setting")
		}
		short, stop := context.WithTimeout(ctx, 250*time.Millisecond)
		defer stop()
		if changed, err := service.UpdateTenantName(short, id, "Timed out"); changed || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("deadline returned %v", err)
		}
	})
	checkTenant("Concurrent", "active")
	lifecyclePID(t, ctx, pool)
	multi.Close()
	if got, err := concurrent.GetTenant(ctx, id); got != (platform.Tenant{}) || err != platform.ErrLifecycle {
		t.Fatal("expected a sanitized error on read failure")
	}
	if ok, err := concurrent.SuspendTenant(ctx, id); ok || err != platform.ErrLifecycle {
		t.Fatal("expected a sanitized error on write failure")
	}
}

func lifecyclePID(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var pid int
	var clean bool
	if err := pool.QueryRow(ctx, "SELECT pg_backend_pid(), nullif(current_setting('app.tenant_id',true),'') IS NULL").Scan(&pid, &clean); err != nil || !clean {
		t.Fatal("leaked tenant setting on lifecycle connection")
	}
	return pid
}

func raceLifecycle(t *testing.T, n, want int, call func(int) (bool, error)) {
	t.Helper()
	type result struct {
		changed bool
		err     error
	}
	start := make(chan struct{})
	done := make(chan result, n)
	for i := range n {
		go func() {
			<-start
			changed, err := call(i)
			done <- result{changed, err}
		}()
	}
	close(start)
	count := 0
	for range n {
		r := <-done
		if r.err != nil {
			t.Errorf("competing operation failed: %v", r.err)
		}
		if r.changed {
			count++
		}
	}
	if count != want {
		t.Fatalf("got %d changes, expected %d", count, want)
	}
}

// Resolve real fixture subjects through the runtime role. Each decision below
// reuses the same M4 service and issues a fresh tenant-scoped query.
func lifecycleAccess(t *testing.T, ctx context.Context, pool *pgxpool.Pool, target TenantID) func(bool) {
	t.Helper()
	runner := NewTenantTx(pool)
	subject := func(status string) access.VerifiedIdentity {
		var id string
		err := runner.Run(ctx, target, func(ctx context.Context, q DBTX) error {
			return q.QueryRow(ctx, "SELECT id::text FROM public.users WHERE tenant_id=$1 AND status=$2", target.id, status).Scan(&id)
		})
		if err != nil {
			t.Fatalf("missing lifecycle subject: %v", err)
		}
		return access.VerifiedIdentity{Tenant: target.String(), Subject: id}
	}
	member, paused := subject("active"), subject("suspended")
	other := access.VerifiedIdentity{Tenant: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", Subject: "d0000000-0000-4000-8000-000000000001"}
	auth := access.NewService(NewAuthorizationRepository(runner))
	return func(active bool) {
		t.Helper()
		for _, tc := range []struct {
			who             access.VerifiedIdentity
			api, permission string
			want            bool
		}{
			{member, "life-api", "item:read", active},
			{member, "life-api", "item:export", false},
			{member, "off-api", "item:read", false},
			{member, "former-api", "item:read", false},
			{paused, "life-api", "item:read", false},
			{other, "hotel-api", "other:read", true},
		} {
			ok, err := auth.Authorize(ctx, tc.who, tc.who.Tenant, tc.api, tc.permission)
			if err != nil || ok != tc.want {
				t.Fatalf("fresh %s %s decision=%t want %t: %v", tc.api, tc.permission, ok, tc.want, err)
			}
		}
	}
}
