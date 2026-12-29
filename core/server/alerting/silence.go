package alerting

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/tenant"
)

// Silences (X34.2d-2, ALERTING 6). A silence mutes notifications only: evaluation, state and history continue. The rules it reaches (its scope)
// are computed when it is made, from what the silencer may write, and stored with a hash; each time it is applied the silencer's rights are read
// again, so a silence of a person who lost the right, or is gone, mutes nothing.

// silenceBody is what is stored in the body column.
type silenceBody struct {
	Matchers []Matcher `json:"matchers"`
	RuleIDs  []string  `json:"ruleIds,omitempty"`
	Reason   string    `json:"reason"`
}

type silenceRow struct {
	ID        string
	Tenant    string
	Body      silenceBody
	Scope     []string
	ScopeHash string
	Starts    time.Time
	Ends      time.Time
	ExpiredAt time.Time
	System    bool
	Broad     bool
	CreatedBy string
	CreatedAt time.Time
}

func (d *db) putSilence(ctx context.Context, x *silenceRow) error {
	b, _ := json.Marshal(x.Body)
	sc, _ := json.Marshal(x.Scope)
	_, err := d.ExecContext(ctx, `INSERT INTO al_silence (tenant,id,body,scope,scope_hash,starts,ends,expired_at,system,broad,created_by,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		x.Tenant, x.ID, string(b), string(sc), x.ScopeHash, ms(x.Starts), ms(x.Ends), ms(x.ExpiredAt), b2i(x.System), b2i(x.Broad), x.CreatedBy, ms(x.CreatedAt))
	return err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

const sCols = `id,body,scope,scope_hash,starts,ends,expired_at,system,broad,created_by,created_at`

func scanSilence(tn string, r interface{ Scan(...any) error }) (*silenceRow, error) {
	x := silenceRow{Tenant: tn}
	var body, scope string
	var st, en, ex, cr int64
	var sys, broad int
	if err := r.Scan(&x.ID, &body, &scope, &x.ScopeHash, &st, &en, &ex, &sys, &broad, &x.CreatedBy, &cr); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	_ = json.Unmarshal([]byte(body), &x.Body)
	_ = json.Unmarshal([]byte(scope), &x.Scope)
	x.Starts, x.Ends, x.ExpiredAt, x.CreatedAt = fromMS(st), fromMS(en), fromMS(ex), fromMS(cr)
	x.System, x.Broad = sys == 1, broad == 1
	return &x, nil
}

func (d *db) silences(ctx context.Context, tn string, system bool) ([]*silenceRow, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+sCols+` FROM al_silence WHERE tenant=? AND system=? ORDER BY ends DESC,id`, tn, b2i(system))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*silenceRow
	for rows.Next() {
		x, err := scanSilence(tn, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (d *db) silence(ctx context.Context, tn, id string) (*silenceRow, error) {
	return scanSilence(tn, d.QueryRowContext(ctx, `SELECT `+sCols+` FROM al_silence WHERE tenant=? AND id=? AND system=0`, tn, id))
}

// SilenceRequest makes a silence. StartsAt is optional (now). RuleIDs may be empty when matchers select.
type SilenceRequest struct {
	Matchers []Matcher `json:"matchers"`
	RuleIDs  []string  `json:"ruleIds"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
	Reason   string    `json:"reason"`
	DryRun   bool      `json:"-"`
}

// SilenceView is a silence as a reader sees it.
type SilenceView struct {
	ID        string     `json:"id"`
	Matchers  []Matcher  `json:"matchers"`
	RuleIDs   []string   `json:"ruleIds,omitempty"`
	Scope     []string   `json:"scope"`
	ScopeHash string     `json:"scopeHash"`
	StartsAt  time.Time  `json:"startsAt"`
	EndsAt    time.Time  `json:"endsAt"`
	Reason    string     `json:"reason"`
	CreatedBy string     `json:"createdBy"`
	CreatedAt time.Time  `json:"createdAt"`
	ExpiredAt *time.Time `json:"expiredAt,omitempty"`
	Active    bool       `json:"active"`
	Broad     bool       `json:"broad"`
}

func (s *Service) viewSilence(x *silenceRow) *SilenceView {
	now := s.o.Now().UTC()
	v := &SilenceView{ID: x.ID, Matchers: x.Body.Matchers, RuleIDs: x.Body.RuleIDs, Scope: x.Scope, ScopeHash: x.ScopeHash, StartsAt: x.Starts, EndsAt: x.Ends, Reason: x.Body.Reason,
		CreatedBy: x.CreatedBy, CreatedAt: x.CreatedAt, Broad: x.Broad, Active: x.ExpiredAt.IsZero() && !now.Before(x.Starts) && now.Before(x.Ends)}
	if v.Matchers == nil {
		v.Matchers = []Matcher{}
	}
	if v.Scope == nil {
		v.Scope = []string{}
	}
	if !x.ExpiredAt.IsZero() {
		t := x.ExpiredAt
		v.ExpiredAt = &t
	}
	return v
}

func isAlertAdmin(p tenant.Principal) bool { return p.HasScope("admin") || p.HasScope("alerts:admin") }

// couldMatch says whether a rule can produce instances a silence's matchers select: a matcher on a label the rule carries (or its severity) is
// decided now, a matcher on a label that only the series carry is decided when the silence is applied.
func couldMatch(r Rule, ms []Matcher) bool {
	lb := map[string]string{"severity": r.Severity}
	for k, v := range r.Labels {
		lb[k] = v
	}
	for _, m := range ms {
		if _, known := lb[m.Key]; !known {
			continue
		}
		if ok, err := m.Match(lb); err != nil || !ok {
			return false
		}
	}
	return true
}

// CreateSilence makes a silence. The silencer needs write on every rule it selects; a broad silence (no positive anchor, or more than ten rules)
// needs an alert admin with step-up and then reaches rules of every owner.
func (s *Service) CreateSilence(ctx context.Context, req SilenceRequest) (*SilenceView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	now := s.o.Now().UTC()
	sil := Silence{Matchers: req.Matchers, RuleIDs: req.RuleIDs, StartsAt: req.StartsAt, EndsAt: req.EndsAt, Reason: req.Reason}
	if sil.StartsAt.IsZero() {
		sil.StartsAt = now
	}
	if err := ValidateSilence(sil, now, s.level(ctx, p.TenantID)); err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	all, err := s.db.rules(ctx, p.TenantID, "")
	if err != nil {
		return nil, apierr.Internal()
	}
	byID := map[string]*RuleRow{}
	for _, r := range all {
		byID[r.Body.ID] = r
	}
	// the rules the silence could reach, from the request
	var cand []*RuleRow
	if len(req.RuleIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range req.RuleIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			if _, ok := byID[id]; !ok {
				return nil, apierr.NotFound("no such rule", "It may not exist, or you may not have access to it.")
			}
			cand = append(cand, byID[id])
		}
	} else {
		for _, r := range all {
			cand = append(cand, r)
		}
	}
	var scoped []*RuleRow
	for _, r := range cand {
		if couldMatch(r.Body, req.Matchers) {
			scoped = append(scoped, r)
		}
	}
	// the rules the person may write
	writable := map[string]bool{}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Write, authz.AlertRuleType)
	if err != nil {
		return nil, apierr.Internal()
	}
	for _, it := range items {
		writable[it.ID] = true
	}
	var mine []*RuleRow
	for _, r := range scoped {
		if writable[r.Body.ID] {
			mine = append(mine, r)
		}
	}
	if len(req.RuleIDs) > 0 && len(mine) < len(scoped) { // naming a rule one may not write looks like naming one that does not exist
		return nil, apierr.NotFound("no such rule", "It may not exist, or you may not have access to it.")
	}
	broad := sil.Broad(len(mine))
	chosen := mine
	if broad {
		if !isAlertAdmin(p) {
			return nil, apierr.Forbidden("insufficient_scope", "a silence this wide is made by an alert administrator", "Narrow it to your own rules, or ask an administrator.")
		}
		chosen = scoped // an administrator with step-up reaches every selected rule of the workspace
	}
	ids := make([]string, 0, len(chosen))
	for _, r := range chosen {
		ids = append(ids, r.Body.ID)
	}
	sort.Strings(ids)
	row := &silenceRow{ID: newID("as_"), Tenant: p.TenantID, Body: silenceBody{Matchers: req.Matchers, RuleIDs: req.RuleIDs, Reason: req.Reason}, Scope: ids,
		ScopeHash: hashHex(ids...), Starts: sil.StartsAt.UTC(), Ends: sil.EndsAt.UTC(), Broad: broad, CreatedBy: p.UserID, CreatedAt: now}
	if req.DryRun {
		row.ID = ""
		return s.viewSilence(row), nil
	}
	if broad {
		if err := s.strong(ctx, p, "make a silence this wide"); err != nil {
			return nil, err
		}
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.AlertSilenceType, ID: row.ID}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.silence.create", Target: "silence/" + row.ID, Tenant: p.TenantID, Actor: p.UserID,
		Detail: map[string]any{"rules": len(ids), "scopeHash": row.ScopeHash, "broad": broad, "endsAt": row.Ends.Format(time.RFC3339)}}, func() error {
		if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{}); err != nil {
			return err
		}
		if err := s.db.putSilence(ctx, row); err != nil {
			_ = s.o.Authz.Remove(ctx, ref)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err, "silence")
	}
	return s.viewSilence(row), nil
}

