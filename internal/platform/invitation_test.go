package platform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

type invitationSpy struct {
	calls      int
	last       InvitationRequest
	err        error
	recipient  string
	afterStore func()
}

func (s *invitationSpy) ApplyInvitation(_ context.Context, r InvitationRequest) (InvitationResult, error) {
	s.calls++
	s.last = r
	if s.afterStore != nil {
		s.afterStore()
	}
	if r.email != "" {
		s.recipient = r.email
	}
	return InvitationResult{Invitation: Invitation{TenantID: r.tenant, ID: testActor}, Changed: true, Recipient: s.recipient}, s.err
}

func TestInvitationStoreOutcomes(t *testing.T) {
	ctx := t.Context()
	policy := &lifecyclePolicy{decision: Decision{testActor, "authdock-platform", true, InvitationIssue}}
	store := &invitationSpy{}
	calls := 0
	s, err := NewInvitationService(policy, store, func(_ context.Context, _ Invitation, email string, _ []byte) error {
		if email != "member@example.test" {
			t.Fatal("recipient changed")
		}
		calls++
		return nil
	}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.Issue(ctx, testTenant, "member@example.test")
	if err != nil || calls != 1 {
		t.Fatal("issue")
	}
	policy.decision.Operation = InvitationReissue
	if _, err = s.Reissue(ctx, testTenant, got.ID); err != nil || calls != 2 || store.last.InvitationID() != got.ID || store.last.Email() != "" {
		t.Fatal("reissue")
	}
	store.recipient = ""
	if _, err = s.Reissue(ctx, testTenant, got.ID); err != ErrInvitation || calls != 2 {
		t.Fatal("missing recipient")
	}
	policy.decision.Operation = InvitationRevoke
	if ok, err := s.Revoke(ctx, testTenant, got.ID); err != nil || !ok {
		t.Fatal("revoke")
	}
	policy.decision.Operation = InvitationRead
	store.err = ErrInvitationMissing
	if meta, err := s.Read(ctx, testTenant, got.ID); err != ErrInvitationMissing || meta != (Invitation{}) {
		t.Fatal("partial read on error")
	}
	s.store = nil
	if _, err := s.Read(ctx, testTenant, got.ID); err != ErrInvitation {
		t.Fatal("missing store")
	}
}

func TestInvitationAuthority(t *testing.T) {
	ctx := t.Context()
	store := &invitationSpy{}
	policy := &lifecyclePolicy{}
	s, err := NewInvitationService(policy, store, func(context.Context, Invitation, string, []byte) error {
		t.Fatal("denied call reached delivery")
		return nil
	}, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() error { _, err := s.Issue(ctx, testTenant, "bad"); return err }
	read := func() error { _, err := s.Read(ctx, testTenant, testActor); return err }
	revoke := func() error { _, err := s.Revoke(ctx, testTenant, testActor); return err }
	reissue := func() error { _, err := s.Reissue(ctx, testTenant, testActor); return err }
	for op, call := range map[Operation]func() error{InvitationIssue: issue, InvitationRead: read, InvitationRevoke: revoke, InvitationReissue: reissue} {
		for _, d := range []Decision{{}, {testActor, "authdock-platform", false, op}, {testActor, "tenant-admin", true, op},
			{testActor, "authdock-platform", true, TenantCreate}, {"", "authdock-platform", true, op}} {
			policy.decision = d
			if call() != ErrDenied || policy.requested != op || policy.target != testTenant {
				t.Fatal("incorrect operator boundary")
			}
		}
	}
	policy.decision = Decision{testActor, "authdock-platform", true, InvitationRead}
	for _, call := range []func() error{issue, revoke, reissue} {
		if call() != ErrDenied {
			t.Fatal("read-only mutation")
		}
	}
	if store.calls != 0 || read() != nil || store.calls != 1 || store.last.tenant != testTenant {
		t.Fatal("unexpected read-only storage access")
	}
	if _, err := s.Read(ctx, testTenant, ""); err != ErrInvitationID {
		t.Fatal("missing invitation ID")
	}
	policy.decision.Operation = InvitationIssue
	if _, err := s.Issue(ctx, "bad", ""); err != ErrInvalidTenantID {
		t.Fatal("invalid tenant")
	}
	policy.err = errors.New("private")
	if issue() != ErrAuthorization || store.calls != 1 {
		t.Fatal("authorizer failed open")
	}
}

func TestOwnerEmail(t *testing.T) {
	for _, original := range []string{"First.Last+Tag@Example.TEST", "first.last+tag@example.test", "FIRST.LAST+TAG@EXAMPLE.TEST"} {
		got, err := deliveryEmail(original)
		if err != nil || got != original || strings.ToLower(got) != "first.last+tag@example.test" {
			t.Fatal("delivery identity or comparison changed")
		}
	}
	for _, v := range []string{"", "a", "x@", " a@example.test", "a@localhost", "a@b.c ", "a@-b.c", "a@b-.c",
		"a@example..test", "user@@test.test", "<a@example.test>", "a\n@example.test", "a@example.test\r\n",
		"a..b@example.test", ".x@example.test", "x.@example.test", "é@example.test", "user@example.test\x00",
		strings.Repeat("x", 65) + "@example.test", "a@" + strings.Repeat("a", 64) + ".test", strings.Repeat("x", 255)} {
		if _, err := deliveryEmail(v); err != ErrEmail {
			t.Fatal("invalid mailbox accepted")
		}
	}
}

func TestInvitationCancellation(t *testing.T) {
	for _, phase := range []string{"before persistence", "before commit", "after commit", "during delivery", "callback error", "success"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			policy := &lifecyclePolicy{decision: Decision{testActor, "authdock-platform", true, InvitationIssue}}
			store := &invitationSpy{}
			var want error
			stores, sends := 1, 1
			switch phase {
			case "before persistence":
				cancel()
				want, stores, sends = context.Canceled, 0, 0
			case "before commit":
				store.afterStore, store.err = cancel, context.Canceled
				want, sends = context.Canceled, 0
			case "after commit":
				store.afterStore = cancel
				want, sends = ErrDelivery, 0
			case "during delivery", "callback error":
				want = ErrDelivery
			}
			var borrowed []byte
			calls := 0
			s, err := NewInvitationService(policy, store, func(ctx context.Context, _ Invitation, recipient string, token []byte) error {
				calls++
				borrowed = token
				if recipient != "A.B+Tag@Example.TEST" {
					t.Fatal("recipient changed")
				}
				switch phase {
				case "during delivery":
					cancel()
					return ctx.Err()
				case "callback error":
					return errors.New("synthetic confidential delivery details")
				}
				return nil
			}, time.Hour)
			if err != nil {
				t.Fatal("setup")
			}
			got, err := s.Issue(ctx, testTenant, "A.B+Tag@Example.TEST")
			if err != want || store.calls != stores || calls != sends {
				t.Fatal("incorrect cancellation, sanitization or retry behaviour")
			}
			if want == context.Canceled {
				if got != (Invitation{}) {
					t.Fatal("uncommitted result")
				}
			} else if got.ID != testActor || got.TenantID != testTenant {
				t.Fatal("missing committed metadata")
			}
			if calls > 0 && (len(borrowed) != 43 || !bytes.Equal(borrowed, make([]byte, 43))) {
				t.Fatal("borrowed buffer was not cleared")
			}
		})
	}
}

