package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

const (
	InvitationIssue   Operation = "owner_invitation:issue"
	InvitationRead    Operation = "owner_invitation:read"
	InvitationRevoke  Operation = "owner_invitation:revoke"
	InvitationReissue Operation = "owner_invitation:reissue"
)

var (
	ErrInvitation        = errors.New("invitation operation could not be confirmed")
	ErrInvitationID      = errors.New("invalid invitation ID")
	ErrInvitationMissing = errors.New("invitation not found")
	ErrInvitationPending = errors.New("initial owner invitation already pending")
	ErrInvitationStale   = errors.New("invitation no longer pending")
	ErrOwnerExists       = errors.New("tenant administration already established")
	ErrSuspended         = errors.New("tenant suspended")
	ErrEmail             = errors.New("invalid owner email address")
	ErrDelivery          = errors.New("invitation committed but delivery could not be confirmed")
	ErrTokenGeneration   = errors.New("invitation token generation failed")
)

// Invitation is a point-in-time projection, never proof of authority.
type Invitation struct {
	TenantID, ID, State string
	IssuedAt, ExpiresAt time.Time
	Usable              bool
}

func (i Invitation) ExpiredAt(at time.Time) bool { return !at.Before(i.ExpiresAt) }

// Only the platform service builds an approved command. Storage never receives
// the bearer token. Only issue has a caller-supplied recipient.
type InvitationRequest struct {
	operator, tenant, id, email string
	operation                   Operation
	digest                      [sha256.Size]byte
	ttl                         time.Duration
}

func (r InvitationRequest) OperatorID() string        { return r.operator }
func (r InvitationRequest) TenantID() string          { return r.tenant }
func (r InvitationRequest) InvitationID() string      { return r.id }
func (r InvitationRequest) Operation() Operation      { return r.operation }
func (r InvitationRequest) Email() string             { return r.email }
func (r InvitationRequest) Digest() [sha256.Size]byte { return r.digest }
func (r InvitationRequest) TTL() time.Duration        { return r.ttl }

// InvitationResult is internal to the store/service boundary. Recipient is
// populated only on committed issue/reissue, never on metadata reads.
type InvitationResult struct {
	Invitation Invitation
	Changed    bool
	Recipient  string
}

type InvitationStore interface {
	ApplyInvitation(context.Context, InvitationRequest) (InvitationResult, error)
}

// DeliverInvitation must use the temporary buffer synchronously and must not
// log or retain it. A failure requires operator reconciliation and replacement.
type DeliverInvitation func(ctx context.Context, invitation Invitation, email string, token []byte) error

type InvitationService struct {
	auth    Authorizer
	store   InvitationStore
	deliver DeliverInvitation
	ttl     time.Duration
	random  io.Reader
}

func NewInvitationService(auth Authorizer, store InvitationStore, deliver DeliverInvitation, ttl time.Duration) (*InvitationService, error) {
	if ttl < time.Second || ttl > 7*24*time.Hour || ttl%time.Second != 0 {
		return nil, errors.New("invitation lifetime must be whole seconds from 1s through 168h")
	}
	return &InvitationService{auth: auth, store: store, deliver: deliver, ttl: ttl, random: rand.Reader}, nil
}

var (
	localPart   = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+/=?^_{|}~.-]+$")
	domainLabel = regexp.MustCompile("^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$")
)

// Keep the exact validated ASCII address for delivery. Directory comparisons
// use lower(email) within the tenant and must never rewrite the recipient.
func deliveryEmail(value string) (string, error) {
	local, domain, ok := strings.Cut(value, "@")
	if !ok || len(value) > 254 || len(local) > 64 || !localPart.MatchString(local) ||
		strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") ||
		!strings.Contains(domain, ".") {
		return "", ErrEmail
	}
	for _, label := range strings.Split(domain, ".") {
		if !domainLabel.MatchString(label) {
			return "", ErrEmail
		}
	}
	return value, nil
}

func (s *InvitationService) request(ctx context.Context, op Operation, tenant, id string) (InvitationRequest, error) {
	tenant = strings.ToLower(tenant)
	actor, err := authorize(ctx, s.auth, op, tenant)
	if err != nil {
		return InvitationRequest{}, err
	}
	if !validUUID(tenant) {
		return InvitationRequest{}, ErrInvalidTenantID
	}
	if op != InvitationIssue && !validUUID(id) {
		return InvitationRequest{}, ErrInvitationID
	}
	if s.store == nil {
		return InvitationRequest{}, ErrInvitation
	}
	return InvitationRequest{operator: actor, tenant: tenant, id: strings.ToLower(id), operation: op}, nil
}

func (s *InvitationService) Issue(ctx context.Context, tenant, email string) (Invitation, error) {
	req, err := s.request(ctx, InvitationIssue, tenant, "")
	if err != nil {
		return Invitation{}, err
	}
	req.email, err = deliveryEmail(email)
	if err != nil {
		return Invitation{}, err
	}
	return s.send(ctx, req)
}

func (s *InvitationService) Reissue(ctx context.Context, tenant, id string) (Invitation, error) {
	req, err := s.request(ctx, InvitationReissue, tenant, id)
	if err != nil {
		return Invitation{}, err
	}
	return s.send(ctx, req)
}

func (s *InvitationService) send(ctx context.Context, req InvitationRequest) (Invitation, error) {
	if s.deliver == nil {
		return Invitation{}, ErrInvitation
	}
	var entropy [32]byte
	defer clear(entropy[:])
	if _, err := io.ReadFull(s.random, entropy[:]); err != nil {
		return Invitation{}, ErrTokenGeneration
	}
	token := make([]byte, base64.RawURLEncoding.EncodedLen(len(entropy)))
	defer clear(token)
	base64.RawURLEncoding.Encode(token, entropy[:])
	req.digest = sha256.Sum256(token)
	req.ttl = s.ttl
	result, err := s.store.ApplyInvitation(ctx, req)
	if err != nil {
		return Invitation{}, err
	}
	if !result.Changed || result.Invitation.TenantID != req.tenant || result.Recipient == "" ||
		(req.operation == InvitationIssue && result.Recipient != req.email) {
		return Invitation{}, ErrInvitation
	}
	if ctx.Err() != nil || s.deliver(ctx, result.Invitation, result.Recipient, token) != nil {
		return result.Invitation, ErrDelivery
	}
	return result.Invitation, nil
}

func (s *InvitationService) Read(ctx context.Context, tenant, id string) (Invitation, error) {
	req, err := s.request(ctx, InvitationRead, tenant, id)
	if err != nil {
		return Invitation{}, err
	}
	result, err := s.store.ApplyInvitation(ctx, req)
	if err != nil {
		return Invitation{}, err
	}
	return result.Invitation, nil
}

func (s *InvitationService) Revoke(ctx context.Context, tenant, id string) (bool, error) {
	req, err := s.request(ctx, InvitationRevoke, tenant, id)
	if err != nil {
		return false, err
	}
	result, err := s.store.ApplyInvitation(ctx, req)
	return err == nil && result.Changed, err
}
