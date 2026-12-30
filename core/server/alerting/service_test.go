package alerting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/tenant"
)

type recAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	fail bool
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("down")
	}
	a.rows = append(a.rows, e)
	return nil
}
func (a *recAudit) all() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, _ := json.Marshal(a.rows)
	return string(b)
}
func (a *recAudit) count(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return n
}

type env struct {
	t     *testing.T
	svc   *Service
	aud   *recAudit
	now   time.Time
	level string
	lim   *Limits
	w     *T.World
	// X34.2d-2: step up confirmation, the people a silence is re-checked against, and the channels a policy may name
	stepUp   bool
	people   map[string]tenant.Principal
	channels map[string][]string // channel id -> allowed recipients (a channel that is not here does not exist)
}

// know registers a person so that silences and the like can be re-checked against their current rights.
func (e *env) know(p tenant.Principal) { e.people[p.TenantID+"/"+p.UserID] = p }

type envPeople struct{ e *env }

func (r envPeople) Resolve(_ context.Context, tn, id string) (tenant.Principal, bool, error) {
	p, ok := r.e.people[tn+"/"+id]
	return p, ok, nil
}

func (e *env) clock() time.Time { return e.now }

func editor(tn, id string, ds ...string) tenant.Principal {
	p := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"editor"}, Scopes: []string{"read", "write", "query"}}
	if len(ds) > 0 {
		p.Datasources = ds
	}
	return p
}
func adminP(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"admin"}, Scopes: []string{"read", "write", "query", "admin"}}
}
func viewer(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"viewer"}, Scopes: []string{"read"}}
}
func as(p tenant.Principal) context.Context { return tenant.WithPrincipal(context.Background(), p) }
func code(err error) string {
	if err == nil {
		return ""
	}
	return apierr.From(err).Code
}

