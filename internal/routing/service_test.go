package routing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

const (
	client = "abcdef01-2345-6789-abcd-ef0123456789"
	tenant = "11111111-1111-1111-1111-111111111111"
	app    = "22222222-2222-2222-2222-222222222222"
)

type fakeLookup struct {
	calls  int
	key    string
	result Candidate
	err    error
	during func(context.Context)
}

func (f *fakeLookup) LookupClient(ctx context.Context, id ClientID) (Candidate, error) {
	f.calls++
	f.key = id.Value()
	if f.during != nil {
		f.during(ctx)
	}
	return f.result, f.err
}

func TestResolve(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		calls     int
	}{
		{"canonical", client, 1}, {"no version restriction", tenant, 1},
		{"empty", "", 0}, {"zero", "00000000-0000-0000-0000-000000000000", 0},
		{"upper", strings.ToUpper(client), 0}, {"leading space", " " + client, 0}, {"newline", client + "\n", 0},
		{"braces", "{" + client + "}", 0}, {"compact", strings.ReplaceAll(client, "-", ""), 0},
		{"not hex", "z" + client[1:], 0}, {"bad separator", strings.Replace(client, "-", "_", 1), 0},
		{"unicode", "é" + client[2:], 0}, {"oversize", strings.Repeat("a", 4096), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeLookup{result: Candidate{tenant, app}}
			s, err := NewService(f, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			r, err := s.Resolve(t.Context(), tc.raw)
			if f.calls != tc.calls {
				t.Fatalf("lookup calls = %d", f.calls)
			}
			if tc.calls == 0 {
				if err != ErrInvalidClient || r.Valid() || r != (Route{}) {
					t.Fatal("invalid client accepted")
				}
			} else if err != nil || !r.Valid() || r.ClientID() != tc.raw || f.key != tc.raw || r.TenantID() != tenant || r.ApplicationID() != app {
				t.Fatal("incorrect binding")
			}
		})
	}
}

func TestFailClosed(t *testing.T) {
	var zero Service
	if r, err := zero.Resolve(t.Context(), client); err != ErrRoutingUnavailable || r.Valid() {
		t.Fatal("uninitialized service")
	}
	if strings.Contains(fmt.Sprint(ClientID{client}, Route{ClientID{client}, tenant, app}), client) {
		t.Fatal("client appeared in formatted output")
	}
	valid := Candidate{tenant, app}
	for _, tc := range []struct {
		name        string
		row         Candidate
		cause, want error
	}{
		{"empty", Candidate{}, nil, ErrRoutingIntegrity},
		{"bad tenant", Candidate{"bad", app}, nil, ErrRoutingIntegrity},
		{"missing app", Candidate{tenant, ""}, nil, ErrRoutingIntegrity},
		{"zero app", Candidate{tenant, "00000000-0000-0000-0000-000000000000"}, nil, ErrRoutingIntegrity},
		{"unresolved", Candidate{}, ErrUnroutable, ErrUnroutable},
		{"multiple", valid, ErrRoutingIntegrity, ErrRoutingIntegrity},
		{"driver", valid, errors.New("sensitive " + client), ErrRoutingUnavailable},
		{"cancel", valid, fmt.Errorf("sensitive: %w", context.Canceled), context.Canceled},
		{"timeout", valid, fmt.Errorf("sensitive: %w", context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeLookup{result: tc.row, err: tc.cause}
			s, _ := NewService(f, time.Second)
			r, err := s.Resolve(t.Context(), client)
			if !errors.Is(err, tc.want) || err.Error() != tc.want.Error() || r != (Route{}) || f.calls != 1 {
				t.Fatal("unexpected error category or partial result")
			}
		})
	}
	if _, err := NewService(nil, time.Second); err == nil {
		t.Fatal("nil dependency")
	}
	if _, err := NewService(&fakeLookup{}, 0); err == nil {
		t.Fatal("missing timeout")
	}
	ctx, cancel := context.WithCancel(t.Context())
	f := &fakeLookup{result: valid, during: func(context.Context) { cancel() }}
	s, _ := NewService(f, time.Second)
	for range 2 {
		if r, err := s.Resolve(ctx, client); err != context.Canceled || r.Valid() {
			t.Fatal("cancellation lost")
		}
	}
	if f.calls != 1 {
		t.Fatal("retried canceled request")
	}
	f.during = func(ctx context.Context) { <-ctx.Done() }
	s, _ = NewService(f, time.Millisecond)
	if r, err := s.Resolve(t.Context(), client); err != context.DeadlineExceeded || r.Valid() {
		t.Fatal("service deadline lost")
	}
}

type valueLookup struct{}

func (valueLookup) LookupClient(context.Context, ClientID) (Candidate, error) {
	return Candidate{tenant, app}, nil
}

func TestLookupDependency(t *testing.T) {
	var absent *fakeLookup
	if s, err := NewService(absent, time.Second); err == nil || s != nil {
		t.Fatal("typed nil accepted")
	}
	for _, lookup := range []Lookup{valueLookup{}, &fakeLookup{result: Candidate{tenant, app}}} {
		s, err := NewService(lookup, time.Second)
		if err != nil {
			t.Fatal("valid dependency rejected")
		}
		if route, err := s.Resolve(t.Context(), client); err != nil || !route.Valid() {
			t.Fatal("valid dependency failed")
		}
	}
}

func TestRoutingRedaction(t *testing.T) {
	id := ClientID{client}
	row := Candidate{tenant, app}
	route := Route{id, tenant, app}
	for _, v := range []any{id, &id, row, &row, route, &route} {
		var out bytes.Buffer
		fmt.Fprintf(&out, "%v %+v %#v %v", v, v, v, fmt.Errorf("context %v", v))
		for _, h := range []slog.Handler{slog.NewTextHandler(&out, nil), slog.NewJSONHandler(&out, nil)} {
			slog.New(h).Info("route", "value", v)
		}
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal("marshal failed")
		}
		out.Write(data)
		for _, raw := range []string{client, tenant, app} {
			if strings.Contains(out.String(), raw) {
				t.Fatal("identifier disclosed")
			}
		}
	}
}
