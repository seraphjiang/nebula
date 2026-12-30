package alerting

import (
	"errors"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

func has(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

type named struct {
	n string
	p tenant.Principal
}

// X25.p17-1: an administrator can make a workspace group (and its rules), governed by every administrator; without that a group stays private to its author.
// Nobody gains anything they did not hold: a person without read sees nothing, and a person without create_shared cannot make a workspace object.
func TestWorkspaceGroupIsSeenByAnotherAdministratorAndPrivateStaysPrivate(t *testing.T) {
	e := newEnv(t)
	alice, ann, ed, vic := adminP("A", "alice"), adminP("A", "ann"), editor("A", "ed", "prom"), viewer("A", "vic")
	shared, err := e.svc.CreateGroup(as(alice), GroupRequest{Name: "workspace group", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	r := e.rule(alice, shared, "Rule", "prom") // inherits: a workspace rule too
	own := e.group(alice, "private group")
	e.rule(alice, own, "Mine", "prom")

	mine, err := e.svc.GetGroup(as(alice), shared.ID)
	if err != nil || mine.Access == nil || !mine.Access.Workspace || mine.Access.Owned || !has(mine.Access.Mine, "write") {
		t.Errorf("the author's view of a workspace group: %+v %v", mine, err)
	}
	got, err := e.svc.GetGroup(as(ann), shared.ID)
	if err != nil || got.Access == nil || !got.Access.Workspace || !has(got.Access.Mine, "read") || !has(got.Access.Mine, "write") || got.HiddenRules != 0 {
		t.Fatalf("the second administrator reads and governs a workspace group: %+v %v", got, err)
	}
	if rs, _ := e.svc.ListRules(as(ann), shared.ID); len(rs) != 1 || rs[0].ID != r.ID {
		t.Errorf("and its rule: %+v", rs)
	}
	if list, _ := e.svc.ListGroups(as(ann)); len(list) != 1 || list[0].ID != shared.ID {
		t.Errorf("the second administrator lists the workspace group and not the private one: %d", len(list))
	}
	// the private group stays private: not found, in a read and in an approval
	if _, err := e.svc.GetGroup(as(ann), own.ID); code(err) != "not_found" {
		t.Errorf("a private group read by another administrator: %v", err)
	}
	if _, err := e.svc.ApproveGroup(as(ann), own.ID, "x", true); code(err) != "not_found" {
		t.Errorf("a private group approved by another administrator: %v", err)
	}
	// negative: a person without read sees nothing; an editor or a viewer cannot make a workspace object
	for _, p := range []named{{"ed", ed}, {"vic", vic}} {
		if l, _ := e.svc.ListGroups(as(p.p)); len(l) != 0 {
			t.Errorf("%s sees %d groups", p.n, len(l))
		}
		if _, err := e.svc.GetGroup(as(p.p), shared.ID); code(err) != "not_found" {
			t.Errorf("%s reads a workspace group nobody shared with them: %v", p.n, err)
		}
		if _, err := e.svc.CreateGroup(as(p.p), GroupRequest{Name: "second one", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true}); err == nil {
			t.Errorf("%s made a workspace group", p.n)
		}
	}
	// a rule asked to be shared by a person without create_shared is refused, and one made without asking stays that person's own
	g3 := e.group(ed, "editors group")
	yes := true
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: g3.ID, Name: "Rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Shared: &yes}); err == nil {
		t.Error("an editor made a workspace rule")
	}
}

// X25.p17-5: the approver sees how many rules they cannot read, an approval needs reading every rule (rules_not_readable otherwise), and a person who may read
// but not write is refused with the action they lack, so a page says the true thing.
func TestApprovalNeedsReadingEveryRuleAndRefusalNamesTheAction(t *testing.T) {
	e := newEnv(t)
	alice, ann := adminP("A", "alice"), adminP("A", "ann")
	g := e.group(alice, "api group")
	r1 := e.rule(alice, g, "One", "prom")
	r2 := e.rule(alice, g, "Two", "prom")
	grp := authz.Ref{Tenant: "A", Type: authz.AlertGroupType, ID: g.ID}
	share := func(ref authz.Ref, level string) {
		t.Helper()
		if err := e.w.Share(authz.FromTenant(alice), ref, authz.KindUser, "ann", level); err != nil {
			t.Fatal(err)
		}
	}
	rule := func(id string) authz.Ref { return authz.Ref{Tenant: "A", Type: authz.AlertRuleType, ID: id} }

	if _, err := e.svc.GetGroup(as(ann), g.ID); code(err) != "not_found" {
		t.Fatalf("nothing shared yet: %v", err)
	}
	share(grp, authz.Read)
	share(rule(r1.ID), authz.Read)
	v, err := e.svc.GetGroup(as(ann), g.ID)
	if err != nil || len(v.Rules) != 2 || v.HiddenRules != 1 || has(v.Access.Mine, "write") || !has(v.Access.Mine, "read") {
		t.Fatalf("one rule is hidden and the person cannot write: %+v %v", v, err)
	}
	// read only: refused, and the refusal says which action is missing (the code stays forbidden_resource)
	_, err = e.svc.ApproveGroup(as(ann), g.ID, v.Hash, false)
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "forbidden_resource" || len(ae.Details) != 1 || ae.Details[0].Path != "action" || ae.Details[0].Issue != authz.Write {
		t.Errorf("a reader is refused with the action they lack: %v", err)
	}
	// write on the group but one rule hidden: refused with its own code, saying how many, never what
	share(grp, authz.Write)
	_, err = e.svc.ApproveGroup(as(ann), g.ID, v.Hash, false)
	if code(err) != "rules_not_readable" {
		t.Errorf("an approval over a rule the approver cannot read: %v", err)
	}
	if ae := apierr.From(err); ae.Code == "rules_not_readable" && (ae.Message == "" || containsAny(ae.Message, "Two", r2.ID, "prom")) {
		t.Errorf("the refusal counts hidden rules and names none: %q", ae.Message)
	}
	// the rule is shared: the same approval no longer stops there
	share(rule(r2.ID), authz.Read)
	if _, err := e.svc.ApproveGroup(as(ann), g.ID, v.Hash, true); code(err) == "rules_not_readable" {
		t.Errorf("every rule is readable now: %v", err)
	}
	// the owner is not affected
	if _, err := e.svc.ApproveGroup(as(alice), g.ID, v.Hash, true); err != nil {
		t.Errorf("the owner approves: %v", err)
	}
}

func containsAny(s string, xs ...string) bool {
	for _, x := range xs {
		if x != "" && len(s) >= len(x) && indexOf(s, x) >= 0 {
			return true
		}
	}
	return false
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// X25.p17-2: the schedule says whether the caller may read or change the evaluation job, so a page does not send a person to a Jobs page that will not list it.
func TestScheduleSaysWhatTheCallerMayDoWithTheJob(t *testing.T) {
	ee := newEvalEnv(t)
	ee.svc.o.Jobs = pausedJobs{reason: "x", byPerson: true}
	ann := adminP("A", "ann")
	ee.know(ann)
	g := ee.group(ee.ed, "api group")
	ee.ruleQ(g, "Latency", "q1")
	job := authz.Ref{Tenant: "A", Type: authz.JobType, ID: "j_1"} // the evaluation job, owned by the editor who approves
	if err := ee.w.Eng.Create(as(ee.ed), authz.FromTenant(ee.ed), job, authz.CreateOpts{}); err != nil {
		t.Fatal(err)
	}
	cur, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	ap, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, cur.Hash, false)
	if err != nil {
		t.Fatal(err)
	}
	// share the group and its rule with ann (read); the job is the editor's own
	share := func(ref authz.Ref, level string) {
		t.Helper()
		if err := ee.w.Share(authz.FromTenant(ee.ed), ref, authz.KindUser, "ann", level); err != nil {
			t.Fatal(err)
		}
	}
	share(authz.Ref{Tenant: "A", Type: authz.AlertGroupType, ID: g.ID}, authz.Read)
	mine, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
	if mine.Schedule == nil || !mine.Schedule.CanReadJob || !mine.Schedule.CanWriteJob || ap.Schedule == nil || !ap.Schedule.CanWriteJob {
		t.Errorf("the owner of the job may read and change it: %+v / %+v", mine.Schedule, ap.Schedule)
	}
	other, err := ee.svc.GetGroup(as(ann), g.ID)
	if err != nil || other.Schedule == nil || other.Schedule.JobID != "j_1" || other.Schedule.CanReadJob || other.Schedule.CanWriteJob {
		t.Errorf("a second administrator who may read the group but not the job is told so: %+v %v", other.Schedule, err)
	}
	share(job, authz.Read)
	other, _ = ee.svc.GetGroup(as(ann), g.ID)
	if !other.Schedule.CanReadJob || other.Schedule.CanWriteJob {
		t.Errorf("read on the job: reads, cannot change: %+v", other.Schedule)
	}
	share(job, authz.Write)
	other, _ = ee.svc.GetGroup(as(ann), g.ID)
	if !other.Schedule.CanReadJob || !other.Schedule.CanWriteJob {
		t.Errorf("write on the job: %+v", other.Schedule)
	}
}
