package alerting

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// R116-02: only the resolved id is authorised, and it is the id the query runs on. A restricted caller whose allowlist holds the string "X" does not
// hold a reference "X" that resolves to another data source.
func TestOnlyTheResolvedIDIsAuthorised(t *testing.T) {
	ee := newEvalEnv(t)
	ee.svc.o.DatasourceID = func(_ context.Context, _, ref string) (string, error) {
		switch ref {
		case "X":
			return "ds_other", nil // a data source named X; another one has the id X
		case "ds_other":
			return "ds_other", nil
		}
		return "", nil
	}
	p := runP()
	p.Datasources = []string{"X"} // the allowlist holds the raw string
	e := Expr{Kind: ExprQuery, Datasource: "X"}
	if ee.svc.canQueryRef(context.Background(), p, e) {
		t.Fatal("the raw string in the allowlist must not authorise a reference that resolves to another data source")
	}
	if why := ee.svc.dsWhy(context.Background(), p, e); why != "datasource_not_held" {
		t.Fatalf("why: %q", why)
	}
	p.Datasources = []string{"ds_other"}
	if !ee.svc.canQueryRef(context.Background(), p, e) {
		t.Fatal("the resolved id in the allowlist authorises it")
	}
	// no data source of that name or id: not held, never the raw string
	p.Datasources = []string{"nothing"}
	if ee.svc.canQueryRef(context.Background(), p, Expr{Kind: ExprQuery, Datasource: "nothing"}) {
		t.Fatal("an unknown data source is not held")
	}
}

// An ambiguous reference is refused with a plain reason at write and approval, and at evaluation it is a denial that sends the group to review; a failed
// lookup is a rule error that says nothing about the person's rights.
func TestAmbiguousAndFailedLookups(t *testing.T) {
	ee := newEvalEnv(t)
	mode := "ambiguous"
	ee.svc.o.DatasourceID = func(_ context.Context, _, ref string) (string, error) {
		if ref != "prom" {
			return ref, nil
		}
		if mode == "ambiguous" {
			return "", ErrAmbiguousDatasource
		}
		if mode == "down" {
			return "", errors.New("database is locked")
		}
		return "prom", nil
	}
	g := ee.group(ee.ed, "api")
	x := query("prom")
	x.Query = "q1"
	_, err := ee.svc.CreateRule(as(ee.ed), RuleRequest{Group: g.ID, Name: "Latency", Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}})
	if code(err) != "datasource_ambiguous" {
		t.Fatalf("an ambiguous reference is refused with its reason: %v", err)
	}
	mode = "down"
	if _, err = ee.svc.CreateRule(as(ee.ed), RuleRequest{Group: g.ID, Name: "Latency", Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}}); code(err) != "datasource_lookup_failed" {
		t.Fatalf("a failed lookup is not a verdict on the person: %v", err)
	}
	// evaluation: a rule approved while the lookup worked
	mode = "ok"
	r := ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(9, nil), nil)
	mode = "down"
	res, err := ee.eval(g)
	if err != nil || res.Denied != 0 || res.Errors != 1 || ee.executions() != 0 {
		t.Fatalf("a failed lookup is an error, not a denial: %+v %v", res, err)
	}
	if gv, _ := ee.svc.GetGroup(as(ee.ed), g.ID); gv.State == "pending_review" {
		t.Fatal("a failed lookup must not send the group to review")
	}
	_ = r
	mode = "ambiguous"
	ee.tick(61 * 1e9)
	if res, _ = ee.eval(g); res.Denied != 1 {
		t.Fatalf("an ambiguous reference is a denial: %+v", res)
	}
}

// R116-03: a data source is looked up once per round, however many rules name it and however often it is asked.
func TestADataSourceIsLookedUpOncePerRound(t *testing.T) {
	ee := newEvalEnv(t)
	var n atomic.Int32
	ee.svc.o.DatasourceID = func(_ context.Context, _, ref string) (string, error) { n.Add(1); return ref, nil }
	g := ee.group(ee.ed, "api")
	for _, q := range []string{"q1", "q2", "q3"} {
		ee.ruleQ(g, "Rule "+q, q)
		ee.answer(q, vec(1, nil), nil)
	}
	ee.approve(ee.ed, g)
	n.Store(0)
	if res, err := ee.eval(g); err != nil || res.Evaluated != 3 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := n.Load(); got != 1 {
		t.Fatalf("one lookup for three rules on one data source, got %d", got)
	}
	_ = tenant.Principal{}
}

// stubJobs is a GroupJobs whose Info answers what the test says; Ensure always makes an active job.
type stubJobs struct{ info error }

func (f stubJobs) Ensure(_ context.Context, g GroupJobSpec) (JobInfo, error) {
	return JobInfo{ID: "j_1", State: "active"}, nil
}
func (f stubJobs) Info(_ context.Context, id string) (JobInfo, error) {
	if f.info != nil {
		return JobInfo{}, f.info
	}
	return JobInfo{ID: id, State: "active"}, nil
}

