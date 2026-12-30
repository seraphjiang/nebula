package svcid

import (
	"context"

	"nebula.dev/nebula/core/server/audit"
)

// OwnerRemoved ends every service identity a removed person owned (R143-02): it is revoked, its credentials stop and every binding ends at its
// next run. Nobody inherits an identity, because lending its use is the owner's alone; a new one is created and approved by a person. Each
// revoke writes an audit row (the identity id and the fact, no name of the person) before the change.
func (s *Service) OwnerRemoved(ctx context.Context, tenantID, userID string) error {
	xs, err := s.db.list(ctx, tenantID)
	if err != nil {
		return err
	}
	now := s.o.Now().UTC()
	changed := false
	for _, x := range xs {
		if x.Owner != userID || x.State == StateRevoked {
			continue
		}
		before := x.State
		if err := s.auditThen(ctx, audit.Entry{Action: "serviceidentity.revoke", Target: "serviceidentity/" + x.ID, Tenant: tenantID, Actor: "system:directory",
			Detail: map[string]any{"action": ActionRevoke, "before": before, "reason": "owner removed"}}, func() error {
			x.State = StateRevoked
			if err := s.db.revokeCreds(ctx, tenantID, x.ID, now); err != nil {
				return err
			}
			return s.db.update(ctx, x, now)
		}); err != nil {
			return err
		}
		changed = true
	}
	if changed {
		if err := s.o.Authz.BumpEpoch(ctx, tenantID); err != nil {
			return err
		}
		s.authorityChanged(tenantID)
	}
	return nil
}

// CountUser is how many identities OwnerRemoved would revoke (R150-01).
func (s *Service) CountUser(ctx context.Context, tenantID, userID string) (map[string]int, error) {
	xs, err := s.db.list(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	n := 0
	for _, x := range xs {
		if x.Owner == userID && x.State != StateRevoked {
			n++
		}
	}
	return map[string]int{"serviceIdentitiesRevoked": n}, nil
}
