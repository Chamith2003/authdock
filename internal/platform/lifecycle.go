package platform

import (
	"context"
	"errors"
	"strings"
)

var (
	ErrInvalidTenantID = errors.New("tenant ID must be a nonzero hyphenated UUID")
	ErrTenantNotFound  = errors.New("tenant not found")
	ErrLifecycle       = errors.New("tenant operation could not be confirmed")
)

// LifecycleRequest binds the authorization decision to one operation and tenant.
// Only the update operation can carry a replacement display name.
type LifecycleRequest struct {
	operator, tenant, name string
	operation              Operation
}

func (r LifecycleRequest) OperatorID() string   { return r.operator }
func (r LifecycleRequest) TenantID() string     { return r.tenant }
func (r LifecycleRequest) Name() string         { return r.name }
func (r LifecycleRequest) Operation() Operation { return r.operation }

type LifecycleStore interface {
	LookupTenant(context.Context, LifecycleRequest) (Tenant, error)
	ChangeTenant(context.Context, LifecycleRequest) (bool, error)
}

// LifecycleService uses a different database capability from tenant creation.
type LifecycleService struct {
	auth  Authorizer
	store LifecycleStore
}

func NewLifecycleService(auth Authorizer, store LifecycleStore) *LifecycleService {
	return &LifecycleService{auth: auth, store: store}
}

func (s *LifecycleService) request(ctx context.Context, op Operation, id string) (LifecycleRequest, error) {
	id = strings.ToLower(id)
	actor, err := authorize(ctx, s.auth, op, id)
	if err != nil {
		return LifecycleRequest{}, err
	}
	if !validUUID(id) {
		return LifecycleRequest{}, ErrInvalidTenantID
	}
	if s.store == nil {
		return LifecycleRequest{}, ErrLifecycle
	}
	return LifecycleRequest{operator: actor, tenant: id, operation: op}, nil
}

func (s *LifecycleService) GetTenant(ctx context.Context, id string) (Tenant, error) {
	req, err := s.request(ctx, TenantRead, id)
	if err != nil {
		return Tenant{}, err
	}
	return s.store.LookupTenant(ctx, req)
}

// Mutations return true only for a committed change. Equal values and
// repeated transitions return false, nil and produce no audit event.
func (s *LifecycleService) UpdateTenantName(ctx context.Context, id, name string) (bool, error) {
	req, err := s.request(ctx, TenantUpdate, id)
	if err != nil {
		return false, err
	}
	req.name, err = normalizeName(name)
	if err != nil {
		return false, err
	}
	return s.store.ChangeTenant(ctx, req)
}

func (s *LifecycleService) SuspendTenant(ctx context.Context, id string) (bool, error) {
	req, err := s.request(ctx, TenantSuspend, id)
	if err != nil {
		return false, err
	}
	return s.store.ChangeTenant(ctx, req)
}

func (s *LifecycleService) ReactivateTenant(ctx context.Context, id string) (bool, error) {
	req, err := s.request(ctx, TenantReactivate, id)
	if err != nil {
		return false, err
	}
	return s.store.ChangeTenant(ctx, req)
}
