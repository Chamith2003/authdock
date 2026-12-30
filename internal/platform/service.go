// Package platform handles operator actions independently of tenant membership.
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
	ErrDenied        = errors.New("platform operation denied")
	ErrAuthorization = errors.New("platform authorization unavailable")
	ErrInvalidSlug   = errors.New("tenant slug must match ^[a-z][a-z0-9-]{1,62}$")
	ErrInvalidName   = errors.New("tenant name must contain 1-100 characters without control characters")
	ErrSlugTaken     = errors.New("tenant slug already exists")
	ErrProvisioning  = errors.New("tenant creation could not be confirmed")
)

type Operation string

const (
	TenantCreate     Operation = "tenant:create"
	TenantRead       Operation = "tenant:read"
	TenantUpdate     Operation = "tenant:update"
	TenantSuspend    Operation = "tenant:suspend"
	TenantReactivate Operation = "tenant:reactivate"
)

// Decision must come from a trusted platform identity and live permission
// check. An application grant or tenant administrator cannot supply it.
type Decision struct {
	OperatorID string
	Audience   string
	Allowed    bool
	Operation  Operation
}

type Authorizer interface {
	// The target is a resource selector, never proof of authority. Only
	// creation has no target. Check the requested operation every time.
	Authorize(ctx context.Context, operation Operation, targetID string) (Decision, error)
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
	uuid = regexp.MustCompile("^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$")
	slug = regexp.MustCompile("^[a-z][a-z0-9-]{1,62}$")
)

func validUUID(id string) bool {
	return uuid.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

func authorize(ctx context.Context, auth Authorizer, op Operation, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if auth == nil {
		return "", ErrDenied
	}
	d, err := auth.Authorize(ctx, op, target)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", ErrAuthorization
	}
	if !d.Allowed || d.Operation != op || d.Audience != "authdock-platform" || !validUUID(d.OperatorID) {
		return "", ErrDenied
	}
	return d.OperatorID, nil
}

func normalizeName(name string) (string, error) {
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > 100 ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", ErrInvalidName
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrInvalidName
	}
	return name, nil
}

// CreateTenant requires a fresh platform decision on each call. Supply a
// deadline on ctx and never derive authorization from the creation payload.
func (s *Service) CreateTenant(ctx context.Context, in TenantInput) (Tenant, error) {
	actor, err := authorize(ctx, s.auth, TenantCreate, "")
	if err != nil {
		return Tenant{}, err
	}
	if !slug.MatchString(in.Slug) {
		return Tenant{}, ErrInvalidSlug
	}
	in.Name, err = normalizeName(in.Name)
	if err != nil {
		return Tenant{}, err
	}
	if s.writer == nil {
		return Tenant{}, ErrProvisioning
	}
	id, err := s.writer.InsertTenant(ctx, Creation{operatorID: actor, input: in})
	if err != nil {
		return Tenant{}, err
	}
	return Tenant{ID: id, Slug: in.Slug, Name: in.Name, Status: "active"}, nil
}
