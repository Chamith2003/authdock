package database

import (
	"context"
	"errors"
	"fmt"

	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/jackc/pgx/v5"
)

// ErrApplicationNotFound covers absent and RLS-hidden applications alike.
var ErrApplicationNotFound = errors.New("application not found")

// ApplicationSummary is display metadata. It conveys no access or enabled state.
type ApplicationSummary struct {
	ID   string
	Name string
}

type ApplicationRepository struct {
	queries *dbgen.Queries
}

// NewApplicationRepository binds reads to the DBTX supplied by TenantTx.Run.
// Construct and use the repository entirely within that callback.
func NewApplicationRepository(q DBTX) *ApplicationRepository {
	return &ApplicationRepository{queries: dbgen.New(q)}
}

// GetByAudience uses the tenant-local unique key. The caller must supply the
// same trusted tenant used to start the transaction.
func (r *ApplicationRepository) GetByAudience(ctx context.Context, tenant TenantID, audience string) (ApplicationSummary, error) {
	if tenant == (TenantID{}) {
		return ApplicationSummary{}, ErrInvalidTenantID
	}
	row, err := r.queries.GetApplicationByAudience(ctx, dbgen.GetApplicationByAudienceParams{
		TenantID: tenant.id,
		Audience: audience,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ApplicationSummary{}, ErrApplicationNotFound
	}
	if err != nil {
		return ApplicationSummary{}, fmt.Errorf("get application by audience: %w", err)
	}
	return ApplicationSummary{ID: row.ID.String(), Name: row.Name}, nil
}
