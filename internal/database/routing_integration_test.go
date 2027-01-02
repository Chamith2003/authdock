package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/routing"
	"github.com/jackc/pgx/v5/pgconn"
)

// The registered suite needs only the sixth-role setup from M6.2. All state
// changes, lock coordination and fault injection run on the private harness.
func TestRouting(t *testing.T) {
	mode := os.Getenv("AUTHDOCK_TEST_ROUTING")
	if mode != "1" && mode != "isolated" {
		t.Skip("requires the registered disposable routing login")
	}
	cfg, err := config.LoadRouting()
	if err != nil || cfg.User != "authdock_test_router" || cfg.Name != "authdock_tx_test" || cfg.MaxConns != 1 {
		t.Fatal("expected the single-connection disposable router")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	r, err := OpenRouting(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	checkTestDestination(t, ctx, cfg.User, r.pool, cfg.Port)
	var unknown string
	if err := r.pool.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&unknown); err != nil {
		t.Fatal("synthetic identifier unavailable")
	}
	t.Run("identity", func(t *testing.T) {
		var failure *pgconn.PgError
		if _, err := r.pool.Exec(ctx, "SELECT client_id FROM routing.client_tenants LIMIT 0"); !errors.As(err, &failure) || failure.Code != "42501" {
			t.Fatal("registry read was not denied")
		}
		requireRoute(t, ctx, r, unknown, "", "")
	})
	t.Run("acquisition", func(t *testing.T) {
		held, err := r.pool.Acquire(ctx)
		if err != nil {
			t.Fatal("cannot occupy routing pool")
		}
		defer held.Release()
		started := time.Now()
		got, err := r.Resolve(ctx, unknown)
		if !errors.Is(err, context.DeadlineExceeded) || got.Valid() || time.Since(started) > cfg.AcquireTimeout+time.Second || ctx.Err() != nil {
			t.Fatal("acquisition deadline")
		}
		caller, stop := context.WithTimeout(ctx, 10*time.Millisecond)
		defer stop()
		if _, err := r.Resolve(caller, unknown); !errors.Is(err, context.DeadlineExceeded) || caller.Err() == nil {
			t.Fatal("earlier caller deadline")
		}
	})
	if mode == "isolated" {
		testIsolatedRoutes(t, ctx, r, cfg)
	}
	t.Run("shutdown", func(t *testing.T) {
		if r.pool.Stat().AcquiredConns() != 0 {
			t.Fatal("routing connection leaked")
		}
		r.Close()
		if got, err := r.Resolve(ctx, unknown); got.Valid() || err != routing.ErrRoutingUnavailable {
			t.Fatal("closed pool returned route or rejection")
		}
	})
}

func requireRoute(t *testing.T, ctx context.Context, r *Router, key, tenant, app string) {
	t.Helper()
	got, err := r.Resolve(ctx, key)
	if tenant == "" {
		if err != routing.ErrUnroutable || got != (routing.Route{}) {
			t.Fatal("expected generic rejection")
		}
	} else if err != nil || !got.Valid() || got.ClientID() != key || got.TenantID() != tenant || got.ApplicationID() != app {
		t.Fatal("wrong route binding")
	}
	if r.pool.Stat().AcquiredConns() != 0 {
		t.Fatal("connection retained after lookup")
	}
}

func routingPID(t *testing.T, ctx context.Context, r *Router) uint32 {
	t.Helper()
	var pid uint32
	var clean bool
	if err := r.pool.QueryRow(ctx, `SELECT pg_backend_pid(),nullif(current_setting('app.tenant_id',true),'') IS NULL
     AND current_setting('row_security')='on'`).Scan(&pid, &clean); err != nil || !clean {
		t.Fatal("unclean routing session")
	}
	return pid
}

// The temporary cluster's Python parent performs a fixed set of administrative
// actions. The Go binary gets only the router password, never the admin login.
func barrier(t *testing.T, step string, pid uint32) {
	t.Helper()
	fmt.Println("SYNC", step, pid)
	var ack string
	if _, err := fmt.Scanln(&ack); err != nil || ack != "ok" {
		t.Fatal("missing fixture acknowledgement")
	}
}

func testIsolatedRoutes(t *testing.T, ctx context.Context, r *Router, cfg config.Routing) {
	var f struct{ A, B, App, Other, Web, Mobile, POS, Retail, Disabled, Off, Retired string }
	if json.Unmarshal([]byte(os.Getenv("AUTHDOCK_TEST_ROUTING_DATA")), &f) != nil || f.A == "" || f.B == "" || f.A == f.B {
		t.Fatal("invalid isolated fixture")
	}
	t.Run("bindings", func(t *testing.T) {
		pid := routingPID(t, ctx, r)
		requireRoute(t, ctx, r, f.Web, f.A, f.App)
		requireRoute(t, ctx, r, f.Retail, f.B, f.App)
		requireRoute(t, ctx, r, f.Mobile, f.A, f.App)
		requireRoute(t, ctx, r, f.POS, f.A, f.Other)
		for _, key := range []string{f.Disabled, f.Off, f.Retired} {
			requireRoute(t, ctx, r, key, "", "")
		}
		barrier(t, "suspend", 0)
		requireRoute(t, ctx, r, f.Web, "", "")
		requireRoute(t, ctx, r, f.Retail, f.B, f.App)
		barrier(t, "reactivate", 0)
		requireRoute(t, ctx, r, f.Web, f.A, f.App)
		requireRoute(t, ctx, r, f.Off, "", "")
		requireRoute(t, ctx, r, f.Disabled, "", "")
		if routingPID(t, ctx, r) != pid {
			t.Fatal("expected physical connection reuse")
		}
	})
	t.Run("privileges", func(t *testing.T) {
		wrong := cfg
		wrong.Password += "-invalid"
		if unexpected, err := OpenRouting(ctx, wrong); unexpected != nil || err != routing.ErrRoutingUnavailable {
			if unexpected != nil {
				unexpected.Close()
			}
			t.Fatal("unexpected credential validation outcome")
		}
		var version int
		if err := r.pool.QueryRow(ctx, "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
			t.Fatal("missing server version")
		}
		cases := []string{"excess", "write", "read", "owner", "indirect", "admin", "force", "rls"}
		if version >= 160000 {
			cases = append(cases, "switch", "grantor")
		}
		if version >= 170000 {
			cases = append(cases, "maintain")
		}
		for _, name := range cases {
			// Keep a verified backend across the administrator's committed change.
			held, err := r.pool.Acquire(ctx)
			if err != nil {
				t.Fatal("baseline checkout")
			}
			pid := held.Conn().PgConn().PID()
			valid := func(want bool) bool {
				var ok bool
				return held.QueryRow(ctx, routingRoleSQL, cfg.User, cfg.Name).Scan(&ok) == nil && ok == want
			}
			if !valid(true) {
				held.Release()
				t.Fatal("baseline identity failed")
			}
			func() {
				defer held.Release()
				barrier(t, name, pid)
				if !valid(false) {
					t.Fatal("expected an explicit false identity result")
				}
			}()
			// The original pool has a single idle backend. Also test the predicate
			// independently, so an SQL/connection error cannot count as rejection.
			if got, err := r.Resolve(ctx, f.Web); err != routing.ErrRoutingUnavailable || got != (routing.Route{}) {
				t.Fatal("drift accepted on checkout")
			}
			if name == "excess" {
				bad, err := OpenRouting(ctx, cfg)
				if bad != nil {
					bad.Close()
				}
				if err != routing.ErrRoutingUnavailable || bad != nil {
					t.Fatal("excess privileges accepted")
				}
			}
			barrier(t, "restore-"+name, pid)
			requireRoute(t, ctx, r, f.Web, f.A, f.App)
		}

	})
	for _, tc := range []struct {
		name string
		want error
	}{
		{"cancel", context.Canceled}, {"timeout", context.DeadlineExceeded}, {"disconnect", routing.ErrRoutingUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pid := routingPID(t, ctx, r)
			barrier(t, "lock", 0)
			call, stop := context.WithCancel(ctx)
			defer stop()
			done := make(chan error, 1)
			go func() {
				got, err := r.Resolve(call, f.Web)
				if got != (routing.Route{}) {
					err = errors.New("partial route")
				}
				done <- err
			}()
			barrier(t, tc.name, pid) // parent must see this backend waiting on its lock
			if tc.name == "cancel" {
				stop()
			}
			select {
			case err := <-done:
				if err != tc.want || ctx.Err() != nil {
					t.Fatal("unexpected interrupted lookup outcome")
				}
			case <-time.After(cfg.QueryTimeout + 3*time.Second):
				t.Fatal("unbounded lookup")
			}
			barrier(t, "unlock", 0)
			// Discard runs asynchronously. A bounded lookup on the only slot
			// proves capacity returned. requireRoute also checks zero checkouts.
			requireRoute(t, ctx, r, f.Retail, f.B, f.App)
			if routingPID(t, ctx, r) == pid {
				t.Log("clean backend reused")
			} else {
				t.Log("clean replacement backend verified")
			}
		})
	}
	testConcurrentRouting(t, ctx, cfg, f.Web, f.Retail, f.A, f.B, f.App)
}