func newEnv(t *testing.T) *env {
	t.Helper()
	var types []authz.TypeDef
	for _, d := range authz.CoreTypes() {
		if d.Name == authz.AlertRuleType || d.Name == authz.AlertGroupType || d.Name == authz.AlertSilenceType || d.Name == authz.AlertPolicyType || d.Name == authz.ChannelType || d.Name == authz.JobType {
			types = append(types, d)
		}
	}
	w := T.NewWorld(t, types...)
	e := &env{t: t, w: w, aud: &recAudit{}, people: map[string]tenant.Principal{}, channels: map[string][]string{}, now: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), level: "open"}
	for _, tn := range []string{"A", "B"} {
		for _, u := range []string{"alice", "ed", "ann", "vic", "dan"} {
			w.Person(tn, u, nil)
		}
	}
	svc, err := Open(t.TempDir(), Options{Authz: w.Eng, Audit: e.aud, Now: e.clock,
		Level:      func(context.Context, string) string { return e.level },
		StepUp:     func(context.Context, tenant.Principal) bool { return e.stepUp },
		Principals: envPeople{e},
		ChannelCheck: func(_ context.Context, _ string, id string, recipients []string) error {
			allowed, ok := e.channels[id]
			if !ok {
				return errors.New("no such channel")
			}
			for _, r := range recipients {
				found := false
				for _, a := range allowed {
					found = found || a == r
				}
				if !found {
					return errors.New("recipient not on the allowlist")
				}
			}
			return nil
		},
		Labels: func(context.Context, string) LabelRegistry {
			return LabelRegistry{{Key: "team", Enum: []string{"core", "web"}}, {Key: "env", Enum: []string{"prod", "dev"}}}
		},
		Limits: func(context.Context, string) Limits {
			if e.lim != nil {
				return *e.lim
			}
			return DefaultLimits()
		},
		IdentityOK: func(_ context.Context, _ tenant.Principal, id string) error {
			if id == "" || strings.HasPrefix(id, "bad") {
				return apierr.Forbidden("identity_not_usable", "no", "")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	e.svc = svc
	return e
}

func query(ds string) Expr {
	return Expr{Kind: ExprQuery, Datasource: ds, Query: "sum(rate(http_requests_total[5m]))"}
}

func (e *env) group(p tenant.Principal, name string) *GroupView {
	e.t.Helper()
	g, err := e.svc.CreateGroup(as(p), GroupRequest{Name: name, Interval: Duration(time.Minute), Identity: "si_alert"})
	if err != nil {
		e.t.Fatalf("group: %v", err)
	}
	return g
}

func (e *env) rule(p tenant.Principal, g *GroupView, name, ds string) *RuleView {
	e.t.Helper()
	r, err := e.svc.CreateRule(as(p), RuleRequest{Group: g.ID, Name: name, Expr: query(ds), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}})
	if err != nil {
		e.t.Fatalf("rule: %v", err)
	}
	return r
}

func (e *env) approve(p tenant.Principal, g *GroupView) *GroupView {
	e.t.Helper()
	cur, err := e.svc.GetGroup(as(p), g.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	a, err := e.svc.ApproveGroup(as(p), g.ID, cur.Hash, false)
	if err != nil {
		e.t.Fatalf("approve: %v", err)
	}
	return a
}

func TestRuleLifecycleAndApprovalKeepsTheOldVersionRunning(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	if g.State != "pending_review" {
		t.Fatalf("a new group waits for approval: %s", g.State)
	}
	r := e.rule(ed, g, "High latency", "prom")
	if r.State != "pending_review" || r.Approved {
		t.Fatalf("a new rule waits for approval: %+v", r)
	}
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); running {
		t.Fatal("an unapproved rule must not run")
	}
	// the approver needs session, write, use on the identity and the query right
	if _, err := e.svc.ApproveGroup(as(tenant.Principal{AuthMethod: tenant.AuthToken, TenantID: "A", UserID: "ed", Scopes: []string{"read", "write", "query"}}), g.ID, g.Hash, false); code(err) != "session_required" {
		t.Fatalf("token approve: %v", err)
	}
	if _, err := e.svc.ApproveGroup(as(ed), g.ID, "stale", false); code(err) != "hash_mismatch" {
		t.Fatalf("stale hash: %v", err)
	}
	if _, err := e.svc.ApproveGroup(as(editor("A", "ann", "other")), g.ID, g.Hash, false); err == nil {
		t.Fatal("an approver without query on the data source must be refused")
	}
	a := e.approve(ed, g)
	if a.State != "active" || a.ApprovedHash != a.Hash {
		t.Fatalf("%+v", a)
	}
	got, _ := e.svc.GetRule(as(ed), r.ID)
	if got.State != "active" || !got.Approved {
		t.Fatalf("%+v", got)
	}
	// tuning takes effect at once and stays active (ALR-S3)
	sev, thr := "warning", Condition{Op: "gt", Value: 9, Reduce: "last"}
	u, err := e.svc.UpdateRule(as(ed), r.ID, RuleUpdate{Severity: &sev, Condition: &thr})
	if err != nil || u.State != "active" {
		t.Fatalf("tuning: %+v %v", u, err)
	}
	ap, running, _ := e.svc.Approved(context.Background(), "A", r.ID)
	if !running || ap.Condition.Value != 9 || ap.Severity != "warning" {
		t.Fatalf("the tuned version runs: %+v", ap)
	}
	// a changed query waits; the approved one keeps evaluating
	ex := query("prom")
	ex.Query = "sum(rate(other[5m]))"
	u, err = e.svc.UpdateRule(as(ed), r.ID, RuleUpdate{Expr: &ex})
	if err != nil || u.State != "pending_review" {
		t.Fatalf("a changed query needs approval: %+v %v", u, err)
	}
	ap, running, _ = e.svc.Approved(context.Background(), "A", r.ID)
	if !running || ap.Expr.Query != "sum(rate(http_requests_total[5m]))" {
		t.Fatalf("the old approved version must keep evaluating: %+v", ap)
	}
	// reverting to the approved query needs no approval
	back := query("prom")
	if u, err = e.svc.UpdateRule(as(ed), r.ID, RuleUpdate{Expr: &back}); err != nil || u.State != "active" {
		t.Fatalf("revert: %+v %v", u, err)
	}
	// a group whose identity changes waits too, and the approved identity keeps running
	nid := "si_other"
	gv, err := e.svc.UpdateGroup(as(ed), g.ID, GroupUpdate{Identity: &nid})
	if err != nil || gv.State != "pending_review" || gv.Approved == nil || gv.Approved.Identity != "si_alert" {
		t.Fatalf("%+v %v", gv, err)
	}
	bad := "bad-id"
	if _, err := e.svc.UpdateGroup(as(ed), g.ID, GroupUpdate{Identity: &bad}); code(err) != "identity_not_usable" {
		t.Fatalf("identity check: %v", err)
	}
	// pause and resume the rule
	paused := "paused"
	if u, err = e.svc.UpdateRule(as(ed), r.ID, RuleUpdate{State: &paused}); err != nil || u.State != "paused" {
		t.Fatalf("%+v %v", u, err)
	}
	if _, running, _ := e.svc.Approved(context.Background(), "A", r.ID); running {
		t.Fatal("a paused rule does not run")
	}
	if e.aud.count("alerting.group.approve") != 1 || e.aud.count("alerting.rule.update") < 3 {
		t.Errorf("audit rows: %s", e.aud.all())
	}
	// draft rules run nothing and are not approved
	d, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "Draft", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}, Draft: true})
	if err != nil || d.State != "draft" {
		t.Fatalf("%+v %v", d, err)
	}
	e.approve(ed, g)
	if _, running, _ := e.svc.Approved(context.Background(), "A", d.ID); running {
		t.Fatal("a draft must not run after an approval of its group")
	}
}

