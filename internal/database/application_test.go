package database

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Exercise sqlc's parameter binding and scanning without a database.
type applicationDB struct {
	DBTX
	queryRow func(context.Context, string, ...any) pgx.Row
}

func (db applicationDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return db.queryRow(ctx, sql, args...)
}

type applicationRow struct{ err error }

func (r applicationRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[1].(*string) = "Reservations"
	return dest[0].(*pgtype.UUID).Scan("11111111-1111-4111-8111-111111111111")
}

func TestApplicationGetByAudience(t *testing.T) {
	id, err := ParseTenantID("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New("query failed")
	for _, tc := range []struct {
		name           string
		queryErr, want error
	}{
		{"success", nil, nil},
		{"missing", pgx.ErrNoRows, ErrApplicationNotFound},
		{"database error", failure, failure},
		{"canceled", context.Canceled, context.Canceled},
		{"timeout", context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			db := applicationDB{queryRow: func(ctx context.Context, sql string, args ...any) pgx.Row {
				calls++
				if ctx != t.Context() || len(args) != 2 || args[0] != id.id || args[1] != "hotel-api" {
					t.Fatal("query must forward the caller context, tenant UUID and audience")
				}
				return applicationRow{err: tc.queryErr}
			}}
			got, err := NewApplicationRepository(db).GetByAudience(t.Context(), id, "hotel-api")
			if !errors.Is(err, tc.want) || calls != 1 {
				t.Fatalf("calls=%d err=%v, want one call and %v", calls, err, tc.want)
			}
			var want ApplicationSummary
			if tc.want == nil {
				want = ApplicationSummary{ID: "11111111-1111-4111-8111-111111111111", Name: "Reservations"}
			}
			if got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
		})
	}
}

func TestApplicationRejectsMissingTenant(t *testing.T) {
	db := applicationDB{queryRow: func(context.Context, string, ...any) pgx.Row {
		t.Fatal("missing tenant must fail before querying")
		return nil
	}}
	_, err := NewApplicationRepository(db).GetByAudience(t.Context(), TenantID{}, "shared-api")
	if !errors.Is(err, ErrInvalidTenantID) {
		t.Fatalf("expected invalid tenant, got %v", err)
	}
}
