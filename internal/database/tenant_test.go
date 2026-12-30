package database

import (
	"context"
	"errors"
	"testing"
)

func TestParseTenantID(t *testing.T) {
	const valid = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	id, err := ParseTenantID("AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA")
	if err != nil || id.String() != valid {
		t.Fatal("expected a normalized tenant UUID")
	}
	for _, value := range []string{
		"", " ", "T001", " " + valid, valid + " ", valid + "'",
		"00000000-0000-0000-0000-000000000000",
		"aaaaaaaaaaaa4aaa8aaaaaaaaaaaaaaa",
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaag",
		"aaaaaaaa_aaaa-4aaa-8aaa-aaaaaaaaaaaa",
	} {
		if got, err := ParseTenantID(value); !errors.Is(err, ErrInvalidTenantID) || got != (TenantID{}) {
			t.Errorf("accepted invalid tenant ID %q", value)
		}
	}
}

func TestTenantTxRejectsBeforeAcquire(t *testing.T) {
	// A nil pool would panic if either check tried to acquire a connection.
	runner := NewTenantTx(nil)
	unreachable := func(context.Context, DBTX) error {
		t.Fatal("callback must not run")
		return nil
	}
	if err := runner.Run(t.Context(), TenantID{}, unreachable); !errors.Is(err, ErrInvalidTenantID) {
		t.Fatalf("missing tenant: %v", err)
	}
	id, err := ParseTenantID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := runner.Run(ctx, id, unreachable); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled context: %v", err)
	}
}
