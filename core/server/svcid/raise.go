package svcid

import (
	"context"
	"fmt"
	"time"
)

// The level raise sweeper (X35.3f, SERVICE-IDENTITIES 8, SECURITY-LEVELS C14). Raising the security level must not leave authority that was
// approved under weaker rules: identities and credentials get the lifetime ceiling of the current level counted from their approval,
// and bindings approved at a weaker level (or older than the current lifetime or review period) wait for a new approval. The sweeper only
// removes or shortens authority: it never issues a credential, never widens a ceiling and never lengthens a date, so lowering the level
// changes nothing. Mints check the same rules live (R80-01); the sweeper makes the state visible, audited and cut off for credentials.

// LevelSweep counts what one run did.
type LevelSweep struct {
	IdentitiesCapped  int
	IdentitiesExpired int
	CredentialsCapped int
	BindingsPended    int
}

// Impact is the report of what a raise to a level would do to one workspace (the "impact report lines" of the level change screen).
type Impact struct {
	Identities  int
	Credentials int
	Bindings    int
	Lines       []string
}

// identityCap is the last moment an identity approved at its last review may live under a level.
func identityCap(x *Identity, level string) time.Time {
	return x.LastReviewedAt.Add(LevelLifetime[level])
}

// bindingStop says why a binding may not be used under a level now ("" when it may). It is the one rule for mints and for the sweeper.
func bindingStop(b *Binding, level string, now time.Time) string {
	switch {
	case levelRank[level] > levelRank[b.Level]:
		return "level_raised" // approved with a weaker strength (no step-up, one person)
	case !now.Before(b.ExpiresAt), !now.Before(b.ApprovedAt.Add(LevelLifetime[level])):
		return "expired"
	case !now.Before(b.ReviewDueAt), !now.Before(b.LastReviewedAt.Add(reviewPeriod(level))):
		return "review_overdue"
	}
	return ""
}

func (d *db) tenantsWithAuthority(ctx context.Context) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant FROM si_identity UNION SELECT tenant FROM si_binding`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (d *db) listBindings(ctx context.Context, tenantID string) ([]*Binding, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+bindCols+` FROM si_binding WHERE tenant=? AND state=?`, tenantID, BindingActive)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Binding
	for rows.Next() {
		b, err := scanBinding(tenantID, rows)
		if err != nil {
			continue // a corrupt row is skipped here and refused at every mint
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// capCreds shortens live credentials to created + lifetime. It never lengthens one. The count is the rows changed.
func (d *db) capCreds(ctx context.Context, tenantID string, lifetime time.Duration) (int, error) {
	r, err := d.ExecContext(ctx, `UPDATE si_credential SET expires_at = created_at + ? WHERE tenant=? AND revoked_at=0 AND expires_at > created_at + ?`, lifetime.Milliseconds(), tenantID, lifetime.Milliseconds())
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}

// SweepLevel applies the current level of every workspace to what exists. Run it from the same ticker as Sweep and once at start.
func (s *Service) SweepLevel(ctx context.Context) (LevelSweep, error) {
	var total LevelSweep
	tenants, err := s.db.tenantsWithAuthority(ctx)
	if err != nil {
		return total, err
	}
	now := s.o.Now().UTC()
	for _, tn := range tenants {
		level := s.level(ctx, tn)
		changed := false
		xs, err := s.db.list(ctx, tn)
		if err != nil {
			return total, err
		}
		for _, x := range xs {
			if x.State != StateActive && x.State != StateDisabled {
				continue
			}
			cp := identityCap(x, level)
			before := x.ExpiresAt
			if x.ExpiresAt.After(cp) {
				x.ExpiresAt = cp
			}
			expire := x.State == StateActive && !x.ExpiresAt.After(now)
			if expire {
				x.State = StateExpired
			}
			if x.ExpiresAt.Equal(before) && !expire {
				continue
			}
			if err := s.db.update(ctx, x, now); err != nil {
				continue // changed meanwhile: the next run sees it
			}
			changed = true
			if !x.ExpiresAt.Equal(before) {
				total.IdentitiesCapped++
				s.auditSystem(ctx, tn, "serviceidentity.level_cap", "serviceidentity/"+x.ID, "ok", map[string]any{"level": level, "before": before.Format(time.RFC3339), "after": x.ExpiresAt.Format(time.RFC3339)})
			}
			if expire {
				total.IdentitiesExpired++
				s.auditSystem(ctx, tn, "serviceidentity.expire", "serviceidentity/"+x.ID, "ok", map[string]any{"expiresAt": x.ExpiresAt.Format(time.RFC3339), "level": level})
			}
		}
		if n, err := s.db.capCreds(ctx, tn, LevelLifetime[level]); err == nil && n > 0 {
			total.CredentialsCapped += n
			changed = true
			s.auditSystem(ctx, tn, "serviceidentity.credential.level_cap", "tenant/"+tn, "ok", map[string]any{"level": level, "credentials": n})
		}
		bs, err := s.db.listBindings(ctx, tn)
		if err != nil {
			return total, err
		}
		for _, b := range bs {
			reason := bindingStop(b, level, now)
			if reason == "" {
				continue
			}
			if ok, err := s.db.markBinding(ctx, tn, b.SubjectKind, b.SubjectID, BindingActive, BindingPendingReview, reason); err == nil && ok {
				total.BindingsPended++
				changed = true
				s.auditSystem(ctx, tn, "serviceidentity.binding.pending_review", "serviceidentity/"+b.Identity, "denied", map[string]any{"subject": b.SubjectKind + "/" + b.SubjectID, "reason": reason, "level": level})
			}
		}
		if changed && s.o.Authz != nil {
			_ = s.o.Authz.BumpEpoch(ctx, tn)
		}
		if changed {
			s.authorityChanged(tn)
		}
	}
	return total, nil
}

// LevelImpact reports, without changing anything, what raising the workspace to level would do (identities and credentials shortened or
// ended, bindings that would wait for a new approval). A level that is not stronger than what was approved reports nothing.
func (s *Service) LevelImpact(ctx context.Context, tenantID, level string) (Impact, error) {
	var imp Impact
	if LevelLifetime[level] == 0 {
		return imp, nil
	}
	now := s.o.Now().UTC()
	xs, err := s.db.list(ctx, tenantID)
	if err != nil {
		return imp, err
	}
	for _, x := range xs {
		if x.State != StateActive && x.State != StateDisabled {
			continue
		}
		if cp := identityCap(x, level); x.ExpiresAt.After(cp) {
			imp.Identities++
			verb := "would end " + cp.Format("2006-01-02")
			if !cp.After(now) {
				verb = "would end at once"
			}
			imp.Lines = append(imp.Lines, fmt.Sprintf("service identity %s (%s) %s", x.Name, x.ID, verb))
		}
	}
	var nc int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM si_credential WHERE tenant=? AND revoked_at=0 AND expires_at > created_at + ?`, tenantID, LevelLifetime[level].Milliseconds()).Scan(&nc); err == nil && nc > 0 {
		imp.Credentials = nc
		imp.Lines = append(imp.Lines, fmt.Sprintf("%d credential(s) would be shortened to the lifetime of the level", nc))
	}
	bs, err := s.db.listBindings(ctx, tenantID)
	if err != nil {
		return imp, err
	}
	for _, b := range bs {
		if why := bindingStop(b, level, now); why != "" {
			imp.Bindings++
			imp.Lines = append(imp.Lines, fmt.Sprintf("binding %s/%s would wait for a new approval (%s)", b.SubjectKind, b.SubjectID, why))
		}
	}
	return imp, nil
}
