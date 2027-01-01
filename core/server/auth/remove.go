package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/tenant"
)

// Removing a person (R143-02, S-029). The route is DELETE /v1/auth/users/{id}: a signed-in administrator session, the administrator's own
// password again (step-up), the same hold rule as every other change to a person, the last administrator guard, and an audit row written
// before anything is erased. The erasure hooks of the other modules (OnUserRemoved) get the successor of the person's shared content through
// the context (tenant.SuccessorFrom): everything the person owned that other people use is handed to that administrator, everything personal is erased.

// ConfirmPassword is the step-up of removing a person: it checks the signed-in administrator's own current password, with its own failure counter
// and lock (stepup_failures), apart from the sign-in's. An external (identity provider) administrator has no local password and cannot step up here (fail closed).
func (s *Service) ConfirmPassword(ctx context.Context, p tenant.Principal, password string) error {
	u, err := s.userByID(ctx, p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	if u == nil || u.External || u.pwHash == "" {
		return apierr.Forbidden("step_up_unavailable", "this account has no local password to confirm with", "Ask an administrator with a local password to remove the person.")
	}
	// Its own counter and lock (p22-1): five wrong confirmation passwords lock the confirmation, for a shorter time, and nothing else. They never
	// touch the sign-in counter, so someone who holds only a stolen session cannot lock the administrator out of signing in.
	left, err := s.stepUpReserve(ctx, p.TenantID, p.UserID) // the try is taken before the hash is checked (R157-01)
	if err != nil {
		var le lockedError
		if errors.As(err, &le) { // 429 `locked` with the wait; nothing that helps guessing (R152-01)
			e := apierr.New(http.StatusTooManyRequests, "locked", "too many wrong passwords for this confirmation; try again later", "Wait, or sign in again later. Signing in is not affected.")
			e.RetryAfter = le.until.Sub(s.now()) + time.Second
			return e
		}
		return err
	}
	if !s.verify(password, u.pwHash) || u.Disabled {
		e := apierr.Forbidden("step_up_required", "confirm your identity again with your own current password", "Enter your password and try again.")
		e.TriesLeft = &left
		return e
	}
	s.stepUpCleared(ctx, p.TenantID, p.UserID)
	return nil
}

// RemovalCounts are the names under which the dry run of a removal reports what the real call would do. Numbers only, never a name. The modules
// fill in their own (OnUserCount); a name that no module reports is simply absent.
var RemovalCounts = []string{"sessions", "tokens", "agentConversations", "feedbackItems", "personalStorage", "privateDashboards", "privateObjects", "sharedDashboardsHandedOver", "otherObjectsHandedOver", "serviceIdentitiesRevoked", "channelRecipientEntries"}

// CountRemoval is what removing the person would erase or hand over, per RemovalCounts name. It changes nothing.
func (s *Service) countRemoval(ctx context.Context, tenantID, id string) (map[string]int, error) {
	out := map[string]int{}
	for _, c := range []struct{ name, q string }{
		{"sessions", `SELECT COUNT(*) FROM sessions WHERE tenant_id=? AND user_id=?`},
		{"tokens", `SELECT COUNT(*) FROM tokens WHERE tenant_id=? AND owner_id=?`},
	} {
		var n int
		if err := s.db.QueryRowContext(ctx, c.q, tenantID, id).Scan(&n); err != nil {
			return nil, err
		}
		out[c.name] = n
	}
	s.mu.Lock()
	counters := append([]func(context.Context, string, string) (map[string]int, error){}, s.onUserCount...)
	s.mu.Unlock()
	for _, f := range counters {
		m, err := f(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		for k, v := range m {
			out[k] += v
		}
	}
	for _, k := range RemovalCounts {
		if _, ok := out[k]; !ok {
			out[k] = 0
		}
	}
	return out, nil
}

// RemoveUser removes a person for an administrator. successor is the administrator who takes over shared content ("" means the actor). The
// actor cannot remove themselves (another administrator does that, the last administrator guard still applies), must hold what the person
// holds, and the person must be in the actor's tenant (anyone else's answers 404). The audit row names only the person's opaque id.
//
// dry runs every check the real call runs (self, the hold rules for the person and the successor, a valid successor, the last administrator
// guard) and stops before the audit row and the erasure; it returns what the real call would erase or hand over (R150-01). A refusal is a refusal
// either way, with the same status and the same denied audit row.
func (s *Service) RemoveUser(ctx context.Context, actor tenant.Principal, id, successor string, dry bool) (map[string]int, error) {
	aud := s.cfg.Audit
	if aud == nil {
		return nil, errNoAudit()
	}
	u, err := s.userByID(ctx, actor.TenantID, id)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return nil, apierr.NotFound("no such user", "")
	}
	deny := func(err error, reason string) error {
		_ = aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "denied", Detail: map[string]any{"user": id, "reason": reason}, Tenant: actor.TenantID, Actor: actor.UserID})
		return err
	}
	if id == actor.UserID {
		return nil, deny(apierr.Conflict("cannot_delete_self", "you cannot remove your own account", "Ask another administrator to remove it; the last administrator can never be removed."), "self")
	}
	if err := s.holdsTargetQ(ctx, s.db, actor, u); err != nil {
		return nil, deny(err, "escalation")
	}
	if successor == "" {
		successor = actor.UserID
	}
	if successor == id {
		return nil, deny(apierr.Validation("the successor cannot be the person who is removed", ""), "successor")
	}
	su, err := s.userByID(ctx, actor.TenantID, successor)
	if err != nil {
		return nil, err
	}
	if su == nil || su.Disabled {
		return nil, deny(apierr.Validation("the successor must be an active user of this tenant", ""), "successor")
	}
	if err := s.holdsTargetQ(ctx, s.db, actor, su); err != nil { // the actor cannot hand content to someone who holds more than they do
		return nil, deny(err, "successor_escalation")
	}
	if err := s.guardRemoval(ctx, actor.TenantID, id); err != nil { // the last administrator guard, before any row that says "ok" (the real removal meets it again under its lock)
		return nil, deny(err, "last_admin")
	}
	if dry {
		if strings.Contains(u.Username, "@") {
			ctx = tenant.WithAddresses(ctx, []string{u.Username})
		}
		return s.countRemoval(tenant.WithSuccessor(ctx, successor), actor.TenantID, id)
	}
	if strings.Contains(u.Username, "@") {
		ctx = tenant.WithAddresses(ctx, []string{u.Username})
	}
	counts, err := s.countRemoval(tenant.WithSuccessor(ctx, successor), actor.TenantID, id) // what is about to go, for the answer (the same numbers the dry run gave)
	if err != nil {
		return nil, err
	}
	if err := aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "ok", Detail: map[string]any{"user": id, "successor": successor}, Tenant: actor.TenantID, Actor: actor.UserID}); err != nil {
		return nil, errNoAudit() // no audit row, no removal
	}
	if err := s.DeleteUser(tenant.WithSuccessor(ctx, successor), actor.TenantID, id); err != nil {
		_ = aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "failed", Detail: map[string]any{"user": id}, Tenant: actor.TenantID, Actor: actor.UserID})
		return nil, err
	}
	return counts, nil
}

// guardRemoval runs the last administrator guard of DeleteUser without removing anyone: the change is applied in a transaction that is never
// committed (R150-01).
func (s *Service) guardRemoval(ctx context.Context, tenantID, id string) error {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	return s.guardUserChange(ctx, tenantID, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM users WHERE tenant_id=? AND id=?`, tenantID, id)
		return err
	})
}
