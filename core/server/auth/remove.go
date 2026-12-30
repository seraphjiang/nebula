package auth

import (
	"context"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/tenant"
)

// Removing a person (R143-02, S-029). The route is DELETE /v1/auth/users/{id}: a signed-in administrator session, the administrator's own
// password again (step-up), the same hold rule as every other change to a person, the last administrator guard, and an audit row written
// before anything is erased. The erasure hooks of the other modules (OnUserRemoved) get the successor of the person's shared content through
// the context (tenant.SuccessorFrom): everything the person owned that other people use is handed to that administrator, everything personal is erased.

// ConfirmPassword is the step-up of removing a person: it checks the signed-in administrator's own current password, with the same lockout and
// failure counting as a sign-in. An external (identity provider) administrator has no local password and cannot step up here (fail closed).
func (s *Service) ConfirmPassword(ctx context.Context, p tenant.Principal, password string) error {
	u, err := s.userByID(ctx, p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	if u == nil || u.External || u.pwHash == "" {
		return apierr.Forbidden("step_up_unavailable", "this account has no local password to confirm with", "Ask an administrator with a local password to remove the person.")
	}
	if _, err := s.Login(ctx, p.TenantID, u.Username, password); err != nil {
		if errors.Is(err, errBadLogin) {
			return apierr.Forbidden("step_up_required", "confirm your identity again with your own current password", "Enter your password and try again.")
		}
		return err
	}
	return nil
}

// RemoveUser removes a person for an administrator. successor is the administrator who takes over shared content ("" means the actor). The
// actor cannot remove themselves (another administrator does that, the last administrator guard still applies), must hold what the person
// holds, and the person must be in the actor's tenant (anyone else's answers 404). The audit row names only the person's opaque id.
func (s *Service) RemoveUser(ctx context.Context, actor tenant.Principal, id, successor string) error {
	aud := s.cfg.Audit
	if aud == nil {
		return errNoAudit()
	}
	u, err := s.userByID(ctx, actor.TenantID, id)
	if err != nil {
		return err
	}
	if u == nil {
		return apierr.NotFound("no such user", "")
	}
	deny := func(err error, reason string) error {
		_ = aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "denied", Detail: map[string]any{"user": id, "reason": reason}, Tenant: actor.TenantID, Actor: actor.UserID})
		return err
	}
	if id == actor.UserID {
		return deny(apierr.Conflict("cannot_delete_self", "you cannot remove your own account", "Ask another administrator to remove it; the last administrator can never be removed."), "self")
	}
	if err := s.holdsTargetQ(ctx, s.db, actor, u); err != nil {
		return deny(err, "escalation")
	}
	if successor == "" {
		successor = actor.UserID
	}
	if successor == id {
		return deny(apierr.Validation("the successor cannot be the person who is removed", ""), "successor")
	}
	su, err := s.userByID(ctx, actor.TenantID, successor)
	if err != nil {
		return err
	}
	if su == nil || su.Disabled {
		return deny(apierr.Validation("the successor must be an active user of this tenant", ""), "successor")
	}
	if err := s.holdsTargetQ(ctx, s.db, actor, su); err != nil { // the actor cannot hand content to someone who holds more than they do
		return deny(err, "successor_escalation")
	}
	if err := aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "ok", Detail: map[string]any{"user": id, "successor": successor}, Tenant: actor.TenantID, Actor: actor.UserID}); err != nil {
		return errNoAudit() // no audit row, no removal
	}
	if err := s.DeleteUser(tenant.WithSuccessor(ctx, successor), actor.TenantID, id); err != nil {
		_ = aud.Record(ctx, audit.Entry{Action: "access.user.delete", Target: "user/" + id, Outcome: "failed", Detail: map[string]any{"user": id}, Tenant: actor.TenantID, Actor: actor.UserID})
		return err
	}
	return nil
}