// The only custom hook is an acquisition signal. SQL and credentials never
// enter the test output. The fixture owner independently observes lock waits.
type waitingKey struct{}
type routingObserver struct{}

func (routingObserver) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}
func (routingObserver) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (routingObserver) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if start, ok := ctx.Value(waitingKey{}).(chan struct{}); ok {
		close(start)
	}
	return ctx
}
func (routingObserver) TraceAcquireEnd(context.Context, *pgxpool.Pool, pgxpool.TraceAcquireEndData) {}

type lookupResult struct {
	route routing.Route
	err   error
}

func asyncRoute(ctx context.Context, r *Router, key string) <-chan lookupResult {
	done := make(chan lookupResult, 1)
	go func() {
		route, err := r.Resolve(ctx, key)
		done <- lookupResult{route, err}
	}()
	return done
}

func awaitRoute(t *testing.T, done <-chan lookupResult, want error, key, tenant, app string) {
	t.Helper()
	select {
	case got := <-done:
		if got.err != want || (want != nil && got.route != (routing.Route{})) ||
			(want == nil && (!got.route.Valid() || got.route.ClientID() != key || got.route.TenantID() != tenant || got.route.ApplicationID() != app)) {
			t.Fatal("incorrect concurrent result")
		}
	case <-time.After(6 * time.Second):
		t.Fatal("stalled route")
	}
}