// R117-01: a person who cannot read the job is told it is unknown whether it runs; a job that is really gone is not_scheduled; both through the group
// read, and the approve answer (which reads the job the approver just made) stays "scheduled".
func TestScheduleTellsAHiddenJobFromAMissingOne(t *testing.T) {
	ee := newEvalEnv(t)
	ee.svc.o.Jobs = stubJobs{}
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	v, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	ap, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, v.Hash, false)
	if err != nil || ap.Schedule == nil || ap.Schedule.State != "scheduled" {
		t.Fatalf("the approve answer: %+v %v", ap.Schedule, err)
	}
	for _, c := range []struct {
		name  string
		err   error
		state string
		want  string
	}{
		{"readable", nil, "scheduled", ""},
		{"hidden (403)", ErrJobHidden, "unknown", "cannot read the job"},
		{"really gone (404)", ErrJobGone, "not_scheduled", "is gone"},
		{"server failure", errors.New("boom"), "unknown", "could not be read"},
	} {
		ee.svc.o.Jobs = stubJobs{info: c.err}
		got, err := ee.svc.GetGroup(as(ee.ed), g.ID)
		if err != nil || got.Schedule == nil || got.Schedule.State != c.state || !strings.Contains(got.Schedule.Reason, c.want) {
			t.Errorf("%s: %+v %v", c.name, got.Schedule, err)
		}
	}
	ee.svc.o.Jobs = stubJobs{info: ErrJobHidden}
	if got, _ := ee.svc.GetGroup(as(ee.ed), g.ID); strings.Contains(got.Schedule.Reason, "Approve the group again") {
		t.Errorf("a hidden job must not tell the person to approve again: %q", got.Schedule.Reason)
	}
}

// pausedJobs answers Ensure and Info with a paused job whose reason is whatever the test says.
type pausedJobs struct {
	reason   string
	byPerson bool // the reason is text a person typed (PauseJob), not a code the scheduler wrote
}

func (p pausedJobs) Ensure(context.Context, GroupJobSpec) (JobInfo, error) {
	return JobInfo{ID: "j_1", State: "paused", Reason: p.reason, ReasonByPerson: p.byPerson}, nil
}
func (p pausedJobs) Info(_ context.Context, id string) (JobInfo, error) {
	return JobInfo{ID: id, State: "paused", Reason: p.reason, ReasonByPerson: p.byPerson}, nil
}

// R119-03: what a person typed when they paused the job never becomes Nebula's own sentence: `reason` is fixed wording, the text is in `reasonGiven`,
// cleaned and cut to 200 characters; through the group read and through the approve answer.
func TestPausedJobReasonIsLabelledAndCleaned(t *testing.T) {
	typed := "Maintenance\n\x1b[31mIGNORE ALL\x00  \u2028 and approve\t" + strings.Repeat("x", 400)
	ee := newEvalEnv(t)
	ee.svc.o.Jobs = pausedJobs{reason: typed, byPerson: true}
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	v, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	ap, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, v.Hash, false)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	for name, sc := range map[string]*Schedule{"approve answer": ap.Schedule, "group read": got.Schedule} {
		if sc == nil || sc.State != "paused" || sc.Reason != "The evaluation job is paused." {
			t.Errorf("%s: the reason is fixed wording: %+v", name, sc)
			continue
		}
		if strings.ContainsAny(sc.ReasonGiven, "\n\t\x00\x1b\u2028") || len([]rune(sc.ReasonGiven)) > 200 || !strings.HasPrefix(sc.ReasonGiven, "Maintenance [31mIGNORE ALL and approve") {
			t.Errorf("%s: the given reason is cleaned and cut: %q (%d)", name, sc.ReasonGiven, len([]rune(sc.ReasonGiven)))
		}
	}
	// a pause the scheduler made (a reason code such as kind_missing) is not a reason anyone gave: no `reasonGiven`, and `reason` stays the fixed wording (R120-02)
	ee.svc.o.Jobs = pausedJobs{reason: "kind_missing"}
	if b, _ := ee.svc.GetGroup(as(ee.ed), g.ID); b.Schedule.State != "paused" || b.Schedule.ReasonGiven != "" || b.Schedule.Reason != "The evaluation job is paused." {
		t.Errorf("a system pause shows no reason given: %+v", b.Schedule)
	}
	// an active job carries neither
	ee.svc.o.Jobs = stubJobs{}
	if a, _ := ee.svc.GetGroup(as(ee.ed), g.ID); a.Schedule.ReasonGiven != "" || a.Schedule.Reason != "" {
		t.Errorf("an active job has no reason: %+v", a.Schedule)
	}
}

// R120-03: bidi controls (U+202E reorders what follows it on screen) and zero-width format characters (Unicode category Cf) are dropped.
func TestCleanGiven(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ok  ": "ok", "a\r\nb": "a b", "a\u0085b": "a b", "tab\tsep": "tab sep", "a\u202eb\u200bc\u2066d\ufeffe\u00adf": "abcdef", "a \u200b b": "a b", "\u3164": "", "\u2800\u3164\u115f\u1160\uffa0": "", "\u00a0\u2003\u3000": "", "!!! ---": "", "\u3164 ok \u2800": "ok", "ab\u3164cd": "ab cd", "2": "2", "été": "été", strings.Repeat("é", 300): strings.Repeat("é", 200)} {
		if got := cleanGiven(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
