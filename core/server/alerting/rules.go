package alerting

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// RuleView is a rule as the API shows it: the current text, whether an approved version runs, and the binding hash.
type RuleView struct {
	Rule
	Approved bool   `json:"approved"`
	Hash     string `json:"hash"`
	// ApprovedHash is the hash of the version that runs (empty until the first approval).
	ApprovedHash string    `json:"approvedHash,omitempty"`
	CreatedBy    string    `json:"createdBy"`
	CreatedAt    time.Time `json:"createdAt"`
}

func viewRule(r *RuleRow) *RuleView {
	v := &RuleView{Rule: r.Body, Approved: r.Approved != nil, Hash: r.Body.BindingHash(), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt}
	v.State = r.State
	if r.Approved != nil {
		v.ApprovedHash = r.Approved.BindingHash()
	}
	return v
}

// RuleRequest creates a rule. It carries no recipient, channel or URL: unknown fields are not part of the type, and labels must be in the
// tenant's registry (ALR-S1).
type RuleRequest struct {
	Group      string            `json:"group"`
	Name       string            `json:"name"`
	Expr       Expr              `json:"expr"`
	Condition  Condition         `json:"condition"`
	For        Duration          `json:"for"`
	KeepFiring Duration          `json:"keepFiring"`
	NoData     string            `json:"noData"`
	OnError    string            `json:"onError"`
	Severity   string            `json:"severity"`
	Labels     map[string]string `json:"labels"`
	// RouteLabelKeys: see Rule.
	RouteLabelKeys []string `json:"routeLabelKeys"`
	// Draft stores the rule as a draft: never evaluated, never part of an approval (the agent and imports create drafts).
	Draft bool `json:"draft"`
	// Shared makes a workspace rule nobody owns (needs create_shared, which the admin role holds). When absent, a rule made in a workspace group by someone who holds
	// create_shared is a workspace rule too, so the administrators who govern the group can read what they approve; otherwise it is private to its author (X25.p17-1).
	Shared *bool `json:"shared"`
	DryRun bool  `json:"-"`
}

func (s *Service) checkRule(ctx context.Context, p tenant.Principal, r *Rule) error {
	if err := ValidateRule(*r, s.labels(ctx, p.TenantID)); err != nil {
		return apierr.Validation(err.Error(), "")
	}
	// R90-01: a saved query is read as the writer (no read right, no rule), its data source is recorded in the rule and the writer must be
	// able to query it, and its content hash is written by the server (never taken from the request), so a later change of the saved query
	// is a change of the approved binding.
	for x := &r.Expr; x != nil; x = x.Source {
		if x.Kind != ExprSavedQuery {
			continue
		}
		sq, err := s.resolveSaved(ctx, p, x.SavedQuery)
		if err != nil {
			return err
		}
		x.Datasource, x.SavedRev, x.SavedHash = sq.Datasource, sq.Revision, sq.ContentHash
	}
	if why := s.dsWhy(ctx, p, r.Expr); why != "" { // R72-05: writing a rule needs query on its data source, now
		if e := dsRefusal(why, r.Name); e != nil {
			return e
		}
		return apierr.Forbidden("datasource_not_held", "you cannot write a rule on a data source you cannot query yourself", "Ask for the query right, or use another data source.")
	}
	return nil
}