// ALR-S1: a viewer cannot make a rule notify anyone, and labels outside the registry are refused.
func TestRulesCarryNoRecipientsAndLabelsComeFromTheRegistry(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	if _, err := e.svc.CreateRule(as(viewer("A", "vic")), RuleRequest{Group: g.ID, Name: "rule x", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}); err == nil {
		t.Fatal("a viewer created a rule")
	}
	bad := map[string]string{"team": "attacker-room"}
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "rule x", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}, Labels: bad}); code(err) != "validation_failed" && apierr.From(err).Status != 422 {
		t.Fatalf("label value outside the registry: %v", err)
	}
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "rule x", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}, Labels: map[string]string{"severity": "page"}}); err == nil {
		t.Fatal("a label key outside the registry")
	}
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "Page https://evil.example now", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}); err == nil {
		t.Fatal("a rule name with a URL")
	}
	// the request type has no recipient, channel or URL field at all
	b, _ := json.Marshal(RuleRequest{})
	for _, f := range []string{"recipient", "channel", "url", "receiver", "email"} {
		if strings.Contains(strings.ToLower(string(b)), f) {
			t.Errorf("the rule request has a %q field", f)
		}
	}
	// writing a rule needs query on the data source now (R72-05)
	if _, err := e.svc.CreateRule(as(editor("A", "ed", "loki")), RuleRequest{Group: g.ID, Name: "rule x", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}); code(err) != "datasource_not_held" {
		t.Fatalf("no query right: %v", err)
	}
}

func TestLimitsRulesPerGroupAndTenant(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	e.lim = &Limits{MaxRules: 3, MaxGroupRules: 2, MaxSeries: 1000, NoDataRounds: 3}
	g := e.group(ed, "group one")
	e.rule(ed, g, "rule one", "prom")
	e.rule(ed, g, "rule two", "prom")
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g.ID, Name: "rule three", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}); code(err) != "limit_exceeded" {
		t.Fatalf("rules per group: %v", err)
	}
	g2 := e.group(ed, "group two")
	e.rule(ed, g2, "rule three", "prom")
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g2.ID, Name: "rule four", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 1, Reduce: "last"}}); code(err) != "limit_exceeded" {
		t.Fatalf("rules per tenant: %v", err)
	}
}

func (e *env) running(ed tenant.Principal, name string) (*GroupView, *RuleView) {
	g := e.group(ed, name)
	r := e.rule(ed, g, "Latency "+name, "prom")
	e.approve(ed, g)
	return g, r
}