// ListSilences lists the silences the caller may read, expired ones included until the sweep removes them (30 days after they ended).
func (s *Service) ListSilences(ctx context.Context) ([]*SilenceView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.AlertSilenceType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]bool{}
	for _, it := range items {
		ok[it.ID] = true
	}
	rows, err := s.db.silences(ctx, p.TenantID, false)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*SilenceView{}
	for _, x := range rows {
		if ok[x.ID] {
			out = append(out, s.viewSilence(x))
		}
	}
	return out, nil
}

// GetSilence returns one silence the caller may read.
func (s *Service) GetSilence(ctx context.Context, id string) (*SilenceView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertSilenceType, id); err != nil {
		return nil, err
	}
	x, err := s.db.silence(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "silence")
	}
	return s.viewSilence(x), nil
}

// ExpireSilence ends a silence now. The row stays visible for 30 days.
func (s *Service) ExpireSilence(ctx context.Context, id string) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Delete, authz.AlertSilenceType, id); err != nil {
		return err
	}
	x, err := s.db.silence(ctx, p.TenantID, id)
	if err != nil {
		return mapErr(err, "silence")
	}
	now := s.o.Now().UTC()
	return mapErr(s.auditThen(ctx, audit.Entry{Action: "alerting.silence.delete", Target: "silence/" + id, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"scopeHash": x.ScopeHash}}, func() error {
		_, err := s.db.ExecContext(ctx, `UPDATE al_silence SET expired_at=?, ends=MIN(ends,?) WHERE tenant=? AND id=? AND expired_at=0`, ms(now), ms(now), p.TenantID, id)
		return err
	}), "silence")
}

