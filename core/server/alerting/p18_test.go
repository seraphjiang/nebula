package alerting

import (
	"fmt"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
)

// R122-02: an explicit shared:true on a rule is refused unless its group is a workspace group. Otherwise another administrator would read the rule (query, data source,
// group id) by id and in lists while the group itself is not found.
func TestSharedRuleNeedsASharedGroup(t *testing.T) {
	e := newEnv(t)
	alice, ann := adminP("A", "alice"), adminP("A", "ann")
	private := e.group(alice, "private group")
	yes := true
	_, err := e.svc.CreateRule(as(alice), RuleRequest{Group: private.ID, Name: "Leaky", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Shared: &yes})
	ae := apierr.From(err)
	if err == nil || len(ae.Details) != 1 || ae.Details[0].Issue != "group_not_shared" {
		t.Fatalf("a shared rule in a private group is refused with its reason: %v", err)
	}
	// nothing was made: the group has no rule, and the second administrator sees nothing of the group or any rule
	if rs, _ := e.svc.ListRules(as(alice), private.ID); len(rs) != 0 {
		t.Errorf("a refused rule was stored: %d", len(rs))
	}
	if rs, _ := e.svc.ListRules(as(ann), private.ID); len(rs) != 0 {
		t.Errorf("another administrator lists %d rules of a private group", len(rs))
	}
	if _, err := e.svc.GetGroup(as(ann), private.ID); code(err) != "not_found" {
		t.Errorf("the private group: %v", err)
	}
	// a private rule in the private group stays private to every other administrator, by id, in lists and in instances
	mine := e.rule(alice, private, "Mine", "prom")
	if _, err := e.svc.GetRule(as(ann), mine.ID); code(err) != "not_found" {
		t.Errorf("a private rule read by id: %v", err)
	}
	if _, err := e.svc.Instances(as(ann), mine.ID); code(err) != "not_found" {
		t.Errorf("a private rule's instances: %v", err)
	}
	if rs, _ := e.svc.ListRules(as(ann), private.ID); len(rs) != 0 {
		t.Errorf("a private rule in a list: %d", len(rs))
	}
	// in a workspace group the explicit flag is honoured, and the second administrator reads the rule
	ws, err := e.svc.CreateGroup(as(alice), GroupRequest{Name: "workspace group", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.svc.CreateRule(as(alice), RuleRequest{Group: ws.ID, Name: "Shared rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Shared: &yes})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.GetRule(as(ann), r.ID); err != nil {
		t.Errorf("a workspace rule in a workspace group is read by the other administrator: %v", err)
	}
	// and an explicit false keeps it private even there
	no := false
	p, _ := e.svc.CreateRule(as(alice), RuleRequest{Group: ws.ID, Name: "Own rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Shared: &no})
	if _, err := e.svc.GetRule(as(ann), p.ID); code(err) != "not_found" {
		t.Errorf("shared:false stays private: %v", err)
	}
}

// R122-01: an approval is blocked only by hidden rules it covers. A private draft (or denied) rule of a write grantee is not covered, so it cannot block every approver.
func TestHiddenDraftRuleDoesNotBlockApproval(t *testing.T) {
	e := newEnv(t)
	alice, ann, ed := adminP("A", "alice"), adminP("A", "ann"), editor("A", "ed", "prom")
	ws, err := e.svc.CreateGroup(as(alice), GroupRequest{Name: "workspace group", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	e.rule(alice, ws, "One", "prom")
	if err := e.w.Share(authz.FromTenant(alice), authz.Ref{Tenant: "A", Type: authz.AlertGroupType, ID: ws.ID}, authz.KindUser, "ed", authz.Write); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: ws.ID, Name: "Scratch", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Draft: true}); err != nil {
		t.Fatal(err)
	}
	v, _ := e.svc.GetGroup(as(ann), ws.ID)
	cur := v // the hash that includes the draft, so a refusal below is the rule check and not a stale hash
	if v.HiddenRules != 1 {
		t.Fatalf("the draft is hidden from the second administrator: %+v", v)
	}
	if _, err := e.svc.ApproveGroup(as(ann), ws.ID, cur.Hash, true); code(err) == "rules_not_readable" {
		t.Errorf("a hidden draft blocks the approval: %v", err)
	}
	if _, err := e.svc.ApproveGroup(as(alice), ws.ID, cur.Hash, true); code(err) == "rules_not_readable" {
		t.Errorf("a hidden draft blocks the author: %v", err)
	}
	// a hidden rule that the approval DOES cover still blocks it
	if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: ws.ID, Name: "Live", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}}); err != nil {
		t.Fatal(err)
	}
	v, _ = e.svc.GetGroup(as(ann), ws.ID)
	if _, err := e.svc.ApproveGroup(as(ann), ws.ID, v.Hash, true); code(err) != "rules_not_readable" {
		t.Errorf("a hidden rule under review blocks the approval: %v", err)
	}
}

// R122-04: a dry run checks the same create right as the real call (an editor or a viewer cannot make a workspace object, not even as a trial), and the create audit
// rows say when the object is a workspace object.
func TestDryRunChecksTheCreateRightAndAuditMarksWorkspaceObjects(t *testing.T) {
	e := newEnv(t)
	alice, ed, vic := adminP("A", "alice"), editor("A", "ed", "prom"), viewer("A", "vic")
	req := GroupRequest{Name: "workspace group", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true, DryRun: true}
	if _, err := e.svc.CreateGroup(as(ed), req); code(err) != "forbidden_resource" && code(err) != "insufficient_scope" {
		t.Errorf("an editor's dry run of a workspace group: %v", err)
	}
	req.Shared = false
	if _, err := e.svc.CreateGroup(as(vic), req); err == nil {
		t.Error("a viewer's dry run of a group")
	}
	if _, err := e.svc.CreateGroup(as(ed), req); err != nil {
		t.Errorf("an editor's dry run of an own group is fine: %v", err)
	}
	req.Shared, req.DryRun = true, true
	if g, err := e.svc.CreateGroup(as(alice), req); err != nil || g == nil {
		t.Errorf("an administrator's dry run: %v", err)
	}
	// a dry run of a rule by someone who may not create rules is refused as the real call would be
	g := e.group(alice, "api group")
	if _, err := e.svc.CreateRule(as(vic), RuleRequest{Group: g.ID, Name: "Rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, DryRun: true}); err == nil {
		t.Error("a viewer's dry run of a rule")
	}
	req.DryRun = false
	ws, err := e.svc.CreateGroup(as(alice), req)
	if err != nil {
		t.Fatal(err)
	}
	e.rule(alice, ws, "WsRule", "prom")
	e.aud.mu.Lock()
	defer e.aud.mu.Unlock()
	seen := map[string]bool{}
	for _, r := range e.aud.rows {
		if r.Action == "alerting.group.create" || r.Action == "alerting.rule.create" {
			seen[r.Action+"/"+r.Target] = r.Detail["workspace"] == true
		}
	}
	var ws2, own int
	for k, v := range seen {
		if v {
			ws2++
		} else {
			own++
		}
		_ = k
	}
	if ws2 != 2 || own < 1 {
		t.Errorf("audit rows mark workspace objects: %v", seen)
	}
}

// R122-06 server half: a typed reason with nothing readable left is dropped on purpose, and the schedule says so.
func TestDroppedPauseReasonIsReported(t *testing.T) {
	ee := newEvalEnv(t)
	for reason, dropped := range map[string]bool{"\U0001F642": true, "?!": true, "\u3164": true, "maintenance": false} {
		ee.svc.o.Jobs = pausedJobs{reason: reason, byPerson: true}
		g := ee.group(ee.ed, fmt.Sprintf("api group %d", len(reason)))
		ee.ruleQ(g, "Latency", "q1")
		cur, _ := ee.svc.GetGroup(as(ee.ed), g.ID)
		ap, err := ee.svc.ApproveGroup(as(ee.ed), g.ID, cur.Hash, false)
		if err != nil {
			t.Fatal(err)
		}
		sc := ap.Schedule
		if sc.ReasonDropped != dropped || (dropped && sc.ReasonGiven != "") || (!dropped && sc.ReasonGiven == "") {
			t.Errorf("%q: %+v", reason, sc)
		}
	}
}

// R123-01: the rule dry run checks the same create right as the real call. An editor with write on a workspace group may add private rules but may not make a workspace
// rule: `shared: true` is refused as a dry run and as the real call, and the dry run never stores anything.
func TestRuleDryRunRefusesWhatTheRealCallRefuses(t *testing.T) {
	e := newEnv(t)
	alice, ed := adminP("A", "alice"), editor("A", "ed", "prom")
	ws, err := e.svc.CreateGroup(as(alice), GroupRequest{Name: "workspace group", Interval: Duration(time.Minute), Identity: "si_alert", Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.w.Share(authz.FromTenant(alice), authz.Ref{Tenant: "A", Type: authz.AlertGroupType, ID: ws.ID}, authz.KindUser, "ed", authz.Write); err != nil {
		t.Fatal(err)
	}
	yes := true
	for _, dry := range []bool{true, false} {
		_, err := e.svc.CreateRule(as(ed), RuleRequest{Group: ws.ID, Name: "Workspace rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, Shared: &yes, DryRun: dry})
		if c := code(err); c != "forbidden_resource" && c != "insufficient_scope" {
			t.Errorf("dryRun=%v: an editor's shared rule must be refused, got %v", dry, err)
		}
	}
	if rs, _ := e.svc.ListRules(as(alice), ws.ID); len(rs) != 0 {
		t.Errorf("nothing was stored: %d", len(rs))
	}
	// the same editor's private rule is fine, as a dry run and for real
	for _, dry := range []bool{true, false} {
		if _, err := e.svc.CreateRule(as(ed), RuleRequest{Group: ws.ID, Name: "Own rule", Expr: query("prom"), Condition: Condition{Op: "gt", Value: 5, Reduce: "last"}, DryRun: dry}); err != nil {
			t.Errorf("dryRun=%v: a private rule by a person who may write the group: %v", dry, err)
		}
	}
}