// ALR-U / history: observations produce instances, transitions and a chained history; values and labels are masked for a reader without query.
func TestObserveWritesHistoryAndMasksValues(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	_, r := e.running(ed, "api")
	ctx := context.Background()
	lb := map[string]string{"team": "core", "env": "prod"}
	ch, err := e.svc.Observe(ctx, "A", r.ID, "ev1", []Obs{{Kind: ObsBreach, Value: 42.5, Labels: lb}}, e.now)
	if err != nil || len(ch) != 1 || ch[0].Transition.To != StateFiring || !ch[0].Transition.Notify {
		t.Fatalf("%+v %v", ch, err)
	}
	// the same state again is no change and no row
	if ch, _ = e.svc.Observe(ctx, "A", r.ID, "ev2", []Obs{{Kind: ObsBreach, Value: 43, Labels: lb}}, e.now.Add(time.Minute)); len(ch) != 0 {
		t.Fatalf("%+v", ch)
	}
	if ch, _ = e.svc.Observe(ctx, "A", r.ID, "ev3", []Obs{{Kind: ObsOK, Value: 1, Labels: lb}}, e.now.Add(2*time.Minute)); len(ch) != 1 || ch[0].Transition.To != StateResolved {
		t.Fatalf("%+v", ch)
	}
	// the owner with query sees values; a reader without query sees the timeline and a mask (ALR-S5)
	h, err := e.svc.History(as(ed), r.ID, 10)
	if err != nil || len(h) != 2 || h[0].Sample == nil || h[1].Sample == nil || h[1].Sample.Value != 42.5 || h[1].Sample.Labels["team"] != "core" {
		t.Fatalf("%+v %v", h, err)
	}
	// the chain is intact and a deleted row is detected
	if bad, err := e.svc.VerifyHistory(ctx, "A"); err != nil || bad != 0 {
		t.Fatalf("chain %d %v", bad, err)
	}
	if _, err := e.svc.db.Exec(`UPDATE al_event SET to_state='normal' WHERE id=(SELECT id FROM al_event LIMIT 1)`); err == nil {
		t.Fatal("history must be insert only")
	}
	if _, err := e.svc.db.Exec(`DELETE FROM al_event WHERE seq=(SELECT MIN(seq)+1 FROM al_event)`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.db.Exec(`INSERT INTO al_event (id,tenant,rule,rule_version,fp,from_state,to_state,at,value_class,value_hash,labels_hash,eval_id,prev_hash,hash) VALUES ('x','A','r',1,'f','a','b',1,'','','','','p','h')`); err != nil {
		t.Fatal(err)
	}
	if bad, _ := e.svc.VerifyHistory(ctx, "A"); bad == 0 {
		t.Fatal("a forged row must break the chain")
	}
	// audit rows hold no values and no label values (ALR-S8 style)
	if a := e.aud.all(); strings.Contains(a, "42.5") || strings.Contains(a, `"prod"`) {
		t.Errorf("a value or a label value reached the audit log: %s", a)
	}
	if e.aud.count("alerting.state") != 2 {
		t.Errorf("critical transitions are audited: %d", e.aud.count("alerting.state"))
	}
}

func TestHistoryMaskedWithoutQueryRight(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	_, r := e.running(ed, "api")
	lb := map[string]string{"team": "core"}
	_, _ = e.svc.Observe(context.Background(), "A", r.ID, "ev1", []Obs{{Kind: ObsBreach, Value: 9, Labels: lb}}, e.now)
	// read access without query on the data source: the owner shares the rule with alice, who has no query scope
	if err := e.w.Share(authz.FromTenant(ed), authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: r.ID}, authz.KindUser, "alice", authz.Read); err != nil {
		t.Fatal(err)
	}
	reader := viewer("A", "alice")
	h, err := e.svc.History(as(reader), r.ID, 10)
	if err != nil || len(h) != 1 {
		t.Fatalf("%+v %v", h, err)
	}
	if h[0].Sample != nil || !h[0].Masked {
		t.Fatalf("the value must be masked: %+v", h[0])
	}
	xs, err := e.svc.Instances(as(reader), r.ID)
	if err != nil || len(xs) != 1 || xs[0].Labels != nil || !xs[0].Masked {
		t.Fatalf("label values are masked too: %+v %v", xs, err)
	}
	if xs, _ = e.svc.Instances(as(ed), r.ID); xs[0].Labels["team"] != "core" {
		t.Fatalf("the owner sees labels: %+v", xs)
	}
}