// Suppression returns the silences that apply to an instance of a rule now: active, the rule in their scope, every matcher matching the labels
// the instance carries (the rule's labels, its severity and the series labels), and the silencer still holding the right to write the rule.
// Notification is the only thing it changes. The system class is not covered by it (SystemSilenced).
func (s *Service) Suppression(ctx context.Context, tn, ruleID string, labels map[string]string) []string {
	rows, err := s.db.silences(ctx, tn, false)
	if err != nil || len(rows) == 0 || s.o.Principals == nil || s.o.Authz == nil {
		return nil
	}
	rule, err := s.db.rule(ctx, tn, ruleID)
	if err != nil {
		return nil
	}
	lb := map[string]string{}
	for k, v := range labels {
		lb[k] = v
	}
	for k, v := range rule.Body.Labels {
		lb[k] = v
	}
	lb["severity"] = rule.Body.Severity // the rule's own value wins over any label of the data (R93-01)
	now := s.o.Now().UTC()
	live := map[string]bool{}
	var out []string
	for _, x := range rows {
		if !x.ExpiredAt.IsZero() || now.Before(x.Starts) || !now.Before(x.Ends) || !containsStr(x.Scope, ruleID) {
			continue
		}
		matched := true
		for _, m := range x.Body.Matchers {
			if ok, err := m.Match(lb); err != nil || !ok {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		key := x.CreatedBy + "|" + b2s(x.Broad)
		ok, seen := live[key]
		if !seen {
			ok = s.silencerStillMay(ctx, tn, x, ruleID)
			live[key] = ok
		}
		if ok {
			out = append(out, x.ID)
		}
	}
	sort.Strings(out)
	return out
}

func b2s(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func containsStr(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// silencerStillMay reads the silencer's rights again: a broad silence needs the person to still be an alert administrator, any other the
// right to write the rule. A person who is gone or disabled, or cannot be resolved, mutes nothing.
func (s *Service) silencerStillMay(ctx context.Context, tn string, x *silenceRow, ruleID string) bool {
	p, ok, err := s.o.Principals.Resolve(ctx, tn, x.CreatedBy)
	if err != nil || !ok || p.TenantID != tn {
		return false
	}
	if x.Broad {
		return isAlertAdmin(p)
	}
	return s.o.Authz.Can(ctx, authz.FromTenant(p), authz.Write, authz.Ref{Tenant: tn, Type: authz.AlertRuleType, ID: ruleID}).Allow
}

// ---- system class ----

// SystemSilenceRequest silences the system class of notifications (NOTIFICATIONS 12) for a short time.
type SystemSilenceRequest struct {
	Reason string    `json:"reason"`
	Until  time.Time `json:"until"`
}

// SystemSilence mutes system class notices of the workspace for at most four hours at every level. It is a separate control: an alert
// administrator with step-up, and it is audited as alerting.system.silence. A rule silence never reaches the system class.
func (s *Service) SystemSilence(ctx context.Context, req SystemSilenceRequest) (*SilenceView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := sessionAdmin(p, "muting system notices is done by an administrator who is signed in"); err != nil {
		return nil, err
	}
	now := s.o.Now().UTC()
	if err := notify.PlainText(req.Reason, 3, 200); err != nil {
		return nil, apierr.Validation("the reason: "+err.Error(), "")
	}
	if req.Until.IsZero() || !req.Until.After(now) || req.Until.Sub(now) > time.Duration(SystemSilenceMaxHours)*time.Hour {
		return nil, apierr.Validation("a system silence ends within four hours", "")
	}
	if err := s.strong(ctx, p, "mute system notices"); err != nil {
		return nil, err
	}
	row := &silenceRow{ID: newID("as_"), Tenant: p.TenantID, Body: silenceBody{Reason: req.Reason}, Starts: now, Ends: req.Until.UTC(), System: true, CreatedBy: p.UserID, CreatedAt: now}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.system.silence", Target: "silence/system", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"endsAt": row.Ends.Format(time.RFC3339)}}, func() error {
		return s.db.putSilence(ctx, row)
	})
	if err != nil {
		return nil, mapErr(err, "silence")
	}
	return s.viewSilence(row), nil
}

// ClearSystemSilence ends every system silence of the workspace now.
func (s *Service) ClearSystemSilence(ctx context.Context) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := sessionAdmin(p, "ending a system silence is done by an administrator who is signed in"); err != nil {
		return err
	}
	now := s.o.Now().UTC()
	return mapErr(s.auditThen(ctx, audit.Entry{Action: "alerting.system.silence", Target: "silence/system", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"cleared": true}}, func() error {
		_, err := s.db.ExecContext(ctx, `UPDATE al_silence SET expired_at=?, ends=MIN(ends,?) WHERE tenant=? AND system=1 AND expired_at=0`, ms(now), ms(now), p.TenantID)
		return err
	}), "silence")
}

