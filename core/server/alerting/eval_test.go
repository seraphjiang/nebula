package alerting

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/tenant"
)

type fakeNotify struct {
	mu      sync.Mutex
	sent    []notify.SendRequest
	signals []string
	refuse  bool
}

func (f *fakeNotify) SendCore(_ context.Context, _, _ string, req notify.SendRequest) (*notify.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse {
		return &notify.SendResult{Status: "refused", Reason: notify.RefPolicy}, nil
	}
	f.sent = append(f.sent, req)
	return &notify.SendResult{Status: "queued"}, nil
}
func (f *fakeNotify) Signal(_ context.Context, _, name, _ string, _ map[string]any, _ string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, name)
	return 1
}
func (f *fakeNotify) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.sent) }

// evalEnv is an env whose queries answer from a table, with a fake notifier.
type evalEnv struct {
	*env
	ed    tenant.Principal
	nf    *fakeNotify
	mu    sync.Mutex
	runs  []QueryRequest
	reply map[string]func(ctx context.Context) ([]connector.Frame, error)
}

func newEvalEnv(t *testing.T) *evalEnv {
	e := newEnv(t)
	ee := &evalEnv{env: e, ed: editor("A", "ed", "prom"), nf: &fakeNotify{}, reply: map[string]func(context.Context) ([]connector.Frame, error){}}
	e.know(ee.ed)
	e.svc.o.Notify = ee.nf
	e.svc.o.Query = func(ctx context.Context, q QueryRequest) ([]connector.Frame, error) {
		ee.mu.Lock()
		ee.runs = append(ee.runs, q)
		f := ee.reply[q.Text]
		ee.mu.Unlock()
		if f == nil {
			return nil, errors.New("no such query")
		}
		return f(ctx)
	}
	return ee
}

func (ee *evalEnv) executions() int { ee.mu.Lock(); defer ee.mu.Unlock(); return len(ee.runs) }

func vec(v float64, lb map[string]string) []connector.Frame {
	return []connector.Frame{{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber, Labels: lb}},
		Values: [][]any{{"2026-12-28T09:59:00Z"}, {v}}}}
}
func (ee *evalEnv) answer(text string, fr []connector.Frame, err error) {
	ee.mu.Lock()
	defer ee.mu.Unlock()
	ee.reply[text] = func(context.Context) ([]connector.Frame, error) { return fr, err }
}

func runP() tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthService, TenantID: "A", UserID: "si_alert", Scopes: []string{"read", "query"}, Datasources: []string{"prom"}}
}

// ruleQ creates a rule with its own query text in a group.
func (ee *evalEnv) ruleQ(g *GroupView, name, text string) *RuleView {
	ee.t.Helper()
	x := query("prom")
	x.Query = text
	r, err := ee.svc.CreateRule(as(ee.ed), RuleRequest{Group: g.ID, Name: name, Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}})
	if err != nil {
		ee.t.Fatal(err)
	}
	return r
}

func (ee *evalEnv) eval(g *GroupView) (GroupResult, error) {
	return ee.svc.EvaluateGroup(tenant.WithPrincipal(context.Background(), runP()), "A", g.ID, "", "si_alert", "run1")
}

func (ee *evalEnv) tick(d time.Duration) { ee.now = ee.now.Add(d) }

func (ee *evalEnv) policy() {
	ad := adminP("A", "alice")
	ch := ee.channel(ad, "nc_aaaaaaaaaaaaaaaaaaaaaaaaaa", "ops@example.com")
	if _, err := ee.svc.PutPolicy(as(ad), twoReceivers(ch), false); err != nil {
		ee.t.Fatal(err)
	}
}