// ALR-S6: more series than the limit is an error state, not a truncation; no data and vanished series follow the state machine.
func TestTooManySeriesIsAnErrorNotATruncation(t *testing.T) {
	e := newEnv(t)
	e.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 3, NoDataRounds: 2}
	ed := editor("A", "ed", "prom")
	_, r := e.running(ed, "api")
	ctx := context.Background()
	var obs []Obs
	for i := 0; i < 4; i++ {
		obs = append(obs, Obs{Kind: ObsBreach, Value: 1, Labels: map[string]string{"env": fmt.Sprint("e", i)}})
	}
	ch, err := e.svc.Observe(ctx, "A", r.ID, "ev1", obs, e.now)
	if err != nil || len(ch) != 1 || ch[0].Transition.To != StateError {
		t.Fatalf("%+v %v", ch, err)
	}
	if xs, _ := e.svc.db.instances(ctx, "A", r.ID); len(xs) != 1 {
		t.Fatalf("no instance may be created from a cut list: %d", len(xs))
	}
	// R91-03: the first successful empty round ends the error (resolved); no data then needs the configured rounds
	ch, _ = e.svc.Observe(ctx, "A", r.ID, "ev2", nil, e.now.Add(time.Minute))
	if len(ch) != 1 || ch[0].Transition.To != StateResolved {
		t.Fatalf("an empty round after an error resolves it: %+v", ch)
	}
	_, _ = e.svc.Observe(ctx, "A", r.ID, "ev3", nil, e.now.Add(2*time.Minute))
	ch, _ = e.svc.Observe(ctx, "A", r.ID, "ev3b", nil, e.now.Add(150*time.Second))
	if len(ch) != 1 || ch[0].Transition.To != StateNoData {
		t.Fatalf("%+v", ch)
	}
	if _, err := e.svc.Observe(ctx, "A", "nope", "ev", nil, e.now); !errors.Is(err, errNotFound) {
		t.Fatalf("%v", err)
	}
}

// ALR-S7: tenants never see each other's rules, groups, states or history; a foreign id answers exactly like an unknown one.
func TestTenantIsolation(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g, r := e.running(ed, "api")
	_, _ = e.svc.Observe(context.Background(), "A", r.ID, "ev1", []Obs{{Kind: ObsBreach, Value: 1, Labels: map[string]string{"team": "core"}}}, e.now)
	b := adminP("B", "dan")
	for name, f := range map[string]func(string) error{
		"get rule":      func(id string) error { _, err := e.svc.GetRule(as(b), id); return err },
		"get group":     func(id string) error { _, err := e.svc.GetGroup(as(b), id); return err },
		"instances":     func(id string) error { _, err := e.svc.Instances(as(b), id); return err },
		"history":       func(id string) error { _, err := e.svc.History(as(b), id, 10); return err },
		"delete rule":   func(id string) error { return e.svc.DeleteRule(as(b), id) },
		"ack":           func(id string) error { return e.svc.Ack(as(b), id, "x", "") },
		"approve group": func(id string) error { _, err := e.svc.ApproveGroup(as(b), id, "h", false); return err },
	} {
		real, fake := g.ID, "ag_doesnotexist"
		if strings.HasPrefix(name, "get rule") || name == "instances" || name == "history" || name == "delete rule" || name == "ack" {
			real, fake = r.ID, "ar_doesnotexist"
		}
		e1, e2 := f(real), f(fake)
		if e1 == nil || e2 == nil || apierr.From(e1).Status != apierr.From(e2).Status || code(e1) != code(e2) {
			t.Errorf("%s: foreign %v, unknown %v", name, e1, e2)
		}
	}
	if gs, _ := e.svc.ListGroups(as(b)); len(gs) != 0 {
		t.Errorf("B lists A's groups: %+v", gs)
	}
	if rs, _ := e.svc.ListRules(as(b), ""); len(rs) != 0 {
		t.Errorf("B lists A's rules: %+v", rs)
	}
}

