package database

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testOperator string

const (
	creator       testOperator = "f0000000-0000-4000-8000-000000000001"
	rejectedAudit testOperator = "f0000000-0000-4000-8000-000000000002"
)

func (o testOperator) Authorize(_ context.Context, op platform.Operation, target string) (platform.Decision, error) {
	return platform.Decision{OperatorID: string(o), Audience: "authdock-platform", Operation: platform.TenantCreate,
		Allowed: op == platform.TenantCreate && target == ""}, nil
}

// Only the disposable fixture has a platform login. Never use the runtime
// password as a fallback or give the Go tests an administrator credential.
func provisioningPool(t *testing.T, ctx context.Context, db config.Database) *pgxpool.Pool {
	t.Helper()
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 user=authdock_test_provisioner sslmode=disable require_auth=scram-sha-256")
	if err != nil {
		t.Fatal("invalid test pool settings")
	}
	cfg.ConnConfig.Database = db.Name
	cfg.ConnConfig.Port = uint16(db.Port)
	cfg.ConnConfig.Password = os.Getenv("AUTHDOCK_TEST_PROVISIONER_PASSWORD")
	if cfg.ConnConfig.Password == "" || cfg.ConnConfig.Password == db.Password {
		t.Fatal("set a separate AUTHDOCK_TEST_PROVISIONER_PASSWORD")
	}
	cfg.ConnConfig.ConnectTimeout = db.ConnectTimeout
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("provisioning pool setup failed")
	}
	t.Cleanup(pool.Close)
	if pool.Ping(ctx) != nil {
		t.Fatal("check disposable provisioner login")
	}
	return pool
}