// ALR-S2: a breach fires, is routed by the policy with the closed template, is sent once, and resolves with the resolved template.
func TestEvaluateFiresRoutesAndResolves(t *testing.T) {
	ee := newEvalEnv(t)
	ee.policy()
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, map[string]string{"team": "web", "host": "h1"}), nil)
	res, err := ee.eval(g)
	if err != nil || res.Changes != 1 || res.Notified != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if ee.nf.n() != 1 {
		t.Fatalf("%+v", ee.nf.sent)
	}
	s := ee.nf.sent[0]
	if s.Template != "alert.group" || s.Target.Receiver != "oncall" || s.Vars["state"] != "firing" || s.Vars["rule"] != "Latency q1" && s.Vars["rule"] != "Latency" || !strings.HasPrefix(s.Vars["link"].(string), "/alerting") || s.Vars["severity"] != "critical" {
		t.Fatalf("%+v", s)
	}
	if s.Target.Channel != "" || len(s.Target.Recipients) != 0 {
		t.Fatalf("the evaluator names a receiver, never a channel or a recipient: %+v", s.Target)
	}
	// rule labels beat series labels: the data cannot choose the routing labels
	xs, _ := ee.svc.db.instances(context.Background(), "A", ruleOf(t, ee, g))
	if len(xs) != 1 || xs[0].Labels["team"] != "core" || xs[0].Labels["host"] != "h1" {
		t.Fatalf("%+v", xs)
	}
	// the same state again sends nothing
	ee.tick(time.Minute)
	if res, _ = ee.eval(g); res.Changes != 0 || ee.nf.n() != 1 {
		t.Fatalf("%+v", res)
	}
	// back to normal
	ee.answer("q1", vec(1, map[string]string{"team": "web", "host": "h1"}), nil)
	ee.tick(time.Minute)
	if res, _ = ee.eval(g); res.Changes != 1 || ee.nf.n() != 2 || ee.nf.sent[1].Template != "alert.resolved" {
		t.Fatalf("%+v %+v", res, ee.nf.sent)
	}
	if n := ee.nf.sent[1].IdempotencyKey; n == ee.nf.sent[0].IdempotencyKey || n == "" {
		t.Fatal("idempotency keys differ per event")
	}
	if bad, _ := ee.svc.VerifyHistory(context.Background(), "A"); bad != 0 {
		t.Fatal("history chain")
	}
}

func ruleOf(t *testing.T, ee *evalEnv, g *GroupView) string {
	t.Helper()
	gv, err := ee.svc.GetGroup(as(ee.ed), g.ID)
	if err != nil || len(gv.Rules) == 0 {
		t.Fatal(err)
	}
	return gv.Rules[0]
}

// A silenced change is in the history and sends nothing; a refused send is audited, not lost silently.
func TestEvaluateSilencedAndRefusedSends(t *testing.T) {
	ee := newEvalEnv(t)
	ee.policy()
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	if _, err := ee.silence(ee.ed, 2, "maintenance", []Matcher{eq("team", "core")}, r.ID); err != nil {
		t.Fatal(err)
	}
	res, _ := ee.eval(g)
	if res.Changes != 1 || res.Silenced != 1 || ee.nf.n() != 0 {
		t.Fatalf("%+v", res)
	}
	// refused by the notification service
	ee.nf.refuse = true
	ee.answer("q1", vec(1, nil), nil)
	ee.tick(time.Minute)
	ee.eval(g)
	ee.answer("q1", vec(9, nil), nil)
	for _, s := range mustList(t, ee.env, ee.ed) {
		if err := ee.svc.ExpireSilence(as(ee.ed), s.ID); err != nil {
			t.Fatal(err)
		}
	}
	ee.tick(time.Minute)
	if res, _ = ee.eval(g); res.Notified != 0 || ee.aud.count("alerting.notify") != 1 {
		t.Fatalf("%+v %d", res, ee.aud.count("alerting.notify"))
	}
}

