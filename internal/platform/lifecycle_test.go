package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const testTenant = "aa000000-0000-4000-8000-000000000001"

type lifecyclePolicy struct {
	decision  Decision
	err       error
	requested Operation
	target    string
}

func (p *lifecyclePolicy) Authorize(_ context.Context, op Operation, target string) (Decision, error) {
	p.requested, p.target = op, target
	return p.decision, p.err
}

type lifecycleSpy struct {
	requests []LifecycleRequest
	err      error
}

func (s *lifecycleSpy) LookupTenant(_ context.Context, r LifecycleRequest) (Tenant, error) {
	s.requests = append(s.requests, r)
	if s.err != nil {
		return Tenant{}, s.err
	}
	return Tenant{ID: r.TenantID(), Status: "suspended"}, nil
}
func (s *lifecycleSpy) ChangeTenant(_ context.Context, r LifecycleRequest) (bool, error) {
	s.requests = append(s.requests, r)
	return s.err == nil, s.err
}

func TestLifecycleAuthority(t *testing.T) {
	policy := &lifecyclePolicy{}
	store := &lifecycleSpy{}
	service := NewLifecycleService(policy, store)
	invoke := map[Operation]func(context.Context, string) (bool, error){
		TenantRead: func(ctx context.Context, id string) (bool, error) {
			tenant, err := service.GetTenant(ctx, id)
			return tenant.Status == "suspended", err
		},
		TenantUpdate: func(ctx context.Context, id string) (bool, error) {
			return service.UpdateTenantName(ctx, id, "  New Name ")
		},
		TenantSuspend:    service.SuspendTenant,
		TenantReactivate: service.ReactivateTenant,
	}
	for op, call := range invoke {
		t.Run(string(op), func(t *testing.T) {
			store.requests = nil
			for _, d := range []Decision{
				{}, {testActor, "authdock-platform", false, op},
				{"", "authdock-platform", true, op},
				{testActor, "authdock-api", true, op},
				{testActor, "hotel-api", true, op},
				{testActor, "authdock-platform", true, TenantCreate},
			} {
				policy.decision = d
				if ok, err := call(t.Context(), testTenant); ok || err != ErrDenied {
					t.Fatal("unexpected authorization")
				}
			}
			policy.decision = Decision{testActor, "authdock-platform", true, op}
			for _, id := range []string{"", "bad", strings.Repeat("0", 32), "00000000-0000-0000-0000-000000000000", " " + testTenant} {
				if ok, err := call(t.Context(), id); ok || err != ErrInvalidTenantID {
					t.Fatal("accepted invalid ID")
				}
			}
			if len(store.requests) != 0 {
				t.Fatal("unauthorized or invalid request reached storage")
			}
			if ok, err := call(t.Context(), strings.ToUpper(testTenant)); !ok || err != nil {
				t.Fatalf("authorized request failed: %v", err)
			}
			if policy.requested != op || policy.target != testTenant || len(store.requests) != 1 {
				t.Fatal("incorrect policy check or write count")
			}
			got := store.requests[0]
			if got.Operation() != op || got.OperatorID() != testActor || got.TenantID() != testTenant {
				t.Fatal("wrong authorized request")
			}
			if (op == TenantUpdate && got.Name() != "New Name") || (op != TenantUpdate && got.Name() != "") {
				t.Fatal("wrong update fields")
			}
			store.err = ErrTenantNotFound
			if ok, err := call(t.Context(), testTenant); ok || err != ErrTenantNotFound {
				t.Fatal("missing tenant not reported")
			}
			store.err = nil
		})
	}
}

func TestLifecycleValidationAndFailures(t *testing.T) {
	policy := &lifecyclePolicy{decision: Decision{testActor, "authdock-platform", true, TenantUpdate}}
	store := &lifecycleSpy{}
	s := NewLifecycleService(policy, store)
	for _, name := range []string{"", "  ", "\u00a0\u2003\u3000", "bad\nname", "x\u007fy", "x\u0085y", "x\u009fy", "\xff", strings.Repeat("界", 101)} {
		if ok, err := s.UpdateTenantName(t.Context(), testTenant, name); ok || err != ErrInvalidName {
			t.Fatal("invalid name accepted")
		}
	}
	if _, err := NewLifecycleService(policy, nil).UpdateTenantName(t.Context(), testTenant, "Example"); err != ErrLifecycle {
		t.Fatal("nil store")
	}
	policy.err = errors.New("private detail")
	if _, err := s.GetTenant(t.Context(), testTenant); err != ErrAuthorization {
		t.Fatal("authorization error surfaced")
	}
	ctx, cancel := context.WithTimeout(t.Context(), -time.Second)
	defer cancel()
	if ok, err := s.SuspendTenant(ctx, testTenant); ok || err != context.DeadlineExceeded {
		t.Fatal("deadline ignored")
	}
	if ok, err := new(LifecycleService).ReactivateTenant(t.Context(), testTenant); ok || err != ErrDenied {
		t.Fatal("unconfigured service should deny")
	}
	if len(store.requests) != 0 {
		t.Fatal("failure reached storage")
	}
}

func TestReadOnlyPlatformOperator(t *testing.T) {
	// Even an allowed read decision must never authorize another operation.
	policy := &lifecyclePolicy{decision: Decision{testActor, "authdock-platform", true, TenantRead}}
	store := &lifecycleSpy{}
	writer := &recordingWriter{}
	service := NewLifecycleService(policy, store)
	ctx := t.Context()
	got, err := service.GetTenant(ctx, testTenant)
	if err != nil || got.ID != testTenant || len(store.requests) != 1 || store.requests[0].Operation() != TenantRead {
		t.Fatal("reader could not retrieve the authorized tenant")
	}
	for _, call := range []func(context.Context, string) (bool, error){
		func(ctx context.Context, id string) (bool, error) { return service.UpdateTenantName(ctx, id, "New") },
		service.SuspendTenant, service.ReactivateTenant,
	} {
		if changed, err := call(ctx, testTenant); changed || err != ErrDenied {
			t.Fatal("read permission authorized a mutation")
		}
	}
	if _, err := NewService(policy, writer).CreateTenant(ctx, TenantInput{"ok", "Example"}); !errors.Is(err, ErrDenied) {
		t.Fatal("read permission authorized creation")
	}
	if len(store.requests) != 1 || len(writer.calls) != 0 || ErrDenied.Error() != "platform operation denied" {
		t.Fatal("denial must be general and precede storage")
	}
}
