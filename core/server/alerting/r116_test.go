package alerting

import (
	"context"
	"errors"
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
