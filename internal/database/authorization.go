package database

import (
	"context"
	"fmt"

	"github.com/Chamith2003/authdock/internal/access"
	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/jackc/pgx/v5/pgtype"
)

// AuthorizationRepository returns only complete, committed authorization reads.
// It keeps no per-request state and never queries a pool directly.
type AuthorizationRepository struct {
	transactions *TenantTx
}

func NewAuthorizationRepository(transactions *TenantTx) *AuthorizationRepository {
	return &AuthorizationRepository{transactions: transactions}
}

func (r *AuthorizationRepository) ReadGrants(ctx context.Context, who access.VerifiedIdentity, audience string) (access.GrantState, error) {
	tenant, err := ParseTenantID(who.Tenant)
	var subject pgtype.UUID
	if err != nil || len(who.Subject) != 36 || subject.Scan(who.Subject) != nil || subject.Bytes == [16]byte{} {
		return access.GrantState{}, nil
	}
	var state access.GrantState
	err = r.transactions.Run(ctx, tenant, func(ctx context.Context, q DBTX) error {
		rows, err := dbgen.New(q).ReadAuthorization(ctx, dbgen.ReadAuthorizationParams{
			TenantID: tenant.id, UserID: subject, Audience: audience,
		})
		if err != nil || len(rows) == 0 {
			return err
		}
		// Unique tenant/audience and membership keys make all rows refer
		// to one membership. Only the permission code varies.
		first := rows[0]
		state = access.GrantState{
			TenantStatus:       first.TenantStatus,
			AccountStatus:      first.AccountStatus,
			ApplicationEnabled: first.ApplicationEnabled,
			MembershipEnabled:  first.MembershipEnabled,
		}
		for _, row := range rows {
			if row.Code.Valid {
				state.Permissions = append(state.Permissions, row.Code.String)
			}
		}
		return nil
	})
	if err != nil {
		return access.GrantState{}, fmt.Errorf("read authorization: %w", err)
	}
	return state, nil
}