// CreateRule stores a rule in a group the caller may write. A new rule always waits for the approval of its group (pending_review), because a
// new expression changes the binding hash; a draft waits for nothing and runs nothing.
func (s *Service) CreateRule(ctx context.Context, req RuleRequest) (*RuleView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertGroupType, req.Group); err != nil {
		return nil, err
	}
	g, err := s.db.group(ctx, p.TenantID, req.Group)
	if err != nil {
		return nil, mapErr(err, "group")
	}
	lim := s.limits(ctx, p.TenantID)
	if n, err := s.db.countRules(ctx, p.TenantID); err != nil {
		return nil, apierr.Internal()
	} else if n >= lim.MaxRules {
		return nil, apierr.New(429, "limit_exceeded", "this workspace reached its limit of alert rules", "Delete rules that are no longer used.")
	}
	in, err := s.db.rules(ctx, p.TenantID, g.ID)
	if err != nil {
		return nil, apierr.Internal()
	}
	if len(in) >= lim.MaxGroupRules {
		return nil, apierr.New(429, "limit_exceeded", fmt.Sprintf("a group has at most %d rules", lim.MaxGroupRules), "Put the rule in another group.")
	}
	state := "pending_review"
	if req.Draft {
		state = "draft"
	}
	r := Rule{ID: newID("ar_"), Group: g.ID, Name: req.Name, Expr: req.Expr, Condition: req.Condition, For: req.For, KeepFiring: req.KeepFiring, NoData: req.NoData,
		OnError: req.OnError, Severity: req.Severity, Labels: req.Labels, RouteLabelKeys: req.RouteLabelKeys, State: state, Version: 1}
	if r.NoData == "" {
		r.NoData = "nodata"
	}
	if r.OnError == "" {
		r.OnError = "error"
	}
	if r.Severity == "" {
		r.Severity = "warning"
	}
	if err := s.checkRule(ctx, p, &r); err != nil {
		return nil, err
	}
	now := s.o.Now().UTC()
	row := &RuleRow{Tenant: p.TenantID, Body: r, State: state, CreatedBy: p.UserID, CreatedAt: now, UpdatedAt: now}
	ref := authz.Ref{Tenant: p.TenantID, Type: authz.AlertRuleType, ID: r.ID}
	workspace := false
	owner, found, _ := s.o.Authz.Exists(ctx, authz.Ref{Tenant: p.TenantID, Type: authz.AlertGroupType, ID: g.ID})
	groupIsWorkspace := found && owner == ""
	if req.Shared != nil && *req.Shared {
		// R122-02: a workspace rule inside a private group would let another administrator read its query by id while the group stays hidden; the group is the unit of
		// review, so a rule can be a workspace object only in a workspace group
		if !groupIsWorkspace {
			return nil, apierr.Validation("a shared rule belongs in a shared group", "Make the group shared first, or leave the rule private.", apierr.Detail{Path: "shared", Issue: "group_not_shared"})
		}
		workspace = true
	} else if req.Shared == nil && groupIsWorkspace {
		workspace = s.o.Authz.Can(ctx, authz.FromTenant(p), authz.CreateShared, authz.Ref{Tenant: p.TenantID, Type: authz.AlertRuleType}).Allow
	}
	// R122-04: a dry run answers what the real call would, including the right to create: create_shared for a workspace object, create otherwise
	act := authz.Create
	if workspace {
		act = authz.CreateShared
	}
	if d := s.o.Authz.Can(ctx, authz.FromTenant(p), act, authz.Ref{Tenant: p.TenantID, Type: authz.AlertRuleType}); !d.Allow {
		return nil, denialFor(d, authz.AlertRuleType, act)
	}
	if req.DryRun {
		return viewRule(row), nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.rule.create", Target: "rule/" + r.ID, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"group": g.ID, "name": r.Name, "state": state, "hash": r.BindingHash(), "workspace": workspace}}, func() error {
		if err := s.o.Authz.Create(ctx, authz.FromTenant(p), ref, authz.CreateOpts{Workspace: workspace}); err != nil {
			return err
		}
		if err := s.db.putRule(ctx, row, 0, true); err != nil {
			_ = s.o.Authz.Remove(ctx, ref)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	return viewRule(row), nil
}

// RuleUpdate replaces the parts of a rule that are given. The group of a rule never changes.
type RuleUpdate struct {
	Name       *string            `json:"name"`
	Expr       *Expr              `json:"expr"`
	Condition  *Condition         `json:"condition"`
	For        *Duration          `json:"for"`
	KeepFiring *Duration          `json:"keepFiring"`
	NoData     *string            `json:"noData"`
	OnError    *string            `json:"onError"`
	Severity   *string            `json:"severity"`
	Labels     *map[string]string `json:"labels"`
	// RouteLabelKeys replaces the list of data label keys routing may see; a change needs a new approval (it is in the binding hash).
	RouteLabelKeys *[]string `json:"routeLabelKeys"`
	// State moves a rule between active and paused, or turns a draft into a rule awaiting approval.
	State   *string `json:"state"`
	Version int     `json:"version"`
	DryRun  bool    `json:"-"`
}

// UpdateRule applies a change. A change of the expression (the binding hash) puts the rule in pending_review while the approved version keeps
// evaluating; tuning (threshold, for, severity, labels, name) takes effect at once because it only changes what is told to people the policy
// already decided about (ALERTING 3.2).
func (s *Service) UpdateRule(ctx context.Context, id string, req RuleUpdate) (*RuleView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertRuleType, id); err != nil {
		return nil, err
	}
	row, err := s.db.rule(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	if req.Version != 0 && req.Version != row.Body.Version {
		return nil, mapErr(errConflict, "rule")
	}
	r := row.Body
	oldHash := r.BindingHash()
	if req.Name != nil {
		r.Name = *req.Name
	}
	if req.Expr != nil {
		r.Expr = *req.Expr
	}
	if req.Condition != nil {
		r.Condition = *req.Condition
	}
	if req.For != nil {
		r.For = *req.For
	}
	if req.KeepFiring != nil {
		r.KeepFiring = *req.KeepFiring
	}
	if req.NoData != nil {
		r.NoData = *req.NoData
	}
	if req.OnError != nil {
		r.OnError = *req.OnError
	}
	if req.Severity != nil {
		r.Severity = *req.Severity
	}
	if req.Labels != nil {
		r.Labels = *req.Labels
	}
	if req.RouteLabelKeys != nil {
		r.RouteLabelKeys = *req.RouteLabelKeys
	}
	state := row.State
	if req.State != nil {
		switch *req.State {
		case "paused", "active":
			if state != "active" && state != "paused" && !(state == "pending_review" && row.Approved != nil) {
				return nil, apierr.Conflict("not_approved", "only an approved rule can be paused or resumed", "Approve its group first.")
			}
			state = *req.State
		case "pending_review":
			if state != "draft" {
				return nil, apierr.Validation("only a draft is sent to approval by hand", "")
			}
			state = "pending_review"
		default:
			return nil, apierr.Validation("state is active, paused or pending_review", "")
		}
	}
	r.State = state
	if err := s.checkRule(ctx, p, &r); err != nil {
		return nil, err
	}
	newHash := r.BindingHash()
	row.Body = r
	switch {
	case row.Approved != nil && newHash == row.Approved.BindingHash(): // tuning: the approved version is the new text
		a := r
		a.State = ""
		row.Approved = &a
		if state == "pending_review" { // the expression is back to the approved one
			state = "active"
		}
	case row.Approved != nil && newHash != oldHash && (state == "active" || state == "paused"):
		state = "pending_review"
	}
	row.State, row.Body.State = state, state
	prev := row.Body.Version
	row.Body.Version++
	row.UpdatedAt = s.o.Now().UTC()
	if req.DryRun {
		return viewRule(row), nil
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.rule.update", Target: "rule/" + id, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"name": r.Name, "state": state, "hashBefore": oldHash, "hashAfter": newHash}}, func() error {
		return s.db.putRule(ctx, row, prev, false)
	})
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	return viewRule(row), nil
}

