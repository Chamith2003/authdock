package database

import (
	"context"
	"errors"

	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ProvisioningRepository struct {
	pool *pgxpool.Pool
}

// NewProvisioningRepository requires a separate, execute-only platform pool.
// The ordinary runtime login has no privileges on the platform schema.
func NewProvisioningRepository(pool *pgxpool.Pool) *ProvisioningRepository {
	return &ProvisioningRepository{pool: pool}
}

// InsertTenant requires an explicit commit even if the server finishes the
// function after a client timeout. Never retry an ambiguous commit automatically.
func (r *ProvisioningRepository) InsertTenant(ctx context.Context, c platform.Creation) (string, error) {
	var actor pgtype.UUID
	if actor.Scan(c.OperatorID()) != nil || actor.Bytes == [16]byte{} {
		return "", platform.ErrDenied
	}
	input := c.Input()
	var id pgtype.UUID
	err := runTransaction(ctx, r.pool, func(ctx context.Context, q DBTX) error {
		var err error
		id, err = dbgen.New(q).CreateTenant(ctx, dbgen.CreateTenantParams{
			OperatorID: actor, Slug: input.Slug, Name: input.Name,
		})
		return err
	})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", provisioningError(err)
	}
	return id.String(), nil
}

// Do not return driver details, which may include SQL values or credentials.
func provisioningError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.SchemaName == "public" && pg.TableName == "tenants" {
		switch {
		case pg.Code == "23505" && pg.ConstraintName == "tenants_slug_key":
			return platform.ErrSlugTaken
		case pg.Code == "23514" && pg.ConstraintName == "tenants_slug_check":
			return platform.ErrInvalidSlug
		case pg.Code == "23514" && (pg.ConstraintName == "tenants_name_check" || pg.ConstraintName == "tenants_name_content_check"):
			return platform.ErrInvalidName
		}
	}
	return platform.ErrProvisioning
}
