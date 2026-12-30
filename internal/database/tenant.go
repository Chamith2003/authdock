package database

import (
	"context"
	"errors"
	"fmt"
	"time"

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

// Expose only query methods. The runner owns the transaction lifecycle.
type tenantQueries struct{ DBTX }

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
func (s *TenantTx) Run(ctx context.Context, tenant TenantID, fn func(context.Context, DBTX) error) (err error) {
	if !tenant.id.Valid || tenant.id.Bytes == [16]byte{} {
		return ErrInvalidTenantID
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tenant transaction: %w", err)
	}
	defer func() {
		// A canceled request still needs cleanup. pgx returns ErrTxClosed
		// after commit and discards a connection if rollback fails.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rollbackErr := tx.Rollback(cleanup); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			err = errors.Join(err, fmt.Errorf("rollback tenant transaction: %w", rollbackErr))
		}
	}()

	if _, err := tx.Exec(ctx, "SELECT pg_catalog.set_config('app.tenant_id', $1, true)", tenant.String()); err != nil {
		return fmt.Errorf("bind tenant: %w", err)
	}
	if err := fn(ctx, tenantQueries{tx}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tenant transaction: %w", err)
	}
	return nil
}
