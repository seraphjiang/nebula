package alerting

import (
	"context"
	"fmt"
	"nebula.dev/nebula/core/server/tenant"
	"testing"
	"time"
)

// X25.p15-11: the aggregate read also says how many readable, active rules could not be checked, so Home never reads "nothing firing" as an all-clear.

// errorRule writes an al_rule row in state `state` for tenant tn plus an instance in `inst` state.
func (e *env) errorRule(tn, id, state string, inst State) {
	e.t.Helper()
	if _, err := e.svc.db.Exec(`INSERT INTO al_rule (tenant,id,grp,name,body,approved,state,version,created_by,created_at,updated_at) VALUES (?,?,?,?,?,?,?,1,'x',0,0)`, tn, id, "ag_x", id, "{}", "", state); err != nil {
		e.t.Fatal(err)
	}
	tx, err := e.svc.db.Begin()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := putInstance(context.Background(), tx, tn, Instance{Rule: id, Fingerprint: "", State: inst, Since: e.now, Labels: map[string]string{}}, e.now); err != nil {
		e.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		e.t.Fatal(err)
	}
}

func TestUncheckedCountsOnlyReadableActiveRulesOfTheTenant(t *testing.T) {
	e := newEnv(t)
	alice := editor("A", "alice", "prom")
	mine := "ar_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	e.own(mine)
	e.errorRule("A", mine, "active", StateError)
	e.own("ar_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	e.errorRule("A", "ar_bbbbbbbbbbbbbbbbbbbbbbbbbb", "paused", StateError) // paused: not "could not be checked"
	e.own("ar_cccccccccccccccccccccccccc")
	e.errorRule("A", "ar_cccccccccccccccccccccccccc", "active", StateNormal) // checked fine
	e.errorRule("A", "ar_dddddddddddddddddddddddddd", "active", StateError)  // not readable by alice
	e.errorRule("B", "ar_eeeeeeeeeeeeeeeeeeeeeeeeee", "active", StateError)  // another tenant
	got, err := e.svc.FiringInstances(as(alice), 0)
	if err != nil || got.Unchecked != 1 || len(got.Items) != 0 {
		t.Fatalf("one readable active rule could not be checked: %+v %v", got, err)
	}
	if got, _ := e.svc.FiringInstances(as(viewer("A", "nobody")), 0); got.Unchecked != 0 {
		t.Fatalf("a person who reads nothing is told nothing: %+v", got)
	}
}

func TestUncheckedIsNotCutByTheLimitAndCountsAcrossChunks(t *testing.T) {
	e := newEnv(t)
	alice := editor("A", "alice", "prom")
	n := firingChunk + 20
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("ar_%026d", i)
		e.own(id)
		e.errorRule("A", id, "active", StateError)
	}
	e.own("ar_zzzzzzzzzzzzzzzzzzzzzzzzzz")
	e.firingRows("ar_zzzzzzzzzzzzzzzzzzzzzzzzzz", 3, e.now.Add(-time.Hour))
	got, err := e.svc.FiringInstances(as(alice), 1)
	if err != nil || got.Unchecked != n || len(got.Items) != 1 || !got.Truncated {
		t.Fatalf("limit cuts the firing list, never the count: %d items, truncated %v, unchecked %d (%v)", len(got.Items), got.Truncated, got.Unchecked, err)
	}
}

// X25.p16-3: a group whose identity can never run what its rules query is refused at approval, with the rule and the data source; nothing is approved.
func TestApprovalRefusesAnIdentityThatCannotQuery(t *testing.T) {
	ee := newEvalEnv(t)
	can := false
	ee.svc.o.IdentityCanQuery = func(_ context.Context, _ tenant.Principal, _, ds string) (bool, error) { return can || ds == "", nil }
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	hash := func() string { v, _ := ee.svc.GetGroup(as(ee.ed), g.ID); return v.Hash }
	_, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, hash(), false)
	if code(err) != "identity_cannot_query" {
		t.Fatalf("refused up front: %v", err)
	}
	if v, _ := ee.svc.GetGroup(as(ee.ed), g.ID); v.Approved != nil || v.State != "pending_review" {
		t.Fatalf("nothing is approved: %+v", v)
	}
	can = true
	if _, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, hash(), false); err != nil {
		t.Fatalf("an identity that can query is approved: %v", err)
	}
}

// A rule names its data source the way the Alerting page saves it (the name) or by id; an identity or token lists ids. Both must be held the same way,
// for the approval and for the evaluator.
func TestDataSourceNamedByNameOrByIDIsHeldTheSame(t *testing.T) {
	ee := newEvalEnv(t)
	ee.svc.o.DatasourceID = func(_ context.Context, _, ref string) (string, error) {
		switch ref {
		case "prom", "ds_prom":
			return "ds_prom", nil
		}
		return "", nil
	}
	ee.svc.o.IdentityCanQuery = func(_ context.Context, _ tenant.Principal, _, ds string) (bool, error) { return ds == "ds_prom", nil }
	run := runP()
	run.Datasources = []string{"ds_prom"} // the identity lists the id
	for _, ref := range []string{"prom", "ds_prom"} {
		p := ee.svc.canQueryRef(context.Background(), run, Expr{Kind: ExprQuery, Datasource: ref})
		if !p {
			t.Errorf("an identity listing ds_prom holds a rule that says %q", ref)
		}
	}
	if ee.svc.canQueryRef(context.Background(), run, Expr{Kind: ExprQuery, Datasource: "other"}) {
		t.Error("a data source the identity does not list is not held")
	}
	// the approval resolves the same way: the person holds the id (only the resolved id is authorised, R116-02)
	ee.ed.Datasources = []string{"ds_prom"}
	ee.know(ee.ed)
	g := ee.group(ee.ed, "byname")
	x := query("prom") // the name
	x.Query = "q9"
	if _, err := ee.svc.CreateRule(as(ee.ed), RuleRequest{Group: g.ID, Name: "ByName", Expr: x, Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Severity: "critical", Labels: map[string]string{"team": "core"}}); err != nil {
		t.Fatal(err)
	}
	v, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	if _, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, v.Hash, false); err != nil {
		t.Fatalf("a rule saved by name is approvable for an identity that lists the id: %v", err)
	}
}