// GetRule reads a rule.
func (s *Service) GetRule(ctx context.Context, id string) (*RuleView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertRuleType, id); err != nil {
		return nil, err
	}
	row, err := s.db.rule(ctx, p.TenantID, id)
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	return viewRule(row), nil
}

// ListRules returns the rules of a group (all groups when empty) the caller may read.
func (s *Service) ListRules(ctx context.Context, group string) ([]*RuleView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.AlertRuleType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ok := map[string]bool{}
	for _, it := range items {
		ok[it.ID] = true
	}
	all, err := s.db.rules(ctx, p.TenantID, group)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := []*RuleView{}
	for _, r := range all {
		if ok[r.Body.ID] {
			out = append(out, viewRule(r))
		}
	}
	return out, nil
}

// DeleteRule removes a rule and its instances. History stays until retention.
func (s *Service) DeleteRule(ctx context.Context, id string) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Delete, authz.AlertRuleType, id); err != nil {
		return err
	}
	err = s.auditThen(ctx, audit.Entry{Action: "alerting.rule.delete", Target: "rule/" + id, Tenant: p.TenantID, Actor: p.UserID}, func() error {
		if err := s.db.deleteRule(ctx, p.TenantID, id); err != nil {
			return err
		}
		return s.o.Authz.Remove(ctx, authz.Ref{Tenant: p.TenantID, Type: authz.AlertRuleType, ID: id})
	})
	return mapErr(err, "rule")
}

// ---- instances, history, acknowledge ----

// InstanceView is one alert instance. Label values are shown only to a reader who may query the rule's data source; others see the
// fingerprint and the state (S-112).
type InstanceView struct {
	Fingerprint string            `json:"fingerprint"`
	State       State             `json:"state"`
	Since       time.Time         `json:"since"`
	Labels      map[string]string `json:"labels,omitempty"`
	Masked      bool              `json:"masked,omitempty"`
	Ack         *Ack              `json:"ack,omitempty"`
}

