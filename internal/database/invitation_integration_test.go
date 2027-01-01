package database

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Chamith2003/authdock/internal/config"
	"github.com/Chamith2003/authdock/internal/platform"
	"github.com/jackc/pgx/v5/pgxpool"
)

const invitationActor = "53000000-0000-4000-8000-000000000001"
const syntheticMailbox = "First.Last+Tag@Example.TEST"

type invitationOperator struct{ actor, tenant string }

func (o invitationOperator) Authorize(_ context.Context, op platform.Operation, target string) (platform.Decision, error) {
	allowed := op == platform.InvitationRead || op == platform.InvitationIssue || op == platform.InvitationReissue || op == platform.InvitationRevoke
	return platform.Decision{OperatorID: o.actor, Audience: "authdock-platform", Operation: op, Allowed: allowed && o.tenant == target}, nil
}

func invitationPool(t *testing.T, ctx context.Context, db config.Database, max int32) *pgxpool.Pool {
	t.Helper()
	password := os.Getenv("AUTHDOCK_TEST_INVITER_PASSWORD")
	if password == "" || password == db.Password || password == os.Getenv("AUTHDOCK_TEST_LIFECYCLE_PASSWORD") || password == os.Getenv("AUTHDOCK_TEST_PROVISIONER_PASSWORD") {
		t.Fatal("use a distinct disposable inviter password")
	}
	cfg, err := pgxpool.ParseConfig("host=127.0.0.1 user=authdock_test_inviter sslmode=disable require_auth=scram-sha-256")
	if err != nil {
		t.Fatal("invalid invitation test settings")
	}
	cfg.ConnConfig.Database = db.Name
	cfg.ConnConfig.Port = uint16(db.Port)
	cfg.ConnConfig.Password = password
	cfg.ConnConfig.ConnectTimeout = db.ConnectTimeout
	cfg.MaxConns = max
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal("invitation pool failed")
	}
	t.Cleanup(pool.Close)
	return pool
}

func checkInvitationPrivileges(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	var safe bool
	err := pool.QueryRow(ctx, `SELECT current_user='authdock_test_inviter' AND session_user=current_user
		AND p.prosecdef AND p.proowner='authdock_invitation_owner'::regrole
		AND 'search_path=pg_catalog, pg_temp'=ANY(p.proconfig)
		AND EXISTS (SELECT FROM unnest(p.proconfig) c WHERE c='app.tenant_id=')
		AND NOT EXISTS (SELECT FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner))) a
			WHERE a.grantee=0 AND a.privilege_type='EXECUTE')
		AND has_function_privilege(p.oid,'EXECUTE')
		AND NOT has_function_privilege('authdock_runtime',p.oid,'EXECUTE')
		AND NOT has_function_privilege('authdock_test_provisioner',p.oid,'EXECUTE')
		AND NOT has_function_privilege('authdock_test_lifecycle',p.oid,'EXECUTE')
		AND NOT has_function_privilege('platform.create_tenant(uuid,text,text)','EXECUTE')
		AND NOT has_function_privilege('platform.change_tenant(uuid,uuid,text,text)','EXECUTE')
		AND NOT pg_has_role(p.proowner,'MEMBER')
		AND NOT has_schema_privilege(p.proowner,'platform','CREATE')
		AND NOT has_schema_privilege('platform','CREATE')
		AND NOT has_column_privilege(p.proowner,'public.action_tokens','secret_digest','SELECT')
		AND NOT has_any_column_privilege(p.proowner,'public.tenant_admins','UPDATE,INSERT')
		AND NOT has_any_column_privilege(p.proowner,'public.users','SELECT,UPDATE,INSERT')
		AND NOT EXISTS (SELECT FROM pg_roles WHERE rolname IN (current_user,'authdock_inviter','authdock_invitation_owner')
			AND (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication
				OR (rolname<>current_user AND rolcanlogin)))
		AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace IN ('public'::regnamespace,'platform'::regnamespace)
			AND relkind IN ('r','v') AND (has_any_column_privilege(oid,'SELECT,INSERT,UPDATE')
				OR has_table_privilege(oid,'DELETE,TRUNCATE')))
		AND (SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE oid='public.action_tokens'::regclass)
		FROM pg_proc p WHERE p.oid='platform.owner_invitation(uuid,uuid,text,uuid,text,bytea,integer)'::regprocedure`).Scan(&safe)
	if err != nil || !safe {
		t.Fatal("invitation privileges or function security check failed")
	}
}

