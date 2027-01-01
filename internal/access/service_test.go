package access

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type readFunc func(context.Context, VerifiedIdentity, string) (GrantState, error)

func (f readFunc) ReadGrants(ctx context.Context, who VerifiedIdentity, audience string) (GrantState, error) {
	return f(ctx, who, audience)
}

func eligible() GrantState {
	return GrantState{
		TenantStatus: "active", AccountStatus: "active",
		ApplicationEnabled: true, MembershipEnabled: true,
		Permissions: []string{"update", "read", "read"},
	}
}

func TestServiceResolvesFreshGrants(t *testing.T) {
	who := VerifiedIdentity{"hotel", "member"}
	state := eligible()
	service := NewService(readFunc(func(ctx context.Context, id VerifiedIdentity, aud string) (GrantState, error) {
		if id != who || aud != "hotel-api" || ctx != t.Context() {
			t.Fatal("wrong lookup context")
		}
		return state, nil
	}))
	p, err := service.Resolve(t.Context(), who, "hotel-api")
	if err != nil || p.Subject != who.Subject || !slices.Equal(p.Permissions, []string{"read", "update"}) {
		t.Fatalf("unexpected principal %+v, %v", p, err)
	}
	if !slices.Equal(state.Permissions, eligible().Permissions) {
		t.Fatal("resolver mutated repository data")
	}
	for _, want := range []bool{true, false} {
		ok, err := service.Authorize(t.Context(), who, "hotel", "hotel-api", "update")
		if err != nil || ok != want {
			t.Fatalf("want %v, got %v, %v", want, ok, err)
		}
		state.Permissions = []string{"read"}
	}
}

func TestServiceDenyByDefault(t *testing.T) {
	who := VerifiedIdentity{"hotel", "member"}
	for name, change := range map[string]func(*GrantState){
		"missing":           func(s *GrantState) { *s = GrantState{} },
		"suspended tenant":  func(s *GrantState) { s.TenantStatus = "suspended" },
		"suspended account": func(s *GrantState) { s.AccountStatus = "suspended" },
		"pending account":   func(s *GrantState) { s.AccountStatus = "pending" },
		"unexpected status": func(s *GrantState) { s.TenantStatus = "unknown" },
		"disabled app":      func(s *GrantState) { s.ApplicationEnabled = false },
		"disabled member":   func(s *GrantState) { s.MembershipEnabled = false },
		"malformed grant":   func(s *GrantState) { s.Permissions = append(s.Permissions, "") },
	} {
		t.Run(name, func(t *testing.T) {
			state := eligible()
			change(&state)
			s := NewService(readFunc(func(context.Context, VerifiedIdentity, string) (GrantState, error) {
				return state, nil
			}))
			p, err := s.Resolve(t.Context(), who, "api")
			if !errors.Is(err, ErrDenied) || p.Subject != "" || len(p.Permissions) != 0 {
				t.Fatal("denial must return no principal")
			}
			if ok, err := s.Authorize(t.Context(), who, "hotel", "api", "read"); ok || err != nil {
				t.Fatal("expected policy denial")
			}
		})
	}
}

func TestServiceRejectsMissingContext(t *testing.T) {
	s := NewService(readFunc(func(context.Context, VerifiedIdentity, string) (GrantState, error) {
		t.Fatal("invalid input reached repository")
		return GrantState{}, nil
	}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Resolve(ctx, VerifiedIdentity{"hotel", "member"}, "api"); !errors.Is(err, context.Canceled) {
		t.Fatal("expected cancellation before the grant lookup")
	}
	for _, tc := range []struct{ tenant, subject, target, api, permission string }{
		{"", "member", "", "api", "read"},
		{"hotel", "", "hotel", "api", "read"},
		{"hotel", "member", "other", "api", "read"},
		{"hotel", "member", "hotel", "", "read"},
		{"hotel", "member", "hotel", "api", ""},
	} {
		ok, err := s.Authorize(t.Context(), VerifiedIdentity{tc.tenant, tc.subject}, tc.target, tc.api, tc.permission)
		if ok || err != nil {
			t.Fatal("expected denial before read")
		}
	}
}

func TestServiceFailsClosed(t *testing.T) {
	who := VerifiedIdentity{"hotel", "member"}
	for _, cause := range []error{errors.New("storage unavailable"), context.DeadlineExceeded, context.Canceled} {
		s := NewService(readFunc(func(context.Context, VerifiedIdentity, string) (GrantState, error) {
			return eligible(), cause // even partial data must be discarded
		}))
		if ok, err := s.Authorize(t.Context(), who, "hotel", "api", "read"); ok || !errors.Is(err, cause) {
			t.Fatal("operational error must deny and preserve cause")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	s := NewService(readFunc(func(context.Context, VerifiedIdentity, string) (GrantState, error) {
		cancel()
		return eligible(), nil
	}))
	if ok, err := s.Authorize(ctx, who, "hotel", "api", "read"); ok || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled lookup granted access")
	}
}
