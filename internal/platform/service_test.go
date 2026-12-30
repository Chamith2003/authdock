package platform

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const testActor = "f0000000-0000-4000-8000-000000000001"

type authorizerFunc func(context.Context) (Decision, error)

func (f authorizerFunc) Authorize(ctx context.Context, _ Operation, _ string) (Decision, error) {
	return f(ctx)
}

func approve(context.Context) (Decision, error) {
	return Decision{testActor, "authdock-platform", true, TenantCreate}, nil
}

type recordingWriter struct {
	calls []Creation
	err   error
}

func (w *recordingWriter) InsertTenant(_ context.Context, c Creation) (string, error) {
	w.calls = append(w.calls, c)
	return "cc000000-0000-4000-8000-000000000001", w.err
}

func TestPlatformAuthority(t *testing.T) {
	writer := &recordingWriter{}
	for _, tt := range []struct {
		name     string
		decision Decision
	}{
		{"anonymous", Decision{}},
		{"missing operator", Decision{"", "authdock-platform", true, TenantCreate}},
		{"zero operator", Decision{"00000000-0000-0000-0000-000000000000", "authdock-platform", true, TenantCreate}},
		{"invalid operator", Decision{"admin", "authdock-platform", true, TenantCreate}},
		{"tenant administrator", Decision{testActor, "authdock-api", true, TenantCreate}},
		{"application permission", Decision{testActor, "hotel-api", true, TenantCreate}},
		{"no grant", Decision{testActor, "authdock-platform", false, TenantCreate}},
		{"different operation", Decision{testActor, "authdock-platform", true, TenantRead}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			auth := authorizerFunc(func(context.Context) (Decision, error) { return tt.decision, nil })
			got, err := NewService(auth, writer).CreateTenant(t.Context(), TenantInput{"ok", "Example"})
			if !errors.Is(err, ErrDenied) || got != (Tenant{}) || len(writer.calls) != 0 {
				t.Fatal("expected denial before persistence")
			}
		})
	}
	if _, err := new(Service).CreateTenant(t.Context(), TenantInput{}); !errors.Is(err, ErrDenied) {
		t.Fatal("unconfigured service must deny before validation")
	}
}

func TestTenantInput(t *testing.T) {
	writer := &recordingWriter{}
	s := NewService(authorizerFunc(approve), writer)
	for _, value := range []string{"", "a", " Acme ", "ab ", "ABC", "9ab", "-a", "a_b", "école", "ab\n", strings.Repeat("a", 64)} {
		if _, err := s.CreateTenant(t.Context(), TenantInput{value, "Good"}); !errors.Is(err, ErrInvalidSlug) {
			t.Errorf("slug %q got %v", value, err)
		}
	}
	for _, value := range []string{"", "  ", "\u2003", "\u00a0\u3000", "bad\x00", "a\nb", "x\u009fy", "\xff", strings.Repeat("界", 101)} {
		if _, err := s.CreateTenant(t.Context(), TenantInput{"ab", value}); !errors.Is(err, ErrInvalidName) {
			t.Errorf("name %q got %v", value, err)
		}
	}
	if len(writer.calls) != 0 {
		t.Fatal("invalid input reached the writer")
	}
	for _, in := range []TenantInput{{"ab", " X "}, {"a-", "  Test  Name  "}, {"ac", "\u3000Café 世界\u00a0"}, {strings.Repeat("a", 63), strings.Repeat("界", 100)}} {
		got, err := s.CreateTenant(t.Context(), in)
		in.Name = strings.TrimSpace(in.Name)
		if err != nil || got != (Tenant{"cc000000-0000-4000-8000-000000000001", in.Slug, in.Name, "active"}) {
			t.Fatalf("unexpected tenant %v, error %v", got, err)
		}
		c := writer.calls[len(writer.calls)-1]
		if c.OperatorID() != testActor || c.Input() != in {
			t.Fatal("wrong operator or input")
		}
	}
}

func TestCreationFailures(t *testing.T) {
	in := TenantInput{"ab", "Example"}
	writer := &recordingWriter{err: ErrSlugTaken}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	s := NewService(authorizerFunc(func(ctx context.Context) (Decision, error) {
		calls++
		d, _ := approve(ctx)
		switch calls {
		case 2:
			return d, errors.New("sensitive authorization details")
		case 3:
			cancel()
		}
		return d, nil
	}), writer)
	for _, want := range []error{ErrSlugTaken, ErrAuthorization, context.Canceled, context.Canceled} {
		got, err := s.CreateTenant(ctx, in)
		if got != (Tenant{}) || err != want {
			t.Fatalf("got %v, %v, want empty tenant and %v", got, err, want)
		}
	}
	if calls != 3 || len(writer.calls) != 1 {
		t.Fatal("decision reused or failed call reached writer")
	}
	if _, err := NewService(authorizerFunc(approve), nil).CreateTenant(t.Context(), in); err != ErrProvisioning {
		t.Fatal("missing writer must fail")
	}
}