func TestOwnerInvitations(t *testing.T) {
	if os.Getenv("AUTHDOCK_TEST_INVITATIONS") != "1" {
		t.Skip("requires registered invitation fixtures")
	}
	cfg, err := config.Load()
	run := os.Getenv("AUTHDOCK_TEST_RUN_ID")
	target, parseErr := ParseTenantID(run)
	if err != nil || cfg.DB.Name != "authdock_tx_test" || parseErr != nil || target.String() != run {
		t.Fatal("expected current disposable invitation run")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	single := invitationPool(t, ctx, cfg.DB, 1)
	multi := invitationPool(t, ctx, cfg.DB, 5)
	observer := invitationPool(t, ctx, cfg.DB, 1)
	lifecycle := lifecyclePool(t, ctx, cfg.DB, 1)
	for _, pool := range []*pgxpool.Pool{single, multi, observer} {
		checkTestDestination(t, ctx, "authdock_test_inviter", pool, cfg.DB.Port)
	}
	checkTestDestination(t, ctx, "authdock_test_lifecycle", lifecycle, cfg.DB.Port)
	checkInvitationPrivileges(t, ctx, single)
	caseID := func(t *testing.T, name string) string {
		t.Helper()
		var id string
		if single.QueryRow(ctx, "SELECT tenant_id::text FROM authdock_test.invitation_cases WHERE run_id=$1 AND scenario=$2", run, name).Scan(&id) != nil {
			t.Fatal("missing run-specific invitation case")
		}
		return id
	}

	// A separate connection must see the committed fingerprint during delivery.
	// No assertion prints token, email, digest, or driver errors.
	deliver := func(ctx context.Context, inv platform.Invitation, email string, token []byte) error {
		digest := sha256.Sum256(token)
		proof := sha256.Sum256(digest[:])
		var actual []byte
		err := observer.QueryRow(ctx, "SELECT proof FROM authdock_test.invitation_proofs WHERE run_id=$1 AND tenant_id=$2 AND id=$3", run, inv.TenantID, inv.ID).Scan(&actual)
		if err != nil || email != syntheticMailbox || !bytes.Equal(actual, proof[:]) {
			return errors.New("unconfirmed fingerprint")
		}
		return nil
	}
	service := func(t *testing.T, tenant, actor string, pool *pgxpool.Pool, send platform.DeliverInvitation) *platform.InvitationService {
		t.Helper()
		s, err := platform.NewInvitationService(invitationOperator{actor, tenant}, NewInvitationRepository(pool), send, cfg.OwnerInvitationTTL)
		if err != nil {
			t.Fatal("invitation service setup failed")
		}
		return s
	}
	issue := func(t *testing.T, s *platform.InvitationService, id string) platform.Invitation {
		t.Helper()
		got, err := s.Issue(ctx, id, syntheticMailbox)
		if err != nil || got.TenantID != id || !got.Usable || got.State != "pending" || got.ExpiresAt.Sub(got.IssuedAt) != cfg.OwnerInvitationTTL || got.IssuedAt.Location() != time.UTC {
			t.Fatalf("issue or committed delivery failed: %v", err)
		}
		return got
	}
	check := func(t *testing.T, s *platform.InvitationService, tenant, id, state string, usable bool) {
		t.Helper()
		got, err := s.Read(ctx, tenant, id)
		if err != nil || got.State != state || got.Usable != usable || got.ID != id || got.TenantID != tenant {
			t.Fatalf("expected %s state, error %v", state, err)
		}
	}
	t.Run("authority, isolation and audit rollback", func(t *testing.T) {
		id, other := caseID(t, "basic"), caseID(t, "other")
		s := service(t, id, invitationActor, single, deliver)
		failed := service(t, id, string(rejectedAudit), single, func(context.Context, platform.Invitation, string, []byte) error {
			t.Fatal("delivery after audit failure")
			return nil
		})
		pid := lifecyclePID(t, ctx, single)
		if _, err := NewInvitationRepository(single).ApplyInvitation(ctx, platform.InvitationRequest{}); err != platform.ErrDenied {
			t.Fatal("empty invitation request reached storage")
		}
		missing := "53000000-0000-4000-8000-000000000099"
		for _, tenant := range []string{missing, other} {
			if _, err := s.Issue(ctx, tenant, syntheticMailbox); err != platform.ErrDenied {
				t.Fatal("different target authorized")
			}
		}
		if _, err := service(t, missing, invitationActor, single, deliver).Issue(ctx, missing, syntheticMailbox); err != platform.ErrTenantNotFound {
			t.Fatal("missing tenant")
		}
		if _, err := failed.Issue(ctx, id, syntheticMailbox); err != platform.ErrInvitation {
			t.Fatal("failed issue committed")
		}
		if _, err := s.Issue(ctx, id, "bad..address@example.test"); err != platform.ErrEmail {
			t.Fatal("invalid recipient accepted")
		}
		first := issue(t, s, id)
		beforeCommit, stop := context.WithCancel(ctx)
		defer stop()
		err := runTransaction(beforeCommit, single, func(ctx context.Context, q DBTX) error {
			var changed bool
			if err := q.QueryRow(ctx, "SELECT changed FROM platform.owner_invitation($1,$2,'owner_invitation:revoke',$3,NULL,NULL,NULL)", invitationActor, id, first.ID).Scan(&changed); err != nil || !changed {
				return errors.New("revoke setup failed")
			}
			stop()
			return nil
		})
		if err != context.Canceled {
			t.Fatal("cancellation before commit")
		}
		check(t, s, id, first.ID, "pending", true)
		if _, err := s.Issue(ctx, id, "second@example.test"); err != platform.ErrInvitationPending {
			t.Fatal("duplicate issue")
		}
		if _, err := failed.Reissue(ctx, id, first.ID); err != platform.ErrInvitation {
			t.Fatal("failed replacement")
		}
		if _, err := failed.Revoke(ctx, id, first.ID); err != platform.ErrInvitation {
			t.Fatal("failed revoke")
		}
		check(t, s, id, first.ID, "pending", true)
		otherService := service(t, other, invitationActor, single, deliver)
		if _, err := otherService.Read(ctx, other, first.ID); err != platform.ErrInvitationMissing {
			t.Fatal("cross-tenant read")
		}
		if _, err := otherService.Revoke(ctx, other, first.ID); err != platform.ErrInvitationMissing {
			t.Fatal("cross-tenant revoke")
		}
		if _, err := otherService.Reissue(ctx, other, first.ID); err != platform.ErrInvitationMissing {
			t.Fatal("cross-tenant replacement")
		}
		lost, err := service(t, other, invitationActor, single, func(context.Context, platform.Invitation, string, []byte) error {
			return errors.New("delivery unavailable")
		}).Issue(ctx, other, syntheticMailbox)
		if err != platform.ErrDelivery || lost.ID == "" {
			t.Fatal("delivery failure semantics")
		}
		check(t, otherService, other, lost.ID, "pending", true)
		recovered, err := otherService.Reissue(ctx, other, lost.ID)
		if err != nil || recovered.ID == lost.ID {
			t.Fatal("explicit recovery")
		}
		next, err := s.Reissue(ctx, id, first.ID)
		if err != nil || next.ID == first.ID {
			t.Fatal("replacement failed")
		}
		check(t, s, id, first.ID, "replaced", false)
		for _, want := range []bool{true, false} {
			if changed, err := s.Revoke(ctx, id, next.ID); err != nil || changed != want {
				t.Fatal("revoke idempotency")
			}
		}
		check(t, s, id, next.ID, "revoked", false)
		check(t, otherService, other, recovered.ID, "pending", true)
		if lifecyclePID(t, ctx, single) != pid {
			t.Fatal("expected same clean connection")
		}
	})
	t.Run("owner and expiry", func(t *testing.T) {
		owned, id := caseID(t, "owned"), caseID(t, "expired")
		if _, err := service(t, owned, invitationActor, single, deliver).Issue(ctx, owned, syntheticMailbox); err != platform.ErrOwnerExists {
			t.Fatal("owner eligibility")
		}
		s := service(t, id, invitationActor, single, deliver)
		check(t, s, id, run, "expired", false)
		if _, err := s.Reissue(ctx, id, run); err != platform.ErrInvitationStale {
			t.Fatal("reissued expired invitation")
		}
		many := service(t, id, invitationActor, multi, deliver)
		winner := invitationRace(t, 8, platform.ErrInvitationPending, func(int) (platform.Invitation, error) {
			return many.Issue(ctx, id, syntheticMailbox)
		})
		check(t, s, id, winner.ID, "pending", true)
		check(t, s, id, run, "expired", false)
	})
	t.Run("expiry under lock", func(t *testing.T) {
		id := caseID(t, "wait")
		old := shortInvitation(t, ctx, single, id, deliver)
		s := service(t, id, invitationActor, single, deliver)
		pid := lifecyclePID(t, ctx, single)
		tx, err := lifecycle.Begin(ctx)
		if err != nil {
			t.Fatal("lock setup")
		}
		defer tx.Rollback(ctx)
		// Reactivate is a no-op for an active tenant but takes the same lock.
		var result string
		if err := tx.QueryRow(ctx, "SELECT platform.change_tenant($1,$2,'tenant:reactivate',NULL)", invitationActor, id).Scan(&result); err != nil || result != "unchanged" {
			t.Fatal("could not lock active tenant")
		}
		var next platform.Invitation
		releaseAfterWait(t, ctx, tx, pid, old.ExpiresAt, func(ctx context.Context) bool {
			var err error
			next, err = s.Issue(ctx, id, syntheticMailbox)
			return err == nil && !next.IssuedAt.Before(old.ExpiresAt)
		})
		check(t, s, id, old.ID, "expired", false)
		check(t, s, id, next.ID, "pending", true)
		if lifecyclePID(t, ctx, single) != pid {
			t.Fatal("waiting connection was not reused")
		}
	})
	t.Run("expiry during suspension", func(t *testing.T) {
		id := caseID(t, "timeout")
		op := lifecycleOperator{invitationActor, id}
		old := shortInvitation(t, ctx, single, id, deliver)
		s := service(t, id, invitationActor, single, deliver)
		pid := lifecyclePID(t, ctx, single)
		compete(t, ctx, lifecycle, pid, op, platform.TenantSuspend, "changed", func(ctx context.Context, id string) (bool, error) {
			_, err := s.Reissue(ctx, id, old.ID)
			return err == platform.ErrSuspended, nil
		})
		check(t, s, id, old.ID, "pending", false)
		deadline, stop := context.WithTimeout(ctx, 10*time.Second)
		defer stop()
		if _, err := single.Exec(deadline, "SELECT pg_sleep_until($1::timestamptz)", old.ExpiresAt); err != nil {
			t.Fatal("waiting for suspended invitation expiry")
		}
		check(t, s, id, old.ID, "expired", false)
		state := platform.NewLifecycleService(op, NewLifecycleRepository(lifecycle))
		if ok, err := state.ReactivateTenant(ctx, id); !ok || err != nil {
			t.Fatal("reactivation")
		}
		check(t, s, id, old.ID, "expired", false)
		if lifecyclePID(t, ctx, single) != pid {
			t.Fatal("expected clean connection after denied reissue")
		}
	})
	t.Run("ordered conflicts", func(t *testing.T) {
		id := caseID(t, "ordered")
		s := service(t, id, invitationActor, single, deliver)
		pid := lifecyclePID(t, ctx, single)
		for _, revokeFirst := range []bool{true, false} {
			old := issue(t, s, id)
			// Hold the winning SQL call open until the other service is blocked.
			tx, err := multi.Begin(ctx)
			if err != nil {
				t.Fatal("ordered conflict setup")
			}
			defer tx.Rollback(ctx)
			var winner string
			sql := "SELECT invitation_id::text FROM platform.owner_invitation($1,$2,'owner_invitation:reissue',$3,NULL,sha256(uuid_send(gen_random_uuid())),86400)"
			if revokeFirst {
				sql = "SELECT invitation_id::text FROM platform.owner_invitation($1,$2,'owner_invitation:revoke',$3,NULL,NULL,NULL)"
			}
			if err := tx.QueryRow(ctx, sql, invitationActor, id, old.ID).Scan(&winner); err != nil {
				t.Fatal("leading operation failed")
			}
			releaseAfterWait(t, ctx, tx, pid, time.Time{}, func(ctx context.Context) bool {
				if revokeFirst {
					_, err := s.Reissue(ctx, id, old.ID)
					return err == platform.ErrInvitationStale
				}
				changed, err := s.Revoke(ctx, id, old.ID)
				return !changed && err == platform.ErrInvitationStale
			})
			if revokeFirst {
				check(t, s, id, old.ID, "revoked", false)
			} else {
				check(t, s, id, old.ID, "replaced", false)
				check(t, s, id, winner, "pending", true)
			}
			if lifecyclePID(t, ctx, single) != pid {
				t.Fatal("expected clean connection after conflict")
			}
		}
	})
	t.Run("competing operations", func(t *testing.T) {
		id := caseID(t, "race")
		s := service(t, id, invitationActor, multi, deliver)
		issued := invitationRace(t, 8, platform.ErrInvitationPending, func(int) (platform.Invitation, error) { return s.Issue(ctx, id, syntheticMailbox) })
		next := invitationRace(t, 8, platform.ErrInvitationStale, func(int) (platform.Invitation, error) { return s.Reissue(ctx, id, issued.ID) })
		check(t, s, id, issued.ID, "replaced", false)
		raceLifecycle(t, 8, 1, func(int) (bool, error) { return s.Revoke(ctx, id, next.ID) })
		check(t, s, id, next.ID, "revoked", false)

		id = caseID(t, "mixed")
		s = service(t, id, invitationActor, multi, deliver)
		old := issue(t, s, id)
		winner := invitationRace(t, 2, platform.ErrInvitationStale, func(i int) (platform.Invitation, error) {
			if i == 0 {
				return s.Reissue(ctx, id, old.ID)
			}
			changed, err := s.Revoke(ctx, id, old.ID)
			if !changed && err == nil {
				err = errors.New("unexpected no-op")
			}
			return platform.Invitation{}, err
		})
		if winner.ID == "" {
			check(t, s, id, old.ID, "revoked", false)
		} else {
			check(t, s, id, old.ID, "replaced", false)
			check(t, s, id, winner.ID, "pending", true)
		}
	})
	t.Run("suspension and cleanup", func(t *testing.T) {
		id := caseID(t, "pause")
		op := lifecycleOperator{invitationActor, id}
		state := platform.NewLifecycleService(op, NewLifecycleRepository(lifecycle))
		s := service(t, id, invitationActor, single, deliver)
		stopped, stop := context.WithCancel(ctx)
		stop()
		if _, err := s.Issue(stopped, id, syntheticMailbox); err != context.Canceled {
			t.Fatal("cancellation ignored")
		}
		tx, err := lifecycle.Begin(ctx)
		if err != nil {
			t.Fatal("lock setup")
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "SELECT platform.change_tenant($1,$2,'tenant:suspend',NULL)", invitationActor, id); err != nil {
			t.Fatal("lock failed")
		}
		short, end := context.WithTimeout(ctx, 250*time.Millisecond)
		defer end()
		if _, err := s.Issue(short, id, syntheticMailbox); err != context.DeadlineExceeded {
			t.Fatal("expected lock deadline")
		}
		if tx.Rollback(ctx) != nil {
			t.Fatal("blocker cleanup")
		}
		pid := lifecyclePID(t, ctx, single)
		// Confirm the issuer actually waits on a concurrent suspension.
		compete(t, ctx, lifecycle, pid, op, platform.TenantSuspend, "changed", func(ctx context.Context, id string) (bool, error) {
			_, err := s.Issue(ctx, id, syntheticMailbox)
			return err == platform.ErrSuspended, nil
		})
		transition := func(call func(context.Context, string) (bool, error)) {
			t.Helper()
			if changed, err := call(ctx, id); err != nil || !changed {
				t.Fatal("unexpected suspension transition")
			}
		}
		transition(state.ReactivateTenant)
		got := issue(t, s, id)
		transition(state.SuspendTenant)
		check(t, s, id, got.ID, "pending", false)
		if _, err := s.Reissue(ctx, id, got.ID); err != platform.ErrSuspended {
			t.Fatal("reissued during suspension")
		}
		transition(state.ReactivateTenant)
		check(t, s, id, got.ID, "pending", true)
		transition(state.SuspendTenant)
		if changed, err := s.Revoke(ctx, id, got.ID); !changed || err != nil {
			t.Fatal("could not revoke while suspended")
		}
		check(t, s, id, got.ID, "revoked", false)
		lifecyclePID(t, ctx, single)
	})
}

func shortInvitation(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenant string, deliver platform.DeliverInvitation) platform.Invitation {
	t.Helper()
	s, err := platform.NewInvitationService(invitationOperator{invitationActor, tenant}, NewInvitationRepository(pool), deliver, 3*time.Second)
	if err != nil {
		t.Fatal("short-lived invitation setup")
	}
	old, err := s.Issue(ctx, tenant, syntheticMailbox)
	if err != nil || !old.Usable || old.ExpiresAt.Sub(old.IssuedAt) != 3*time.Second {
		t.Fatal("short-lived issuance")
	}
	return old
}

func invitationRace(t *testing.T, n int, conflict error, call func(int) (platform.Invitation, error)) platform.Invitation {
	t.Helper()
	type result struct {
		item platform.Invitation
		err  error
	}
	start := make(chan struct{})
	done := make(chan result, n)
	for i := range n {
		go func() {
			<-start
			item, err := call(i)
			done <- result{item, err}
		}()
	}
	close(start)
	var winner platform.Invitation
	success := 0
	for range n {
		r := <-done
		if r.err == nil {
			success++
			winner = r.item
		} else if r.err != conflict {
			t.Error("unexpected invitation race result")
		}
	}
	if success != 1 {
		t.Fatalf("expected one change, got %d", success)
	}
	return winner
}