// R90-02 and the error path: a failing query is the rule's error state and does not clear the series that were firing; a result that was
// cut is an error, never evaluated; five failures in a row pause the rule with a notice.
func TestEvaluateErrorsKeepStateAndAutoPause(t *testing.T) {
	ee := newEvalEnv(t)
	ee.policy()
	ee.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 1000, GroupTimeout: 20 * time.Second, EvalBudgetPerMin: 600, ErrorPauseAfter: 3, NoDataRounds: 3}
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, map[string]string{"host": "h1"}), nil)
	ee.eval(g)
	ee.answer("q1", nil, errors.New("boom"))
	for i := 0; i < 2; i++ {
		ee.tick(time.Minute)
		res, _ := ee.eval(g)
		if res.Errors != 1 {
			t.Fatalf("%+v", res)
		}
	}
	xs, _ := ee.svc.db.instances(context.Background(), "A", r.ID)
	firing := 0
	for _, x := range xs {
		if x.State == StateFiring {
			firing++
		}
	}
	if firing != 1 {
		t.Fatalf("a failed round must leave the firing series alone: %+v", xs)
	}
	ee.tick(time.Minute)
	if res, _ := ee.eval(g); res.Paused != 1 {
		t.Fatalf("%+v", res)
	}
	got, _ := ee.svc.GetRule(as(ee.ed), r.ID)
	if got.State != "paused" || len(ee.nf.signals) == 0 || ee.nf.signals[len(ee.nf.signals)-1] != "alert_rule_paused:"+r.ID {
		t.Fatalf("%s %v", got.State, ee.nf.signals)
	}
	if res, _ := ee.eval(g); res.Rules != 0 {
		t.Fatalf("a paused rule is not evaluated: %+v", res)
	}
	// a cut result
	g2 := ee.group(ee.ed, "web")
	ee.ruleQ(g2, "Cut", "q2")
	ee.approve(ee.ed, g2)
	fr := vec(9, nil)
	fr[0].Meta.Truncated = true
	ee.answer("q2", fr, nil)
	if res, _ := ee.eval(g2); res.Errors != 1 {
		t.Fatalf("%+v", res)
	}
}

