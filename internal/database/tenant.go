package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrInvalidTenantID = errors.New("tenant ID must be a nonzero hyphenated UUID")

// TenantID carries a tenant selected by trusted application code.
// Its zero value cannot start a transaction.
type TenantID struct {
	id pgtype.UUID
}

// ParseTenantID validates syntax only. The caller must establish authority
// separately, before using a tenant selected by a client.
func ParseTenantID(value string) (TenantID, error) {
	var id pgtype.UUID
	if len(value) != 36 || id.Scan(value) != nil || id.Bytes == [16]byte{} {
		return TenantID{}, ErrInvalidTenantID
	}
	return TenantID{id: id}, nil
}

func (id TenantID) String() string { return id.id.String() }

// DBTX matches the query methods used by pgx-backed sqlc repositories.
type DBTX interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// TenantTx can be shared across requests. Each Run gets a separate transaction.
type TenantTx struct {
	pool *pgxpool.Pool
}

func NewTenantTx(pool *pgxpool.Pool) *TenantTx {
	return &TenantTx{pool: pool}
}

// Run binds a verified tenant for the lifetime of one transaction. Use the
// supplied context and queries synchronously, close rows, and return any error.
// Never issue transaction control or session-setting SQL in the callback.
func (s *TenantTx) Run(ctx context.Context, tenant TenantID, fn func(context.Context, DBTX) error) error {
	if !tenant.id.Valid || tenant.id.Bytes == [16]byte{} {
		return ErrInvalidTenantID
	}
	return runTransaction(ctx, s.pool, func(ctx context.Context, q DBTX) error {
		if _, err := q.Exec(ctx, "SELECT pg_catalog.set_config('app.tenant_id', $1, true)", tenant.String()); err != nil {
			return fmt.Errorf("bind tenant: %w", err)
		}
		return fn(ctx, q)
	})
}
