package database

import (
	"context"
	"errors"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/routing"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Router owns a dedicated pool. Its consumer must defer Close after startup.
type Router struct {
	service *routing.Service
	pool    *pgxpool.Pool
}

func OpenRouting(ctx context.Context, c config.Routing) (*Router, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pool, err := openRoutingPool(ctx, c)
	if err != nil {
		return nil, err
	}
	repo := &routingRepository{pool, c.AcquireTimeout, c.QueryTimeout}
	service, err := routing.NewService(repo, c.AcquireTimeout+c.QueryTimeout)
	if err != nil {
		pool.Close()
		return nil, err
	}
	return &Router{service, pool}, nil
}

// Close waits for active checkouts. Stop accepting work before draining.
func (r *Router) Close() {
	if r != nil && r.pool != nil {
		r.pool.Close()
	}
}

func (r *Router) Resolve(ctx context.Context, client string) (routing.Route, error) {
	if r == nil {
		return routing.Route{}, routing.ErrRoutingUnavailable
	}
	return r.service.Resolve(ctx, client)
}

type routingRepository struct {
	pool                         *pgxpool.Pool
	acquireTimeout, queryTimeout time.Duration
}

func (r *routingRepository) LookupClient(ctx context.Context, key routing.ClientID) (routing.Candidate, error) {
	var id pgtype.UUID
	if id.Scan(key.Value()) != nil || !id.Valid || id.Bytes == [16]byte{} {
		return routing.Candidate{}, routing.ErrInvalidClient
	}

	wait, stop := context.WithTimeout(ctx, r.acquireTimeout)
	conn, err := r.pool.Acquire(wait)
	waitErr := wait.Err()
	stop()
	if err != nil {
		return routing.Candidate{}, storageError(waitErr, err)
	}
	defer conn.Release()
	if waitErr != nil {
		return routing.Candidate{}, waitErr
	}

	query, cancel := context.WithTimeout(ctx, r.queryTimeout)
	defer cancel()
	return lookupInTransaction(query, conn, id)
}

func lookupInTransaction(query context.Context, conn transactionStarter, id pgtype.UUID) (routing.Candidate, error) {
	var rows []dbgen.ResolveClientRow
	err := runTransaction(query, conn, func(ctx context.Context, q DBTX) error {
		var err error
		rows, err = dbgen.New(q).ResolveClient(ctx, id)
		return err
	})
	// Even an empty result is meaningful only after the transaction succeeds.
	if err != nil || query.Err() != nil {
		return routing.Candidate{}, storageError(query.Err(), err)
	}
	return routeCandidate(rows)
}

func routeCandidate(rows []dbgen.ResolveClientRow) (routing.Candidate, error) {
	if len(rows) == 0 {
		return routing.Candidate{}, routing.ErrUnroutable
	}
	if len(rows) != 1 {
		return routing.Candidate{}, routing.ErrRoutingIntegrity
	}
	row := rows[0]
	if !row.TenantID.Valid || !row.AppID.Valid || row.TenantID.Bytes == [16]byte{} || row.AppID.Bytes == [16]byte{} {
		return routing.Candidate{}, routing.ErrRoutingIntegrity
	}
	return routing.Candidate{TenantID: row.TenantID.String(), ApplicationID: row.AppID.String()}, nil
}

func storageError(ctxErr, err error) error {
	if ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	return routing.ErrRoutingUnavailable
}