func TestProvisioning(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_PROVISIONING") != "1" {
		t.Skip("set AUTHDOCK_TEST_PROVISIONING=1 after installing the disposable platform fixture")
	}
	cfg, err := config.Load()
	if err != nil || cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("provisioning requires the disposable authdock_tx_test database")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	pool := provisioningPool(t, ctx, cfg.DB)
	runtime, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer runtime.Close()
	checkProvisioningPrivileges(t, ctx, pool, runtime)
	repo := NewProvisioningRepository(pool)
	service := platform.NewService(creator, repo)
	run := os.Getenv("AUTHDOCK_TEST_RUN_ID")
	if run == "" {
		run = strings.ToLower(rand.Text())
	} else if id, err := ParseTenantID(run); err != nil || id.String() != run {
		t.Fatal("use a fresh canonical UUID for AUTHDOCK_TEST_RUN_ID")
	}
	t.Logf("provisioning run_id=%s", run)
	input := func(kind string) platform.TenantInput {
		return platform.TenantInput{Slug: "m51-" + kind + "-" + run, Name: " Test Directory "}
	}

	t.Run("commit, RLS and duplicate", func(t *testing.T) {
		in := input("ok")
		result, err := service.CreateTenant(ctx, in)
		id, parseErr := ParseTenantID(result.ID)
		if err != nil || parseErr != nil || result.Slug != in.Slug || result.Name != "Test Directory" || result.Status != "active" {
			t.Fatalf("unexpected creation result, error %v", err)
		}
		if got, err := service.CreateTenant(ctx, in); err != platform.ErrSlugTaken || got != (platform.Tenant{}) {
			t.Fatalf("duplicate returned %v", err)
		}
		// An unfiltered read through the existing restricted role sees only
		// the new tenant, and only when its transaction binds the new UUID.
		err = NewTenantTx(runtime).Run(ctx, id, func(ctx context.Context, q DBTX) error {
			var isolated bool
			if err := q.QueryRow(ctx, "SELECT count(*)=1 AND bool_and(id=$1 AND status='active') FROM public.tenants", id.id).Scan(&isolated); err != nil {
				return err
			}
			if !isolated {
				return errors.New("wrong visible tenant")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		var visible int
		if runtime.QueryRow(ctx, "SELECT count(id) FROM public.tenants").Scan(&visible) != nil || visible != 0 {
			t.Fatal("unscoped tenant read")
		}
	})

	t.Run("concurrent slug conflict", func(t *testing.T) {
		in := input("race")
		const requests = 8
		start := make(chan struct{})
		results := make(chan error, requests)
		for range requests {
			go func() {
				<-start
				_, err := service.CreateTenant(ctx, in)
				results <- err
			}()
		}
		close(start)
		successes, conflicts := 0, 0
		for range requests {
			switch <-results {
			case nil:
				successes++
			case platform.ErrSlugTaken:
				conflicts++
			}
		}
		if successes != 1 || conflicts != requests-1 {
			t.Fatalf("got %d successes and %d conflicts", successes, conflicts)
		}
	})

	t.Run("audit failure rolls back both writes", func(t *testing.T) {
		in := input("retry")
		got, err := platform.NewService(rejectedAudit, repo).CreateTenant(ctx, in)
		if err != platform.ErrProvisioning || got != (platform.Tenant{}) {
			t.Fatalf("audit failure returned %v", err)
		}
		if _, err := service.CreateTenant(ctx, in); err != nil {
			t.Fatalf("slug still occupied after audit failure: %v", err)
		}
	})

	t.Run("database constraints", func(t *testing.T) {
		var actor pgtype.UUID
		if err := actor.Scan(string(creator)); err != nil {
			t.Fatal(err)
		}
		for _, tt := range []struct {
			slug, name string
			want       error
		}{
			{"BAD", "Test", platform.ErrInvalidSlug},
			{input("invalid").Slug, "", platform.ErrInvalidName},
		} {
			_, err := dbgen.New(pool).CreateTenant(ctx, dbgen.CreateTenantParams{OperatorID: actor, Slug: tt.slug, Name: tt.name})
			if provisioningError(err) != tt.want {
				t.Fatalf("expected %v from database", tt.want)
			}
		}
		if os.Getenv("AUTHDOCK_TEST_LIFECYCLE") == "1" {
			for _, name := range invalidDatabaseNames {
				_, err := dbgen.New(pool).CreateTenant(ctx, dbgen.CreateTenantParams{
					OperatorID: actor, Slug: input("invalid").Slug, Name: name,
				})
				if provisioningError(err) != platform.ErrInvalidName {
					t.Fatal("database accepted invalid tenant name or returned wrong error")
				}
			}
		}
	})

	t.Run("deadline during unique index wait", func(t *testing.T) {
		in := input("timeout")
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatal("begin test transaction")
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "SELECT platform.create_tenant($1,$2,$3)", string(creator), in.Slug, in.Name); err != nil {
			t.Fatal("could not hold test slug")
		}
		var clean bool
		if tx.QueryRow(ctx, "SELECT nullif(current_setting('app.tenant_id',true),'') IS NULL").Scan(&clean) != nil || !clean {
			t.Fatal("function leaked its tenant setting")
		}
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		defer cancel()
		if got, err := service.CreateTenant(short, in); !errors.Is(err, context.DeadlineExceeded) || got != (platform.Tenant{}) {
			t.Fatalf("expected deadline, got %v", err)
		}
		if err := tx.Rollback(ctx); err != nil {
			t.Fatal("rollback of test transaction failed")
		}
	})

	t.Run("cancellation, missing approval and unavailable database", func(t *testing.T) {
		in := input("failed")
		stopped, stop := context.WithCancel(ctx)
		stop()
		if _, err := service.CreateTenant(stopped, in); err != context.Canceled {
			t.Fatal("cancellation ignored")
		}
		if _, err := repo.InsertTenant(ctx, platform.Creation{}); err != platform.ErrDenied {
			t.Fatal("empty creation accepted")
		}
		closed := provisioningPool(t, ctx, cfg.DB)
		closed.Close()
		s := platform.NewService(creator, NewProvisioningRepository(closed))
		if got, err := s.CreateTenant(ctx, in); err != platform.ErrProvisioning || got != (platform.Tenant{}) {
			t.Fatal("expected sanitized failure without a result")
		}
	})
}

func checkProvisioningPrivileges(t *testing.T, ctx context.Context, pool, runtime *pgxpool.Pool) {
	t.Helper()
	var safe bool
	err := pool.QueryRow(ctx, `
		SELECT current_user = 'authdock_test_provisioner' AND session_user = current_user
		   AND has_function_privilege(p.oid, 'EXECUTE')
		   AND p.prosecdef AND p.proowner = 'authdock_tenant_creator'::regrole
		   AND NOT pg_has_role(p.proowner, 'MEMBER')
		   AND NOT has_schema_privilege('platform','CREATE')
		   AND NOT has_schema_privilege(p.proowner,'platform','CREATE')
		   AND NOT EXISTS (
		       SELECT FROM pg_roles WHERE rolname IN (current_user,'authdock_provisioner','authdock_tenant_creator')
		       AND (rolsuper OR rolbypassrls OR rolcreaterole OR rolcreatedb OR rolreplication
		            OR (rolname <> current_user AND rolcanlogin))
		   )
		   AND NOT EXISTS (
		       SELECT FROM pg_class WHERE relnamespace IN ('public'::regnamespace, 'platform'::regnamespace)
		       AND relkind IN ('r','v') AND (has_any_column_privilege(oid,'SELECT,INSERT,UPDATE')
		           OR has_table_privilege(oid,'DELETE,TRUNCATE'))
		   )
		   AND NOT has_any_column_privilege(p.proowner,'public.tenants','SELECT,UPDATE')
		   AND NOT has_any_column_privilege(p.proowner,'platform.audit_events','SELECT,UPDATE')
		FROM pg_proc p WHERE p.oid='platform.create_tenant(uuid,text,text)'::regprocedure`).Scan(&safe)
	if err != nil || !safe {
		t.Fatal("unsafe provisioning privileges")
	}
	err = runtime.QueryRow(ctx, `
		SELECT NOT has_schema_privilege('platform','USAGE')
		   AND NOT pg_has_role('authdock_provisioner','MEMBER')
		   AND NOT has_any_column_privilege('public.tenants','INSERT,UPDATE')
		   AND NOT has_function_privilege(p.oid,'EXECUTE')
		FROM pg_proc p WHERE pronamespace='platform'::regnamespace AND proname='create_tenant'`).Scan(&safe)
	if err != nil || !safe {
		t.Fatal("runtime has unexpected platform access")
	}
	_, err = runtime.Exec(ctx, "SELECT platform.create_tenant(gen_random_uuid(),'m51-forbidden','Forbidden')")
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "42501" {
		t.Fatal("runtime should be denied by PostgreSQL")
	}
}