// SystemSilenced reports that system class notices of the tenant are muted now (the notification service asks before it sends a signal).
func (s *Service) SystemSilenced(ctx context.Context, tn string) bool {
	rows, err := s.db.silences(ctx, tn, true)
	if err != nil {
		return false
	}
	now := s.o.Now().UTC()
	for _, x := range rows {
		if x.ExpiredAt.IsZero() && !now.Before(x.Starts) && now.Before(x.Ends) {
			return true
		}
	}
	return false
}

// sweepSilences removes silences that ended more than 30 days ago, with their authorization objects.
func (s *Service) sweepSilences(ctx context.Context, tn string, now time.Time) {
	cut := ms(now.Add(-30 * 24 * time.Hour))
	rows, err := s.db.QueryContext(ctx, `SELECT id,system FROM al_silence WHERE tenant=? AND ends<?`, tn, cut)
	if err != nil {
		return
	}
	var ids []string
	var sys []bool
	for rows.Next() {
		var id string
		var sy int
		if rows.Scan(&id, &sy) == nil {
			ids, sys = append(ids, id), append(sys, sy == 1)
		}
	}
	rows.Close()
	for i, id := range ids {
		if !sys[i] && s.o.Authz != nil {
			_ = s.o.Authz.Remove(ctx, authz.Ref{Tenant: tn, Type: authz.AlertSilenceType, ID: id})
		}
		_, _ = s.db.ExecContext(ctx, `DELETE FROM al_silence WHERE tenant=? AND id=?`, tn, id)
	}
}

// sessionAdmin requires a signed-in alert administrator. A token is refused with session_required (the scope was fine), not insufficient_scope.
func sessionAdmin(p tenant.Principal, what string) error {
	if p.AuthMethod != tenant.AuthSession {
		return apierr.Forbidden("session_required", what, "Sign in and use the Alerting page.")
	}
	if !isAlertAdmin(p) {
		return apierr.Forbidden("forbidden_resource", what, "Ask a workspace administrator.")
	}
	return nil
}