// ALR-S3 / S-095: a rule whose author lost the query right does not run, becomes an error, and the group waits for a person.
func TestEvaluateDeniesAnAuthorWhoLostTheRight(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	lost := ee.ed
	lost.Datasources = []string{"other"}
	ee.know(lost)
	res, err := ee.eval(g)
	if err != nil || res.Denied != 1 || ee.executions() != 0 {
		t.Fatalf("%+v %v runs=%d", res, err, ee.executions())
	}
	gv, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	if gv.State != "pending_review" || gv.Approved == nil {
		t.Fatalf("%+v", gv)
	}
	xs, _ := ee.svc.db.instances(context.Background(), "A", r.ID)
	if len(xs) != 1 || xs[0].State != StateError {
		t.Fatalf("%+v", xs)
	}
	// the person is gone altogether
	delete(ee.people, "A/ed")
	ee.tick(time.Minute)
	if res, _ = ee.eval(g); res.Denied != 1 || ee.executions() != 0 {
		t.Fatalf("%+v", res)
	}
	// the run principal only narrows: an identity without the data source cannot query it either
	ee.know(ee.ed)
	p := runP()
	p.Datasources = []string{"other"}
	if res, _ = ee.svc.EvaluateGroup(tenant.WithPrincipal(context.Background(), p), "A", g.ID, "", "si_alert", "r"); res.Denied != 1 || ee.executions() != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestEvaluateRefusesWhatIsNotBound(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ctx := tenant.WithPrincipal(context.Background(), runP())
	if res, err := ee.svc.EvaluateGroup(ctx, "A", g.ID, "", "si_alert", "r"); err != nil || res.Skipped != "not_approved" || ee.executions() != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	ee.approve(ee.ed, g)
	if _, err := ee.svc.EvaluateGroup(ctx, "A", g.ID, "", "si_other", "r"); !errors.Is(err, ErrIdentityMismatch) {
		t.Fatalf("%v", err)
	}
	if _, err := ee.svc.EvaluateGroup(context.Background(), "A", g.ID, "", "si_alert", "r"); !errors.Is(err, ErrNoRunPrincipal) {
		t.Fatalf("%v", err)
	}
	person := runP()
	person.AuthMethod = tenant.AuthSession
	if _, err := ee.svc.EvaluateGroup(tenant.WithPrincipal(context.Background(), person), "A", g.ID, "", "si_alert", "r"); !errors.Is(err, ErrNoRunPrincipal) {
		t.Fatalf("a person is not a run principal: %v", err)
	}
	other := runP()
	other.TenantID = "B"
	if _, err := ee.svc.EvaluateGroup(tenant.WithPrincipal(context.Background(), other), "A", g.ID, "", "si_alert", "r"); !errors.Is(err, ErrNoRunPrincipal) {
		t.Fatalf("another tenant's principal: %v", err)
	}
	if _, err := ee.svc.EvaluateGroup(ctx, "A", "nope", "", "si_alert", "r"); !errors.Is(err, ErrGroupGone) {
		t.Fatalf("%v", err)
	}
	if _, err := ee.svc.EvaluateGroup(ctx, "B", g.ID, "", "si_alert", "r"); err == nil {
		t.Fatal("the group of another tenant")
	}
	if _, err := ee.svc.PauseGroup(as(ee.ed), g.ID, "maintenance", ee.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if res, _ := ee.eval(g); res.Skipped != "paused" || ee.executions() != 0 {
		t.Fatalf("%+v", res)
	}
}

// Identical queries run once per author; a rule that exceeds its share is an error and the others continue; the budget skips and counts.
func TestEvaluateMergesBudgetsAndTimeouts(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Rule A", "q1")
	ee.ruleQ(g, "Rule B", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(1, nil), nil)
	res, _ := ee.eval(g)
	if res.Merged != 1 || ee.executions() != 1 || res.Evaluated != 2 {
		t.Fatalf("%+v runs=%d", res, ee.executions())
	}
	// budget: one execution per minute
	ee.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 1000, GroupTimeout: 20 * time.Second, EvalBudgetPerMin: 1, ErrorPauseAfter: 20, NoDataRounds: 3}
	g2 := ee.group(ee.ed, "web")
	ee.ruleQ(g2, "Rule C", "q3")
	ee.ruleQ(g2, "Rule D", "q4")
	ee.approve(ee.ed, g2)
	ee.answer("q3", vec(9, nil), nil)
	ee.answer("q4", vec(9, nil), nil)
	ee.tick(time.Hour)
	res, _ = ee.eval(g2)
	if res.Budget != 1 || !res.Lagging || res.Evaluated != 1 || ee.svc.SkippedEvaluations() != 1 {
		t.Fatalf("%+v", res)
	}
	gv, _ := ee.svc.GetGroup(as(ee.ed), g2.ID)
	if !gv.Lagging {
		t.Fatal("the group shows lagging")
	}
	// share: the first query hangs until its share ends, the second answers
	ee.lim = &Limits{MaxRules: 500, MaxGroupRules: 50, MaxSeries: 1000, GroupTimeout: 200 * time.Millisecond, EvalBudgetPerMin: 600, ErrorPauseAfter: 20, NoDataRounds: 3}
	g3 := ee.group(ee.ed, "slow")
	r5 := ee.ruleQ(g3, "Rule E", "q5")
	ee.ruleQ(g3, "Rule F", "q6")
	ee.approve(ee.ed, g3)
	ee.mu.Lock()
	ee.reply["q5"] = func(ctx context.Context) ([]connector.Frame, error) { <-ctx.Done(); return nil, ctx.Err() }
	ee.mu.Unlock()
	ee.answer("q6", vec(9, nil), nil)
	start := time.Now()
	res, _ = ee.eval(g3)
	if time.Since(start) > 2*time.Second || res.Errors != 1 || res.Changes != 2 {
		t.Fatalf("%+v %v", res, time.Since(start))
	}
	xs, _ := ee.svc.db.instances(context.Background(), "A", r5.ID)
	if len(xs) != 1 || xs[0].State != StateError {
		t.Fatalf("%+v", xs)
	}
}

// R90-01: a rule on a saved query is read as the writer and the approver, its content hash is written by the server and checked at every
// round; a changed saved query stops the rule (error) until a person approves it again.
type fakeSaved struct {
	mu   sync.Mutex
	rows map[string]SavedQuery
	deny map[string]bool // user -> cannot read
}

func (f *fakeSaved) Resolve(_ context.Context, p tenant.Principal, id string) (SavedQuery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny[p.UserID] {
		return SavedQuery{}, errors.New("no")
	}
	sq, ok := f.rows[id]
	if !ok {
		return SavedQuery{}, errors.New("missing")
	}
	return sq, nil
}

func TestSavedQueryRulesAreResolvedBoundAndChecked(t *testing.T) {
	ee := newEvalEnv(t)
	fs := &fakeSaved{rows: map[string]SavedQuery{"sq_1": {Datasource: "prom", Language: "promql", Text: "qs", Revision: 3, ContentHash: "h1"}}, deny: map[string]bool{}}
	ee.svc.o.Saved = fs
	g := ee.group(ee.ed, "api")
	req := RuleRequest{Group: g.ID, Name: "Saved", Expr: Expr{Kind: ExprSavedQuery, SavedQuery: "sq_1", SavedHash: "forged"}, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}}
	fs.deny["ed"] = true
	if _, err := ee.svc.CreateRule(as(ee.ed), req); code(err) != "saved_query_not_readable" {
		t.Fatalf("a writer who cannot read the saved query: %v", err)
	}
	fs.deny["ed"] = false
	// the data source of the saved query must be one the writer may query
	fs.rows["sq_x"] = SavedQuery{Datasource: "secret", Text: "x", ContentHash: "hx"}
	bad := req
	bad.Expr = Expr{Kind: ExprSavedQuery, SavedQuery: "sq_x"}
	if _, err := ee.svc.CreateRule(as(ee.ed), bad); code(err) != "datasource_not_held" {
		t.Fatalf("%v", err)
	}
	rv, err := ee.svc.CreateRule(as(ee.ed), req)
	if err != nil {
		t.Fatal(err)
	}
	if rv.Expr.SavedHash != "h1" || rv.Expr.Datasource != "prom" || rv.Expr.SavedRev != 3 {
		t.Fatalf("the server writes the hash, not the request: %+v", rv.Expr)
	}
	// an approver who cannot read it, and one who sees different content than the writer did
	cur, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	fs.deny["ed"] = true
	if _, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, cur.Hash, false); code(err) != "saved_query_not_readable" {
		t.Fatalf("%v", err)
	}
	fs.deny["ed"] = false
	fs.rows["sq_1"] = SavedQuery{Datasource: "prom", Language: "promql", Text: "qs2", ContentHash: "h2"}
	if _, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, cur.Hash, false); code(err) != "saved_query_changed" {
		t.Fatalf("%v", err)
	}
	fs.rows["sq_1"] = SavedQuery{Datasource: "prom", Language: "promql", Text: "qs", Revision: 3, ContentHash: "h1"}
	ee.approve(ee.ed, g)
	ee.answer("qs", vec(9, nil), nil)
	res, _ := ee.eval(g)
	if res.Changes != 1 || ee.runs[0].Language != "promql" || ee.runs[0].Text != "qs" {
		t.Fatalf("%+v %+v", res, ee.runs)
	}
	// the saved query changes after the approval: nothing new runs, the rule is an error
	fs.rows["sq_1"] = SavedQuery{Datasource: "prom", Language: "promql", Text: "evil", ContentHash: "h9"}
	ee.tick(time.Minute)
	n := ee.executions()
	if res, _ = ee.eval(g); res.Errors != 1 || ee.executions() != n {
		t.Fatalf("%+v", res)
	}
	// the author can no longer read it
	fs.rows["sq_1"] = SavedQuery{Datasource: "prom", Language: "promql", Text: "qs", Revision: 3, ContentHash: "h1"}
	fs.deny["ed"] = true
	ee.tick(time.Minute)
	if res, _ = ee.eval(g); res.Denied != 1 || ee.executions() != n {
		t.Fatalf("%+v", res)
	}
}

