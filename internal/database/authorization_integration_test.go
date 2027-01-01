package database

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/access"
	"github.com/Chamith2003/authdock/internal/config"
)

func TestAuthorization(t *testing.T) {
	mode := os.Getenv("AUTHDOCK_TEST_AUTHORIZATION")
	if mode == "" {
		t.Skip("set AUTHDOCK_TEST_AUTHORIZATION=1 after loading the authorization fixtures")
	}
	if mode != "1" && mode != "revoked" {
		t.Fatal("expected AUTHDOCK_TEST_AUTHORIZATION=1 or revoked")
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DB.Name != "authdock_tx_test" {
		t.Fatal("authorization fixtures require authdock_tx_test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg.DB.MaxConns = 1
	pool, err := Open(ctx, cfg.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	runner := NewTenantTx(pool)
	repo := NewAuthorizationRepository(runner)
	service := access.NewService(repo)
	c := access.VerifiedIdentity{Tenant: "cccccccc-cccc-4ccc-8ccc-cccccccccccc", Subject: "c0000000-0000-4000-8000-000000000001"}
	d := access.VerifiedIdentity{Tenant: "dddddddd-dddd-4ddd-8ddd-dddddddddddd", Subject: "d0000000-0000-4000-8000-000000000001"}
	e := access.VerifiedIdentity{Tenant: "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee", Subject: "e0000000-0000-4000-8000-000000000001"}
	const hotel = "hotel-api"
	pid := checkUnscoped(t, ctx, pool)
	t.Logf("authorization mode=%s MaxConns=1 backend PID %d", mode, pid)

	t.Run("invoker view and restricted login", func(t *testing.T) {
		var safe bool
		err := pool.QueryRow(ctx, `
			SELECT current_user = 'authdock_runtime'
			   AND relowner <> current_user::regrole
			   AND reloptions @> ARRAY['security_invoker=true']
			   AND NOT has_any_column_privilege('public.credentials', 'SELECT')
			   AND NOT has_column_privilege('public.users', 'email', 'SELECT')
			   AND NOT has_column_privilege('public.users', 'display_name', 'SELECT')
			   AND NOT has_any_column_privilege('public.sessions', 'SELECT')
			   AND NOT has_any_column_privilege('public.action_tokens', 'SELECT')
			   AND NOT has_any_column_privilege('public.tenant_admins', 'SELECT')
			   AND NOT EXISTS (
			       SELECT FROM unnest(ARRAY['tenants','users','memberships','member_roles',
			           'role_permissions','permissions','roles']) AS r(rel)
			       WHERE has_any_column_privilege(rel, 'INSERT,UPDATE')
			          OR has_table_privilege(rel, 'DELETE,TRUNCATE')
			          OR NOT row_security_active(rel::regclass)
			   )
			   AND NOT EXISTS (SELECT FROM public.effective_permissions)
			FROM pg_class WHERE oid = 'public.effective_permissions'::regclass`).Scan(&safe)
		if err != nil || !safe {
			t.Fatalf("runtime privilege or unscoped view check failed: %v", err)
		}
		// Query the view directly without a WHERE clause to test RLS independently.
		for _, who := range []access.VerifiedIdentity{c, d} {
			tenant, err := ParseTenantID(who.Tenant)
			if err != nil {
				t.Fatal(err)
			}
			err = runner.Run(ctx, tenant, func(ctx context.Context, q DBTX) error {
				var local bool
				if err := q.QueryRow(ctx, `SELECT count(*) > 0 AND bool_and(tenant_id = $1)
					FROM public.effective_permissions`, who.Tenant).Scan(&local); err != nil {
					return err
				}
				if !local {
					return errors.New("invoker view did not isolate tenants")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("eligible and overlapping grants", func(t *testing.T) {
		want := []string{"reservation:read", "reservation:update"}
		if mode == "1" {
			want = append([]string{"reservation:cancel:any"}, want...)
		}
		state, err := repo.ReadGrants(ctx, c, hotel)
		if err != nil || !slices.Equal(state.Permissions, want) {
			t.Fatalf("unexpected view result: %+v, %v", state, err)
		}
		p, err := service.Resolve(ctx, c, hotel)
		if err != nil || p.Tenant != c.Tenant || p.Subject != c.Subject || p.Audience != hotel ||
			!slices.Equal(p.Permissions, want) {
			t.Fatalf("unexpected principal %+v, %v", p, err)
		}
		booking := access.Booking{Tenant: c.Tenant, Owner: "guest", Cancellable: true}
		if access.CanCancel(p, booking) != (mode == "1") {
			t.Fatal("booking policy did not reflect the current permission set")
		}
	})

	t.Run("isolation and connection reuse", func(t *testing.T) {
		for _, tc := range []struct {
			who             access.VerifiedIdentity
			api, permission string
			want            bool
		}{
			{c, hotel, "reservation:read", true},
			{d, hotel, "reservation:read", false},
			{d, hotel, "other:read", true},
			{c, hotel, "other:read", false},
			{c, "reports-api", "report:read", true},
			{c, "reports-api", "reservation:read", false},
			{c, hotel, "report:read", false},
			{c, hotel, "reservation:cancel:any", mode == "1"},
		} {
			ok, err := service.Authorize(ctx, tc.who, tc.who.Tenant, tc.api, tc.permission)
			if err != nil || ok != tc.want {
				t.Fatalf("%s %s: allowed=%v err=%v", tc.api, tc.permission, ok, err)
			}
			checkReuse(t, ctx, pool, pid)
		}
	})

	for name, tc := range map[string]struct {
		who access.VerifiedIdentity
		api string
	}{
		"suspended tenant": {e, hotel},
		"suspended user":   {access.VerifiedIdentity{Tenant: c.Tenant, Subject: "c0000000-0000-4000-8000-000000000002"}, hotel},
		"pending user":     {access.VerifiedIdentity{Tenant: c.Tenant, Subject: "c0000000-0000-4000-8000-000000000003"}, hotel},
		"unknown user":     {access.VerifiedIdentity{Tenant: c.Tenant, Subject: "c0000000-0000-4000-8000-000000000099"}, hotel},
		"foreign user":     {access.VerifiedIdentity{Tenant: c.Tenant, Subject: d.Subject}, hotel},
		"missing tenant":   {access.VerifiedIdentity{Subject: c.Subject}, hotel},
		"invalid tenant":   {access.VerifiedIdentity{Tenant: "invalid", Subject: c.Subject}, hotel},
		"invalid subject":  {access.VerifiedIdentity{Tenant: c.Tenant, Subject: "invalid"}, hotel},
		"unknown app":      {c, "unknown-api"},
		"disabled app":     {c, "disabled-api"},
		"missing member":   {c, "missing-api"},
		"disabled member":  {c, "former-api"},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := service.Resolve(ctx, tc.who, tc.api)
			if !errors.Is(err, access.ErrDenied) || p.Subject != "" || len(p.Permissions) != 0 {
				t.Fatalf("expected denial with no principal, got %+v err=%v", p, err)
			}
		})
	}
	for _, api := range []string{"no-roles-api", "empty-role-api"} {
		t.Run(api, func(t *testing.T) {
			p, err := service.Resolve(ctx, c, api)
			if err != nil || p.Subject != c.Subject || len(p.Permissions) != 0 {
				t.Fatalf("expected eligible member without grants, got %+v err=%v", p, err)
			}
			if ok, err := service.Authorize(ctx, c, c.Tenant, api, "reservation:read"); ok || err != nil {
				t.Fatal("empty permission set granted a privilege or raised an operational error")
			}
		})
	}

	t.Run("deadline waiting for pool", func(t *testing.T) {
		held, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Release()
		short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
		defer stop()
		ok, err := service.Authorize(short, c, c.Tenant, hotel, "reservation:read")
		if ok || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline failure, got %v, %v", ok, err)
		}
	})
	t.Run("canceled request", func(t *testing.T) {
		request, stop := context.WithCancel(ctx)
		stop()
		ok, err := service.Authorize(request, c, c.Tenant, hotel, "reservation:read")
		if ok || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v, %v", ok, err)
		}
	})
	checkReuse(t, ctx, pool, pid)
	t.Run("database unavailable", func(t *testing.T) {
		pool.Close()
		ok, err := service.Authorize(ctx, c, c.Tenant, hotel, "reservation:read")
		if ok || err == nil || errors.Is(err, access.ErrDenied) {
			t.Fatalf("expected operational failure, got %v, %v", ok, err)
		}
	})
}
