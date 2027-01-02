// Package routing discovers a directory from a public client identifier.
// A route is a snapshot. It grants no identity, membership or permissions.
package routing

import (
	"context"
	"errors"
	"reflect"
	"regexp"
	"time"
)

var (
	ErrInvalidClient      = errors.New("invalid client identifier")
	ErrUnroutable         = errors.New("client unavailable for routing")
	ErrRoutingIntegrity   = errors.New("invalid routing result")
	ErrRoutingUnavailable = errors.New("routing storage unavailable")
	canonical             = regexp.MustCompile("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$")
)

func validID(raw string) bool {
	return len(raw) == 36 && raw != "00000000-0000-0000-0000-000000000000" && canonical.MatchString(raw)
}

type ClientID struct{ value string }

// Keep default string formatting safe. Only the adapter needs the raw value.
func (ClientID) String() string   { return "[client]" }
func (id ClientID) Value() string { return id.value }

type Candidate struct{ TenantID, ApplicationID string }

// Lookup returns ErrUnroutable only for a successful lookup with no match.
type Lookup interface {
	LookupClient(context.Context, ClientID) (Candidate, error)
}

type Route struct {
	client              ClientID
	tenant, application string
}

func (Route) String() string { return "[route]" }
func (r Route) Valid() bool {
	return validID(r.client.value) && validID(r.tenant) && validID(r.application)
}
func (r Route) ClientID() string      { return r.client.value }
func (r Route) TenantID() string      { return r.tenant }
func (r Route) ApplicationID() string { return r.application }

type Service struct {
	lookup  Lookup
	timeout time.Duration
}

// Interfaces holding a typed nil pointer (or another nil-capable type)
// still compare unequal to nil. Check once at the injection boundary.
func missingLookup(lookup Lookup) bool {
	v := reflect.ValueOf(lookup)
	switch v.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Map, reflect.Func, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

func NewService(lookup Lookup, timeout time.Duration) (*Service, error) {
	if missingLookup(lookup) || timeout <= 0 || timeout > 20*time.Second {
		return nil, errors.New("invalid routing dependency or timeout")
	}
	return &Service{lookup: lookup, timeout: timeout}, nil
}

func (s *Service) Resolve(ctx context.Context, raw string) (Route, error) {
	if err := ctx.Err(); err != nil {
		return Route{}, err
	}
	if !validID(raw) {
		return Route{}, ErrInvalidClient
	}
	if s == nil || s.lookup == nil {
		return Route{}, ErrRoutingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	id := ClientID{raw}
	row, err := s.lookup.LookupClient(ctx, id)
	if ctx.Err() != nil {
		return Route{}, ctx.Err()
	}
	if err != nil {
		// Return only known categories. Even a wrapped cancellation can contain driver details.
		for _, safe := range []error{context.Canceled, context.DeadlineExceeded, ErrRoutingIntegrity, ErrRoutingUnavailable, ErrUnroutable} {
			if errors.Is(err, safe) {
				return Route{}, safe
			}
		}
		return Route{}, ErrRoutingUnavailable
	}
	result := Route{id, row.TenantID, row.ApplicationID}
	if !result.Valid() {
		return Route{}, ErrRoutingIntegrity
	}
	return result, nil
}
func (v ClientID) GoString() string             { return v.String() }
func (v ClientID) MarshalText() ([]byte, error) { return []byte(v.String()), nil }
func (v Route) GoString() string                { return v.String() }
func (v Route) MarshalText() ([]byte, error)    { return []byte(v.String()), nil }

func (Candidate) String() string                 { return "[candidate]" }
func (v Candidate) GoString() string             { return v.String() }
func (v Candidate) MarshalText() ([]byte, error) { return []byte(v.String()), nil }