// FiringView is one firing instance in the aggregate read. It carries no label values: it answers "what is firing", not "why".
type FiringView struct {
	Rule        string    `json:"rule"`
	Fingerprint string    `json:"fingerprint"`
	State       State     `json:"state"`
	Since       time.Time `json:"since"`
}

// FiringList is the answer of FiringInstances; Truncated is true when more matched than are listed, so the reader must not call it complete.
type FiringList struct {
	Items     []FiringView `json:"items"`
	Truncated bool         `json:"truncated"`
	// Unchecked counts the active rules the caller may read whose last check failed (X25.p15-11): "nothing is firing" is not an all-clear while it is above 0.
	Unchecked int `json:"unchecked"`
}

const (
	firingDefault = 500
	firingMax     = 1000
)

// FiringInstances lists the firing instances of the rules the caller may read in one read (R102-01), instead of one list per rule.
func (s *Service) FiringInstances(ctx context.Context, limit int) (*FiringList, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if s.o.Authz == nil {
		return nil, apierr.Internal()
	}
	if limit < 1 || limit > firingMax {
		limit = firingDefault
	}
	items, err := s.o.Authz.Filter(ctx, authz.FromTenant(p), authz.Read, authz.AlertRuleType)
	if err != nil {
		return nil, apierr.Internal()
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	// the readable rule ids go into the query, so the row limit applies after the filter: unreadable rules cost the caller nothing, the newest
	// firing rows of the rules they may read come first, and Truncated is true only when readable rows were actually cut (R103-01)
	xs, err := s.db.firingInstancesOf(ctx, p.TenantID, ids, limit+1)
	if err != nil {
		return nil, apierr.Internal()
	}
	out := &FiringList{Items: []FiringView{}}
	if out.Unchecked, err = s.db.uncheckedRules(ctx, p.TenantID, ids); err != nil {
		return nil, apierr.Internal()
	}
	for _, x := range xs {
		if len(out.Items) >= limit {
			out.Truncated = true
			break
		}
		out.Items = append(out.Items, FiringView{Rule: x.Rule, Fingerprint: x.Fingerprint, State: x.State, Since: x.Since})
	}
	return out, nil
}

// Instances lists the instances of a rule the caller may read.
func (s *Service) Instances(ctx context.Context, ruleID string) ([]InstanceView, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertRuleType, ruleID); err != nil {
		return nil, err
	}
	row, err := s.db.rule(ctx, p.TenantID, ruleID)
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	xs, err := s.db.instances(ctx, p.TenantID, ruleID)
	if err != nil {
		return nil, apierr.Internal()
	}
	see := s.canQueryRef(ctx, p, row.Body.Expr)
	out := make([]InstanceView, 0, len(xs))
	for _, x := range xs {
		v := InstanceView{Fingerprint: x.Fingerprint, State: x.State, Since: x.Since, Ack: x.Ack}
		if see {
			v.Labels = x.Labels
		} else if len(x.Labels) > 0 {
			v.Masked = true
		}
		out = append(out, v)
	}
	return out, nil
}

// History returns the newest events of a rule. A reader with `read` on the rule sees the timeline and the times; the value and the label
// values come only with `query` on the rule's data source now (ALR-S5).
func (s *Service) History(ctx context.Context, ruleID string, limit int) ([]Event, error) {
	p, err := person(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.need(ctx, p, authz.Read, authz.AlertRuleType, ruleID); err != nil {
		return nil, err
	}
	row, err := s.db.rule(ctx, p.TenantID, ruleID)
	if err != nil {
		return nil, mapErr(err, "rule")
	}
	if limit < 1 || limit > 500 {
		limit = 100
	}
	out, err := s.db.events(ctx, p.TenantID, ruleID, limit, s.canQueryRef(ctx, p, row.Body.Expr))
	if err != nil {
		return nil, apierr.Internal()
	}
	if out == nil {
		out = []Event{}
	}
	return out, nil
}

// Ack acknowledges a firing instance: a flag that suppresses nothing (ALERTING 4). It needs `write` on the rule.
func (s *Service) Ack(ctx context.Context, ruleID, fingerprint, note string) error {
	p, err := person(ctx)
	if err != nil {
		return err
	}
	if err := s.need(ctx, p, authz.Write, authz.AlertRuleType, ruleID); err != nil {
		return err
	}
	if len(note) > 200 {
		return apierr.Validation("the note is at most 200 characters", "")
	}
	xs, err := s.db.instances(ctx, p.TenantID, ruleID)
	if err != nil {
		return apierr.Internal()
	}
	for _, x := range xs {
		if x.Fingerprint != fingerprint {
			continue
		}
		if x.State != StateFiring && x.State != StateResolving {
			return apierr.Conflict("not_firing", "only a firing alert can be acknowledged", "")
		}
		x.Ack = &Ack{By: p.UserID, At: s.o.Now().UTC(), Note: note}
		return mapErr(s.auditThen(ctx, audit.Entry{Action: "alerting.alert.ack", Target: "rule/" + ruleID, Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"fingerprint": fingerprint}}, func() error {
			tx, err := s.db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if err := putInstance(ctx, tx, p.TenantID, x, s.o.Now()); err != nil {
				return err
			}
			return tx.Commit()
		}), "rule")
	}
	return apierr.NotFound("no such alert", "It may have resolved and been removed.")
}

