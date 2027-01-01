package database

import (
	"context"
	"errors"
	"time"

	"github.com/Chamith2003/authdock/internal/database/internal/dbgen"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type InvitationRepository struct{ pool *pgxpool.Pool }

// NewInvitationRepository requires a dedicated authdock_inviter executor.
func NewInvitationRepository(pool *pgxpool.Pool) *InvitationRepository {
	return &InvitationRepository{pool: pool}
}

func (r *InvitationRepository) ApplyInvitation(ctx context.Context, req platform.InvitationRequest) (platform.InvitationResult, error) {
	var empty platform.InvitationResult
	args := dbgen.OwnerInvitationParams{Operation: string(req.Operation())}
	if args.OperatorID.Scan(req.OperatorID()) != nil || args.OperatorID.Bytes == [16]byte{} {
		return empty, platform.ErrDenied
	}
	target, err := ParseTenantID(req.TenantID())
	if err != nil {
		return empty, platform.ErrInvalidTenantID
	}
	args.TenantID = target.id
	if req.Operation() != platform.InvitationIssue {
		if args.InvitationID.Scan(req.InvitationID()) != nil || args.InvitationID.Bytes == [16]byte{} {
			return empty, platform.ErrInvitationID
		}
	}
	switch req.Operation() {
	case platform.InvitationIssue, platform.InvitationReissue:
		if req.Operation() == platform.InvitationIssue {
			args.Email = pgtype.Text{String: req.Email(), Valid: true}
		}
		digest := req.Digest()
		args.Digest = digest[:]
		args.TtlSeconds = pgtype.Int4{Int32: int32(req.TTL() / time.Second), Valid: true}
	case platform.InvitationRead, platform.InvitationRevoke:
	default:
		return empty, platform.ErrDenied
	}
	var result platform.InvitationResult
	err = runTransaction(ctx, r.pool, func(ctx context.Context, q DBTX) error {
		row, err := dbgen.New(q).OwnerInvitation(ctx, args)
		if err != nil {
			return err
		}
		result = platform.InvitationResult{
			Invitation: platform.Invitation{TenantID: target.String(), ID: row.ID.String(), State: row.State,
				IssuedAt: row.IssuedAt.Time.UTC(), ExpiresAt: row.ExpiresAt.Time.UTC(), Usable: row.Usable},
			Changed: row.Changed, Recipient: row.Recipient,
		}
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, invitationError(err)
	}
	return result, nil
}

// Keep driver details private, including failed rows and parameter values.
// A lost commit reply is uncertain. Never replay the command here.
func invitationError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "AD501":
			return platform.ErrTenantNotFound
		case "AD502":
			return platform.ErrSuspended
		case "AD503":
			return platform.ErrOwnerExists
		case "AD504":
			return platform.ErrInvitationPending
		case "AD505":
			return platform.ErrInvitationMissing
		case "AD506":
			return platform.ErrInvitationStale
		}
	}
	return platform.ErrInvitation
}
