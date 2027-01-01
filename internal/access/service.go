package access

import (
	"context"
	"errors"
	"slices"
)

// VerifiedIdentity must come from trusted authentication code. Constructing
// this value does not authenticate a request or validate a session.
type VerifiedIdentity struct {
	Tenant  string
	Subject string
}

// GrantState describes a single tenant, account and application membership.
// Its zero value represents a missing or inaccessible record.
type GrantState struct {
	TenantStatus       string
	AccountStatus      string
	ApplicationEnabled bool
	MembershipEnabled  bool
	Permissions        []string
}

type GrantReader interface {
	ReadGrants(context.Context, VerifiedIdentity, string) (GrantState, error)
}

type Service struct {
	reader GrantReader
}

func NewService(reader GrantReader) *Service {
	return &Service{reader: reader}
}

var ErrDenied = errors.New("access denied")

// Resolve returns a fresh principal for one application. An eligible member
// with no permissions gets an empty principal permission set, as in the demo.
func (s *Service) Resolve(ctx context.Context, who VerifiedIdentity, audience string) (Principal, error) {
	if err := ctx.Err(); err != nil {
		return Principal{}, err
	}
	if who.Tenant == "" || who.Subject == "" || audience == "" {
		return Principal{}, ErrDenied
	}
	state, err := s.reader.ReadGrants(ctx, who, audience)
	if err != nil {
		return Principal{}, err
	}
	if err := ctx.Err(); err != nil {
		return Principal{}, err
	}
	if state.TenantStatus != "active" || state.AccountStatus != "active" ||
		!state.ApplicationEnabled || !state.MembershipEnabled {
		return Principal{}, ErrDenied
	}

	perms := slices.Clone(state.Permissions)
	slices.Sort(perms)
	if len(perms) > 0 && perms[0] == "" {
		return Principal{}, ErrDenied
	}
	return Principal{
		Tenant: who.Tenant, Subject: who.Subject, Audience: audience,
		Permissions: slices.Compact(perms),
	}, nil
}

// Authorize returns false, nil for policy denials and false, err for operational
// failures. targetTenant and audience must identify the trusted resource.
func (s *Service) Authorize(ctx context.Context, who VerifiedIdentity, targetTenant, audience, permission string) (bool, error) {
	if targetTenant == "" || targetTenant != who.Tenant || permission == "" {
		return false, nil
	}
	p, err := s.Resolve(ctx, who, audience)
	if errors.Is(err, ErrDenied) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return Allows(p, targetTenant, audience, permission), nil
}