// ---- the evaluator's interface (X34.2e) ----

// Obs is what one evaluation round saw of one series.
type Obs struct {
	Kind   ObsKind
	Value  float64
	Labels map[string]string
}

// Change is one state change of one instance, for the router (notify) to act on. Rule is the approved version that was evaluated.
type Change struct {
	EventID    string
	Rule       Rule
	Instance   Instance
	Transition Transition
	Value      float64
	// Silenced lists the silences that muted the notification of this change (the change itself and the history are not affected).
	Silenced []string
}

// ErrNotRunning says the rule has no approved version to run (never approved, a draft, or its group is gone).
var ErrNotRunning = errors.New("alerting: the rule has no approved version to evaluate")

// Approved returns the version of a rule that runs, and whether it is currently running: an approved version keeps running while a newer
// one waits for review (decision 10); a draft or a never approved rule does not run; a paused rule does not.
func (s *Service) Approved(ctx context.Context, tn, ruleID string) (Rule, bool, error) {
	row, err := s.db.rule(ctx, tn, ruleID)
	if err != nil {
		return Rule{}, false, err
	}
	if row.Approved == nil || row.State == "draft" || row.State == "paused" || row.State == "denied" {
		return Rule{}, false, nil
	}
	// a paused group does not evaluate until its pause ends (the sweep then makes it active again; until then the end time decides)
	if g, err := s.db.group(ctx, tn, row.Body.Group); err == nil && g.State == "paused" && s.o.Now().Before(g.PausedUntil) {
		return Rule{}, false, nil
	}
	a := *row.Approved
	a.State, a.Version = row.State, row.Body.Version
	return a, true, nil
}

