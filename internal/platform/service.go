// Package platform handles operator actions outside any existing tenant.
package platform

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrDenied        = errors.New("platform tenant creation denied")
	ErrAuthorization = errors.New("platform authorization unavailable")
	ErrInvalidSlug   = errors.New("tenant slug must match ^[a-z][a-z0-9-]{1,62}$")
	ErrInvalidName   = errors.New("tenant name must contain 1-100 characters without control characters")
	ErrSlugTaken     = errors.New("tenant slug already exists")
	ErrProvisioning  = errors.New("tenant creation could not be confirmed")
)

// Decision must come from a trusted platform identity and live permission
// check. An application grant or tenant administrator cannot supply it.
type Decision struct {
	OperatorID string
	Audience   string
	Allowed    bool
}

type Authorizer interface {
	AuthorizeTenantCreation(context.Context) (Decision, error)
}

type TenantInput struct {
	Slug string
	Name string
}

type Tenant struct {
	ID, Slug, Name, Status string
}

// Creation binds the approved actor to validated data. Only this package
// can construct a nonzero value. The actor is never part of TenantInput.
type Creation struct {
	operatorID string
	input      TenantInput
}

func (c Creation) OperatorID() string { return c.operatorID }
func (c Creation) Input() TenantInput { return c.input }

type TenantWriter interface {
	InsertTenant(context.Context, Creation) (string, error)
}

type Service struct {
	auth   Authorizer
	writer TenantWriter
}

func NewService(auth Authorizer, writer TenantWriter) *Service {
	return &Service{auth: auth, writer: writer}
}

var (
	operatorID = regexp.MustCompile("^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$")
	slug       = regexp.MustCompile("^[a-z][a-z0-9-]{1,62}$")
)

// CreateTenant requires a fresh platform decision on each call. Supply a
// deadline on ctx and never derive authorization from the creation payload.
func (s *Service) CreateTenant(ctx context.Context, in TenantInput) (Tenant, error) {
	if err := ctx.Err(); err != nil {
		return Tenant{}, err
	}
	if s.auth == nil {
		return Tenant{}, ErrDenied
	}
	d, err := s.auth.AuthorizeTenantCreation(ctx)
	if ctx.Err() != nil {
		return Tenant{}, ctx.Err()
	}
	if err != nil {
		return Tenant{}, ErrAuthorization
	}
	if !d.Allowed || d.Audience != "authdock-platform" || !operatorID.MatchString(d.OperatorID) ||
		d.OperatorID == "00000000-0000-0000-0000-000000000000" {
		return Tenant{}, ErrDenied
	}
	if !slug.MatchString(in.Slug) {
		return Tenant{}, ErrInvalidSlug
	}
	if !utf8.ValidString(in.Name) || utf8.RuneCountInString(in.Name) > 100 ||
		strings.IndexFunc(in.Name, unicode.IsControl) >= 0 {
		return Tenant{}, ErrInvalidName
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return Tenant{}, ErrInvalidName
	}
	if s.writer == nil {
		return Tenant{}, ErrProvisioning
	}
	id, err := s.writer.InsertTenant(ctx, Creation{operatorID: d.OperatorID, input: in})
	if err != nil {
		return Tenant{}, err
	}
	return Tenant{ID: id, Slug: in.Slug, Name: in.Name, Status: "active"}, nil
}
