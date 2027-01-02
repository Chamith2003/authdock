package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Expose only query methods. The runner owns the transaction lifecycle.
type transactionQueries struct{ DBTX }

// Both a pool and an already acquired connection can begin a transaction.
// Routing acquires separately so waiting for capacity has its own deadline.
type transactionStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

// runTransaction handles the shared lifecycle only. TenantTx supplies a
// verified scope, while platform creation binds a fresh UUID in PostgreSQL.
func runTransaction(ctx context.Context, pool transactionStarter, fn func(context.Context, DBTX) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() {
		// A canceled request still needs cleanup. pgx returns ErrTxClosed
		// after commit and discards a connection if rollback fails.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if rollbackErr := tx.Rollback(cleanup); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			err = errors.Join(err, fmt.Errorf("rollback transaction: %w", rollbackErr))
		}
	}()
	if err := fn(ctx, transactionQueries{tx}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	return nil
}