func testConcurrentRouting(t *testing.T, ctx context.Context, cfg config.Routing, web, retail, a, b, app string) {
	t.Run("parallel", func(t *testing.T) {
		two := cfg
		two.MaxConns = 2
		two.QueryTimeout = 7 * time.Second
		r, err := OpenRouting(ctx, two)
		if err != nil {
			t.Fatal("parallel startup")
		}
		defer r.Close()
		barrier(t, "lock", 0)
		first := asyncRoute(ctx, r, web)
		second := asyncRoute(ctx, r, retail)
		barrier(t, "both", 0)
		barrier(t, "unlock", 0)
		awaitRoute(t, first, nil, web, a, app)
		awaitRoute(t, second, nil, retail, b, app)
		if r.pool.Stat().AcquiredConns() != 0 {
			t.Fatal("parallel checkout leaked")
		}
	})
	for _, name := range []string{"competition", "drain"} {
		t.Run(name, func(t *testing.T) {
			one := cfg
			one.QueryTimeout = 7 * time.Second
			pc, err := routingPoolConfig(one)
			if err != nil {
				t.Fatal("invalid pool configuration")
			}
			pc.ConnConfig.Tracer = routingObserver{}
			pool, err := pgxpool.NewWithConfig(ctx, pc)
			if err != nil {
				t.Fatal("observed pool startup")
			}
			defer pool.Close()
			service, err := routing.NewService(&routingRepository{pool, one.AcquireTimeout, one.QueryTimeout}, one.AcquireTimeout+one.QueryTimeout)
			if err != nil {
				t.Fatal("service startup")
			}
			r := &Router{service, pool}
			pid := routingPID(t, ctx, r)
			barrier(t, "lock", 0)
			active := asyncRoute(ctx, r, web)
			barrier(t, name, pid)
			started := make(chan struct{})
			wait, cancel := context.WithCancel(context.WithValue(ctx, waitingKey{}, started))
			defer cancel()
			before := pool.Stat().CanceledAcquireCount()
			waiter := asyncRoute(wait, r, retail)
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("waiter did not start")
			}
			closed := make(chan struct{})
			if name == "competition" {
				cancel()
				awaitRoute(t, waiter, context.Canceled, "", "", "")
			} else {
				closing := make(chan struct{})
				go func() { close(closing); r.Close(); close(closed) }()
				<-closing
				// The waiting checkout has a shorter deadline than the blocked
				// request. Close must keep draining the active request.
				awaitRoute(t, waiter, context.DeadlineExceeded, "", "", "")
				select {
				case <-closed:
					t.Fatal("closed with an active checkout")
				default:
				}
			}
			if pool.Stat().CanceledAcquireCount() <= before {
				t.Fatal("no canceled checkout observed")
			}
			barrier(t, "unlock", 0)
			awaitRoute(t, active, nil, web, a, app)
			if name == "competition" {
				requireRoute(t, ctx, r, retail, b, app)
			} else {
				select {
				case <-closed:
				case <-time.After(4 * time.Second):
					t.Fatal("shutdown stalled")
				}
				r.Close()
				awaitRoute(t, asyncRoute(ctx, r, retail), routing.ErrRoutingUnavailable, "", "", "")
			}
			if pool.Stat().AcquiredConns() != 0 {
				t.Fatal("retained checkout")
			}
		})
	}
}