func TestInvitationToken(t *testing.T) {
	for _, ttl := range []time.Duration{0, -time.Second, 1500 * time.Millisecond, 169 * time.Hour} {
		if _, err := NewInvitationService(nil, nil, nil, ttl); err == nil {
			t.Fatal("unsafe duration")
		}
	}
	expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	inv := Invitation{ExpiresAt: expires}
	if inv.ExpiredAt(expires.Add(-time.Nanosecond)) || !inv.ExpiredAt(expires) || !inv.ExpiredAt(expires.Add(time.Nanosecond)) {
		t.Fatal("expiration boundary")
	}
	store := &invitationSpy{}
	policy := &lifecyclePolicy{decision: Decision{testActor, "authdock-platform", true, InvitationIssue}}
	var previous [32]byte
	var borrowed []byte
	deliveries := 0
	send := func(_ context.Context, meta Invitation, email string, token []byte) error {
		deliveries++
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(string(token))
		digest := sha256.Sum256(token)
		if err != nil || len(decoded) != 32 || len(token) != 43 || digest != store.last.Digest() || digest == previous ||
			meta.TenantID != testTenant || email != "Owner+Test@Example.test" || store.calls != deliveries {
			t.Fatal("invalid secret handoff")
		}
		previous = digest
		borrowed = token
		return errors.New("private delivery failure")
	}
	s, err := NewInvitationService(policy, store, send, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	issue := func() (Invitation, error) {
		return s.Issue(t.Context(), strings.ToUpper(testTenant), "Owner+Test@Example.test")
	}
	for range 2 {
		meta, err := issue()
		if err != ErrDelivery || meta.ID == "" || !bytes.Equal(borrowed, make([]byte, 43)) || store.last.TTL() != time.Hour ||
			policy.target != testTenant || store.last.TenantID() != policy.target ||
			store.last.Operation() != InvitationIssue || store.last.OperatorID() != testActor {
			t.Fatal("delivery outcome or cleanup")
		}
	}
	store.err = ErrInvitation
	if meta, err := issue(); err != ErrInvitation || meta != (Invitation{}) || deliveries != 2 {
		t.Fatal("delivery before confirmed commit")
	}
	for _, n := range []int{0, 31} {
		s.random = bytes.NewReader(make([]byte, n))
		if _, err := issue(); err != ErrTokenGeneration || store.calls != 3 || deliveries != 2 {
			t.Fatal("entropy failure reached storage or delivery")
		}
	}
	if _, err := s.Issue(t.Context(), testTenant, "bad"); err != ErrEmail || store.calls != 3 {
		t.Fatal("bad address reached storage")
	}
	s.deliver = nil
	if _, err := issue(); err != ErrInvitation || store.calls != 3 {
		t.Fatal("missing delivery accepted")
	}
}