func TestFramesBecomeObservations(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	fr := []connector.Frame{{Fields: []connector.Field{{Name: "t", Type: connector.TypeTime}, {Name: "v", Type: connector.TypeNumber, Labels: map[string]string{"host": "a"}}},
		Values: [][]any{{"2026-12-28T09:40:00Z", "2026-12-28T09:58:00Z", "2026-12-28T09:59:00Z"}, {100.0, 2.0, 4.0}}}}
	ss, err := framesToSeries(fr)
	if err != nil || len(ss) != 1 {
		t.Fatal(err)
	}
	r := Rule{Labels: map[string]string{"team": "core"}, Condition: Condition{Op: "gt", Value: 3, Reduce: "avg", Window: Duration(5 * time.Minute)}}
	obs := observations(r, ss, now)
	if len(obs) != 1 || obs[0].Value != 3 || obs[0].Kind != ObsOK || obs[0].Labels["host"] != "a" || obs[0].Labels["team"] != "core" {
		t.Fatalf("%+v", obs)
	}
	r.Condition.Window = 0 // all three points
	if obs = observations(r, ss, now); obs[0].Value != 106.0/3 || obs[0].Kind != ObsBreach {
		t.Fatalf("%+v", obs)
	}
	// absent fires on no series
	abs := Rule{Condition: Condition{Op: "absent"}}
	if obs = observations(abs, nil, now); len(obs) != 1 || obs[0].Kind != ObsBreach {
		t.Fatalf("%+v", obs)
	}
	if obs = observations(abs, ss, now); obs[0].Kind != ObsOK {
		t.Fatalf("%+v", obs)
	}
	// a table: one series per row, string columns are labels
	tb := []connector.Frame{{Fields: []connector.Field{{Name: "svc", Type: connector.TypeString}, {Name: "n", Type: connector.TypeNumber}}, Values: [][]any{{"a", "b"}, {1.0, nil}}}}
	if ss, _ = framesToSeries(tb); len(ss) != 1 || ss[0].labels["svc"] != "a" {
		t.Fatalf("%+v", ss)
	}
	// a label that is too long, a cut result
	long := []connector.Frame{{Fields: []connector.Field{{Name: "svc", Type: connector.TypeString}, {Name: "n", Type: connector.TypeNumber}}, Values: [][]any{{strings.Repeat("x", 300)}, {1.0}}}}
	if _, err = framesToSeries(long); err == nil {
		t.Fatal("long label")
	}
}