func TestAckNeedsWriteAndOnlyAFiringAlert(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	_, r := e.running(ed, "api")
	lb := map[string]string{"team": "core"}
	fp := Fingerprint(lb)
	_, _ = e.svc.Observe(context.Background(), "A", r.ID, "ev1", []Obs{{Kind: ObsOK, Labels: lb}}, e.now)
	if err := e.svc.Ack(as(ed), r.ID, fp, "x"); code(err) != "not_firing" {
		t.Fatalf("%v", err)
	}
	_, _ = e.svc.Observe(context.Background(), "A", r.ID, "ev2", []Obs{{Kind: ObsBreach, Value: 1, Labels: lb}}, e.now.Add(time.Minute))
	if err := e.svc.Ack(as(viewer("A", "vic")), r.ID, fp, "x"); err == nil {
		t.Fatal("a viewer acknowledged")
	}
	if err := e.svc.Ack(as(ed), r.ID, fp, "looking"); err != nil {
		t.Fatal(err)
	}
	xs, _ := e.svc.Instances(as(ed), r.ID)
	if xs[0].Ack == nil || xs[0].Ack.By != "ed" || xs[0].State != StateFiring {
		t.Fatalf("an acknowledgement is a flag, not a state: %+v", xs)
	}
	// resolved clears it
	_, _ = e.svc.Observe(context.Background(), "A", r.ID, "ev3", []Obs{{Kind: ObsOK, Labels: lb}}, e.now.Add(2*time.Minute))
	if xs, _ = e.svc.Instances(as(ed), r.ID); xs[0].Ack != nil {
		t.Fatalf("%+v", xs)
	}
}

func TestRetentionSweepAndDeleteGroup(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	g, r := e.running(ed, "api")
	ctx := context.Background()
	_, _ = e.svc.Observe(ctx, "A", r.ID, "ev1", []Obs{{Kind: ObsBreach, Value: 1, Labels: map[string]string{"team": "core"}}}, e.now)
	e.now = e.now.Add(100 * 24 * time.Hour) // past 90 days
	if err := e.svc.Sweep(ctx, "A"); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM al_event`).Scan(&n)
	if n != 0 {
		t.Fatalf("events after retention: %d", n)
	}
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM al_sample`).Scan(&n)
	if n != 0 {
		t.Fatalf("samples after retention: %d", n)
	}
	if err := e.svc.DeleteGroup(as(ed), g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetRule(as(ed), r.ID); apierr.From(err).Status != 404 {
		t.Fatalf("%v", err)
	}
	// an audit outage refuses definition changes
	e.aud.fail = true
	if _, err := e.svc.CreateGroup(as(ed), GroupRequest{Name: "other", Interval: Duration(time.Minute), Identity: "si_alert"}); code(err) != "audit_unavailable" {
		t.Fatalf("%v", err)
	}
}

// R102-01: one read lists every firing instance the caller may read; a short limit says it is truncated; other tenants see nothing.
func TestFiringInstancesInOneRead(t *testing.T) {
	e := newEnv(t)
	ed := editor("A", "ed", "prom")
	_, r1 := e.running(ed, "api")
	_, r2 := e.running(ed, "web")
	ctx := context.Background()
	for i, id := range []string{r1.ID, r2.ID} {
		_, _ = e.svc.Observe(ctx, "A", id, "ev"+string(rune('a'+i)), []Obs{{Kind: ObsBreach, Value: 1, Labels: map[string]string{"team": "core"}}}, e.now)
	}
	_, _ = e.svc.Observe(ctx, "A", r2.ID, "evz", []Obs{{Kind: ObsOK, Labels: map[string]string{"team": "other"}}}, e.now)
	for _, id := range []string{r1.ID, r2.ID} {
		if err := e.w.Share(authz.FromTenant(ed), authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: id}, authz.KindUser, "alice", authz.Read); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.FiringInstances(as(viewer("A", "alice")), 0)
	if err != nil || len(got.Items) != 2 || got.Truncated {
		t.Fatalf("%+v %v", got, err)
	}
	for _, it := range got.Items {
		if it.State != StateFiring {
			t.Fatalf("only firing: %+v", it)
		}
	}
	if got, err = e.svc.FiringInstances(as(viewer("A", "alice")), 1); err != nil || len(got.Items) != 1 || !got.Truncated {
		t.Fatalf("a short limit must say truncated: %+v %v", got, err)
	}
	if got, err = e.svc.FiringInstances(as(viewer("B", "dan")), 0); err != nil || len(got.Items) != 0 || got.Truncated {
		t.Fatalf("another tenant sees nothing: %+v %v", got, err)
	}
	if _, err = e.svc.FiringInstances(context.Background(), 0); err == nil {
		t.Fatal("no caller, no answer")
	}
}