// Observe applies one evaluation round of a rule. obs holds the series seen; an empty list means the rule had no data. An instance that is
// not in obs is read as no data for it. More series than the limit is one error state for the rule, never a silent truncation (ALR-S6). It
// returns the changes that happened; each is already a row of the history.
func (s *Service) Observe(ctx context.Context, tn, ruleID, evalID string, obs []Obs, now time.Time) ([]Change, error) {
	// CH-A4: two rounds of one rule (a run that outlives the next occurrence) are applied one after the other, so the second reads the state the
	// first wrote and a change is made, recorded and told once
	mu := s.ruleLock(tn, ruleID)
	mu.Lock()
	defer mu.Unlock()
	rule, running, err := s.Approved(ctx, tn, ruleID)
	if err != nil {
		return nil, err
	}
	if !running {
		return nil, ErrNotRunning
	}
	lim := s.limits(ctx, tn)
	if len(obs) > lim.MaxSeries {
		obs = []Obs{{Kind: ObsError}}
	}
	if len(obs) == 0 {
		obs = []Obs{{Kind: ObsNoData}}
	}
	existing, err := s.db.instances(ctx, tn, ruleID)
	if err != nil {
		return nil, err
	}
	byFP := map[string]Instance{}
	for _, x := range existing {
		byFP[x.Fingerprint] = x
	}
	type item struct {
		fp  string
		obs Obs
	}
	var items []item
	seen := map[string]bool{}
	for _, o := range obs {
		fp := Fingerprint(o.Labels)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		items = append(items, item{fp, o})
	}
	// R90-02: an unknown is not no data. When this round failed (a query error, a denial, a limit) the series that are not in it are left exactly as
	// they are: only a round that succeeded and returned no row for a series counts as no data for it. The failure itself is the rule's error instance.
	errRound := false
	for _, o := range obs {
		errRound = errRound || o.Kind == ObsError
	}
	if !errRound {
		for fp, x := range byFP { // series that vanished
			if seen[fp] {
				continue
			}
			kind := ObsNoData
			if len(x.Labels) == 0 && x.State == StateError { // the rule's own error instance: this round worked, so the failure is over
				kind = ObsOK
			}
			items = append(items, item{fp, Obs{Kind: kind, Labels: x.Labels}})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].fp < items[j].fp })
	// silences are looked up before the transaction opens (the database has one connection): a dry pass finds which changes would notify
	silencedBy := map[string][]string{}
	for _, it := range items {
		in, ok := byFP[it.fp]
		if !ok {
			in = Instance{Rule: ruleID, Fingerprint: it.fp, Labels: it.obs.Labels, State: StateNormal, Since: now}
		}
		if out, tr := Step(in, rule, it.obs.Kind, now, lim.NoDataRounds); tr != nil && tr.Notify {
			merged := map[string]string{}
			for k, v := range out.Labels {
				merged[k] = v
			}
			silencedBy[it.fp+"|"+string(tr.To)] = s.Suppression(ctx, tn, ruleID, merged)
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var changes []Change
	for _, it := range items {
		in, ok := byFP[it.fp]
		if !ok {
			lb := it.obs.Labels
			if lb == nil {
				lb = map[string]string{}
			}
			in = Instance{Rule: ruleID, Fingerprint: it.fp, Labels: lb, State: StateNormal, Since: now}
		}
		out, tr := Step(in, rule, it.obs.Kind, now, lim.NoDataRounds)
		if err := putInstance(ctx, tx, tn, out, now); err != nil {
			return nil, err
		}
		if tr == nil {
			continue
		}
		class := map[ObsKind]string{ObsOK: "ok", ObsBreach: "breach", ObsNoData: "nodata", ObsError: "error"}[it.obs.Kind]
		silenced := silencedBy[it.fp+"|"+string(tr.To)]
		ev := Event{ID: newID("ae_"), Rule: ruleID, RuleVersion: rule.Version, Fingerprint: it.fp, From: tr.From, To: tr.To, At: now, ValueClass: class, EvalID: evalID, SilenceIDs: silenced}
		if _, err := appendEvent(ctx, tx, tn, ev, it.obs.Value, out.Labels); err != nil {
			return nil, err
		}
		// X34.2e-2: the notice is written in the same transaction as the history row, so a crash after the commit cannot lose it; the
		// evaluator sends from this table (outbox.go)
		if tr.Notify && len(silenced) == 0 && s.o.Notify != nil {
			if err := putOutbox(ctx, tx, tn, ev.ID, rule, tr.To, out.Labels, it.obs.Value, now); err != nil {
				return nil, err
			}
		}
		changes = append(changes, Change{EventID: ev.ID, Rule: rule, Instance: out, Transition: *tr, Value: it.obs.Value, Silenced: silenced})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, c := range changes { // transitions of critical alerts are audited; the rest are in the history only (ALERTING 11)
		if c.Rule.Severity == "critical" {
			s.auditSystem(tn, "alerting.state", "rule/"+ruleID, "ok", map[string]any{"from": c.Transition.From, "to": c.Transition.To, "event": c.EventID})
		}
	}
	return changes, nil
}

// SweepAll sweeps every tenant that has alerting data.
func (s *Service) SweepAll(ctx context.Context) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT tenant FROM al_group`)
	if err != nil {
		return
	}
	var tns []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil {
			tns = append(tns, t)
		}
	}
	rows.Close()
	for _, t := range tns {
		if err := s.Sweep(ctx, t); err != nil {
			s.o.Log.Warn("alerting: sweep failed")
		}
	}
}

// Sweep applies the retention of the history (C25) and drops instances that were gone for a day.
func (s *Service) Sweep(ctx context.Context, tn string) error {
	days := LevelLimitsFor(s.level(ctx, tn)).HistoryDays
	if s.o.HistoryDays != nil {
		if d := s.o.HistoryDays(ctx, tn); d > 0 && d < days {
			days = d
		}
	}
	now := s.o.Now().UTC()
	s.sweepSilences(ctx, tn, now)
	s.resumeEndedPauses(ctx, tn, now)
	return s.db.sweep(ctx, tn, now, days)
}

// VerifyHistory recomputes the hash chain of the tenant's history and returns the sequence number of the first row that does not match
// (0: intact).
func (s *Service) VerifyHistory(ctx context.Context, tn string) (int64, error) {
	return s.db.verifyChain(ctx, tn)
}