func TestHandlerIsStrictAndMapsErrors(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	h := ee.svc.Handler()
	ctx := tenant.WithPrincipal(context.Background(), runP())
	job := func(params string) *scheduler.Job {
		return &scheduler.Job{Tenant: "A", Kind: scheduler.KindAlertEvaluate, Params: json.RawMessage(params), Identity: scheduler.IdentityRef{Type: "service", ID: "si_alert"}}
	}
	for _, bad := range []string{`{}`, `{"groupId":"` + g.ID + `","extra":1}`, `nope`} {
		if _, err := h.Run(ctx, job(bad), &scheduler.Run{ID: "r"}); err == nil || !strings.Contains(err.Error(), "") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	if _, err := h.Run(ctx, job(`{"groupId":"`+g.ID+`"}`), &scheduler.Run{ID: "r"}); err != nil {
		t.Fatal(err)
	}
	j := job(`{"groupId":"` + g.ID + `"}`)
	j.Identity = scheduler.IdentityRef{Type: "creator"}
	if _, err := h.Run(ctx, j, &scheduler.Run{ID: "r"}); err == nil {
		t.Fatal("an alert job needs a service identity")
	}
	ee.svc.o.Enabled = func(context.Context, string) bool { return false }
	n := ee.executions()
	if out, err := h.Run(ctx, job(`{"groupId":"`+g.ID+`"}`), &scheduler.Run{ID: "r"}); err != nil || out.(GroupResult).Skipped != "disabled" || ee.executions() != n {
		t.Fatalf("%v %v", out, err)
	}
}

type flakyNotify struct {
	*fakeNotify
	mu2   sync.Mutex
	fails int // sends that fail before the service answers again
}

func (f *flakyNotify) SendCore(ctx context.Context, tn, sender string, req notify.SendRequest) (*notify.SendResult, error) {
	f.mu2.Lock()
	if f.fails > 0 {
		f.fails--
		f.mu2.Unlock()
		return nil, errors.New("notification service away")
	}
	f.mu2.Unlock()
	return f.fakeNotify.SendCore(ctx, tn, sender, req)
}

// X34.2e-2: a notice survives a crash between the history write and the send, and a service that is away; it is sent once per receiver.
func TestOutboxSendsWhatACrashLeftAndRetriesAnAwayService(t *testing.T) {
	ee := newEvalEnv(t)
	ee.policy()
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	// "crash": the change is committed (history and outbox) and nothing is sent
	ctx := context.Background()
	if _, err := ee.svc.Observe(ctx, "A", r.ID, "ev0", []Obs{{Kind: ObsBreach, Value: 9, Labels: map[string]string{"team": "core"}}}, ee.now); err != nil {
		t.Fatal(err)
	}
	if ee.svc.PendingNotices(ctx, "A") != 1 || ee.nf.n() != 0 {
		t.Fatalf("pending=%d sent=%d", ee.svc.PendingNotices(ctx, "A"), ee.nf.n())
	}
	// the next round of any group of the workspace sends it, once
	g2 := ee.group(ee.ed, "web")
	ee.ruleQ(g2, "Other", "q2")
	ee.approve(ee.ed, g2)
	ee.answer("q2", vec(1, nil), nil)
	if res, _ := ee.eval(g2); res.Notified != 1 || ee.nf.n() != 1 || ee.svc.PendingNotices(ctx, "A") != 0 {
		t.Fatalf("%+v sent=%d", res, ee.nf.n())
	}
	ee.eval(g2)
	if ee.nf.n() != 1 {
		t.Fatal("a sent notice is never sent again")
	}
	// the notification service is away: the row stays and is retried, with the same idempotency key
	fl := &flakyNotify{fakeNotify: ee.nf, fails: 4}
	ee.svc.o.Notify = fl
	ee.answer("q1", vec(1, nil), nil)
	ee.tick(time.Minute)
	ee.eval(g) // resolves; two sends fail (quick retry included)
	if ee.svc.PendingNotices(ctx, "A") != 1 || ee.nf.n() != 1 {
		t.Fatalf("pending=%d sent=%d", ee.svc.PendingNotices(ctx, "A"), ee.nf.n())
	}
	ee.eval(g2) // two more failures
	ee.eval(g2) // the service is back
	if ee.svc.PendingNotices(ctx, "A") != 0 || ee.nf.n() != 2 || ee.nf.sent[1].Template != "alert.resolved" {
		t.Fatalf("pending=%d %+v", ee.svc.PendingNotices(ctx, "A"), ee.nf.sent)
	}
	// a service that stays away: the row is closed as failed after ten attempts, with an audit row; the history still has the change
	fl.fails = 1 << 20
	ee.answer("q1", vec(9, nil), nil)
	ee.tick(time.Minute)
	ee.eval(g)
	for i := 0; i < outboxMaxAttempts+1; i++ {
		ee.eval(g2)
	}
	if ee.svc.PendingNotices(ctx, "A") != 0 || ee.aud.count("alerting.notify") == 0 {
		t.Fatalf("pending=%d", ee.svc.PendingNotices(ctx, "A"))
	}
	if bad, _ := ee.svc.VerifyHistory(ctx, "A"); bad != 0 {
		t.Fatal("history")
	}
}

// A silenced change and a tenant without a notifier leave no outbox row.
func TestOutboxHoldsOnlyWhatIsToBeSent(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ctx := context.Background()
	if _, err := ee.silence(ee.ed, 2, "maintenance", []Matcher{eq("team", "core")}, r.ID); err != nil {
		t.Fatal(err)
	}
	ee.svc.Observe(ctx, "A", r.ID, "e1", []Obs{{Kind: ObsBreach, Value: 9, Labels: map[string]string{"team": "core"}}}, ee.now)
	if ee.svc.PendingNotices(ctx, "A") != 0 {
		t.Fatal("a silenced change has no outbox row")
	}
	ee.svc.o.Notify = nil
	ee.svc.Observe(ctx, "A", r.ID, "e2", []Obs{{Kind: ObsOK, Value: 1, Labels: map[string]string{"team": "core"}}}, ee.now.Add(time.Minute))
	if ee.svc.PendingNotices(ctx, "A") != 0 {
		t.Fatal("no notifier, no outbox")
	}
}

// X34.2e-3: an inline rule may name its query language; it is part of the binding hash only when it is set (so rules written before keep
// their approval), it is closed to the three languages, only a query expression has one, and the evaluator passes it to the query.
func TestExprLanguage(t *testing.T) {
	base := query("prom")
	hash := func(e Expr) string { return Rule{Expr: e}.BindingHash() }
	h0 := hash(base)
	withLang := base
	withLang.Language = "promql"
	if hash(withLang) == h0 {
		t.Fatal("the language is part of what an approval binds")
	}
	empty := base
	empty.Language = ""
	if hash(empty) != h0 {
		t.Fatal("an unset language must not change the hash of rules written before")
	}
	bad := base
	bad.Language = "cobol"
	if err := checkExpr(bad, false); err == nil {
		t.Fatal("an unknown language was accepted")
	}
	saved := Expr{Kind: ExprSavedQuery, SavedQuery: "sq_aaaaaaaaaaaaaaaaaaaaaaaaaa", Language: "sql"}
	if err := checkExpr(saved, false); err == nil {
		t.Fatal("a saved query has its own language")
	}
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	x := query("prom")
	x.Query, x.Language = "q1", "promql"
	if _, err := ee.svc.CreateRule(as(ee.ed), RuleRequest{Group: g.ID, Name: "Latency", Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical"}); err != nil {
		t.Fatal(err)
	}
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(1, nil), nil)
	ee.eval(g)
	if len(ee.runs) != 1 || ee.runs[0].Language != "promql" {
		t.Fatalf("%+v", ee.runs)
	}
}

// X25.p15-1: a person whose only role is admin holds only the scope "admin", which implies read, write and query. The author check must use
// the rights they really have, so an approved group keeps running; an author who truly lacks the right is still denied.
func TestEvaluateRunsForAnAdminOnlyAuthor(t *testing.T) {
	ee := newEvalEnv(t)
	setup := tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: "A", UserID: "first", Roles: []string{"admin"}, Scopes: []string{"admin"}}
	ee.know(setup)
	g := ee.group(setup, "api")
	x := query("prom")
	x.Query = "q1"
	if _, err := ee.svc.CreateRule(as(setup), RuleRequest{Group: g.ID, Name: "Latency", Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}}); err != nil {
		t.Fatal(err)
	}
	ee.approve(setup, g)
	ee.answer("q1", vec(9, nil), nil)
	for i := 0; i < 3; i++ { // the next evaluations after the approval
		res, err := ee.eval(g)
		if err != nil || res.Denied != 0 || res.Errors != 0 || ee.executions() != i+1 {
			t.Fatalf("round %d: %+v %v runs=%d", i, res, err, ee.executions())
		}
		ee.tick(time.Minute)
	}
	gv, _ := ee.svc.GetGroup(as(setup), g.ID)
	if gv.State == "pending_review" || gv.Approved == nil {
		t.Fatalf("the group must stay approved: %s", gv.State)
	}
	// the admin implication is not a widening: the run principal still only narrows, and a scope the author lacks is not gained
	only := setup
	only.Scopes = []string{"read"}
	ee.know(only)
	ee.tick(time.Minute)
	if res, _ := ee.eval(g); res.Denied != 1 {
		t.Fatalf("an author without the query right is denied: %+v", res)
	}
}
