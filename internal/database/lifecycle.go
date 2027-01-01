package database

import (
	"context"
	"errors"

	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type LifecycleRepository struct {
	pool *pgxpool.Pool
}

// NewLifecycleRepository takes an execute-only lifecycle pool. The functions
// bind the selected tenant locally and cannot provision new directories.
func NewLifecycleRepository(pool *pgxpool.Pool) *LifecycleRepository {
	return &LifecycleRepository{pool: pool}
}

func (r *LifecycleRepository) LookupTenant(ctx context.Context, req platform.LifecycleRequest) (platform.Tenant, error) {
	if req.Operation() != platform.TenantRead {
		return platform.Tenant{}, platform.ErrDenied
	}
	id, err := ParseTenantID(req.TenantID())
	if err != nil {
		return platform.Tenant{}, platform.ErrInvalidTenantID
	}
	var result platform.Tenant
	err = runTransaction(ctx, r.pool, func(ctx context.Context, q DBTX) error {
		row, err := dbgen.New(q).GetTenant(ctx, id.id)
		if errors.Is(err, pgx.ErrNoRows) {
			return platform.ErrTenantNotFound
		}
		if err != nil {
			return err
		}
		result = platform.Tenant{ID: row.ID.String(), Slug: row.Slug, Name: row.Name, Status: row.Status}
		return nil
	})
	if err != nil {
		return platform.Tenant{}, lifecycleError(ctx, err)
	}
	return result, nil
}

func (r *LifecycleRepository) ChangeTenant(ctx context.Context, req platform.LifecycleRequest) (bool, error) {
	var name pgtype.Text
	switch req.Operation() {
	case platform.TenantUpdate:
		name = pgtype.Text{String: req.Name(), Valid: true}
	case platform.TenantSuspend, platform.TenantReactivate:
	default:
		return false, platform.ErrDenied
	}
	id, err := ParseTenantID(req.TenantID())
	if err != nil {
		return false, platform.ErrInvalidTenantID
	}
	var actor pgtype.UUID
	if actor.Scan(req.OperatorID()) != nil || actor.Bytes == [16]byte{} {
		return false, platform.ErrDenied
	}
	var changed bool
	err = runTransaction(ctx, r.pool, func(ctx context.Context, q DBTX) error {
		outcome, err := dbgen.New(q).ChangeTenant(ctx, dbgen.ChangeTenantParams{
			OperatorID: actor, TenantID: id.id, Operation: string(req.Operation()), Name: name,
		})
		if err != nil {
			return err
		}
		switch outcome {
		case "missing":
			return platform.ErrTenantNotFound
		case "changed":
			changed = true
		case "unchanged":
		default:
			return platform.ErrLifecycle
		}
		return nil
	})
	if err != nil {
		return false, lifecycleError(ctx, err)
	}
	return changed, nil
}

// Keep SQL and connection details private. A lost commit reply can leave the
// outcome uncertain even when the context expired. Never replay a write here.
func lifecycleError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, platform.ErrTenantNotFound) {
		return platform.ErrTenantNotFound
	}
	return platform.ErrLifecycle
}
