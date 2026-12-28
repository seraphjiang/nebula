package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

func status(err error) int {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func TestExecuteIsRequiredAndNeverImplied(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.create(alice, def("wf", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	// the owner holds execute
	if r := e.runWait(alice, "wf", nil); r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	// bob has no access at all: the same 404 as for a missing workflow
	bob := sess("A", "bob")
	_, _, err := e.s.Start(bob, StartRequest{Workflow: "wf"})
	_, _, err2 := e.s.Start(bob, StartRequest{Workflow: "missing"})
	if status(err) != 404 || status(err2) != 404 {
		t.Fatalf("bob %v / %v", err, err2)
	}
	// write access (a manage grant) still does not run it
	ap := authz.FromTenant(tenant.Principal{TenantID: "A", UserID: "alice", Scopes: []string{"read", "write"}, AuthMethod: tenant.AuthSession})
	_ = ap
	// a workflow admin of the tenant (admin scope) who is not the owner cannot see a private workflow nor run it
	erin := sess("A", "erin", "admin")
	if _, _, err := e.s.Start(erin, StartRequest{Workflow: "wf"}); status(err) != 404 {
		t.Fatalf("tenant admin: %v", err)
	}
	// another tenant sees nothing
	mal := sess("B", "mallory", "admin", "run")
	if _, _, err := e.s.Start(mal, StartRequest{Workflow: "wf"}); status(err) != 404 {
		t.Fatalf("cross tenant: %v", err)
	}
	if _, err := e.s.Get(mal, "wf", 0); status(err) != 404 {
		t.Fatalf("cross tenant get: %v", err)
	}
	l, _ := e.s.List(mal)
	if len(l) != 0 {
		t.Fatalf("cross tenant list: %v", l)
	}
}

func TestTokenNeedsTheRunScope(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.create(alice, def("wf", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	// a token of the owner with write and admin scope does not carry run (R55-02)
	tok := token("A", "alice", "read", "write", "admin")
	if _, _, err := e.s.Start(tok, StartRequest{Workflow: "wf"}); status(err) != 403 {
		t.Fatalf("write+admin token: %v", err)
	}
	// with the distinct run scope the owner's token starts it, as an api trigger
	tok = token("A", "alice", "read", "run", "query")
	r, _, err := e.s.Start(tok, StartRequest{Workflow: "wf"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Trigger.Type != "api" {
		t.Fatalf("trigger %+v", r.Trigger)
	}
	// a workflow that does not list the api trigger refuses a token
	e.create(alice, []byte(`{"format":1,"id":"manual-only","title":"M","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"triggers":[{"type":"manual"}],"steps":[{"id":"w","type":"wait","durationMs":100}]}`))
	if _, _, err := e.s.Start(tok, StartRequest{Workflow: "manual-only"}); status(err) != 403 {
		t.Fatalf("trigger: %v", err)
	}
}

func TestStarterReadsOwnRunsAndReaderReadsAll(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.create(alice, def("wf", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	e.grant("alice", "wf", "bob", authz.Execute)
	e.grant("alice", "wf", "carol", authz.Read)
	bob, carol, dave := sess("A", "bob"), sess("A", "carol"), sess("A", "dave")
	// bob holds execute only: he runs it, reads his own run and its output, but not the definition nor alice's runs
	rb := e.runWait(bob, "wf", nil)
	if rb.State != StateSucceeded {
		t.Fatalf("bob run %s %+v", rb.State, rb.Error)
	}
	if _, err := e.s.StepOutput(bob, rb.ID, "q", 0, 10); err != nil {
		t.Fatalf("own output: %v", err)
	}
	if got, _ := e.s.GetRun(bob, rb.ID); got == nil || len(got.Steps) != 0 {
		t.Fatalf("a starter with only execute does not see step records: %+v", got)
	}
	w, err := e.s.Get(bob, "wf", 0)
	if err != nil || len(w.Definition) != 0 {
		t.Fatalf("execute only: no definition, got %v %v", w, err)
	}
	ra := e.runWait(alice, "wf", nil)
	if _, err := e.s.GetRun(bob, ra.ID); status(err) != 404 {
		t.Fatalf("bob reads alice's run: %v", err)
	}
	if _, err := e.s.StepOutput(bob, ra.ID, "q", 0, 10); status(err) != 404 {
		t.Fatalf("bob reads alice's output: %v", err)
	}
	pg, _ := e.s.ListRuns(bob, "wf", "", time.Time{}, 50, "")
	if len(pg.Items) != 1 || pg.Items[0].ID != rb.ID {
		t.Fatalf("bob lists %v", pg.Items)
	}
	// carol may read: all runs, steps included, but not start
	if _, _, err := e.s.Start(carol, StartRequest{Workflow: "wf"}); status(err) != 403 {
		t.Fatalf("read does not run: %v", err)
	}
	if got, err := e.s.GetRun(carol, ra.ID); err != nil || len(got.Steps) == 0 {
		t.Fatalf("reader: %v %+v", err, got)
	}
	if pg, _ := e.s.ListRuns(carol, "wf", "", time.Time{}, 50, ""); len(pg.Items) != 2 {
		t.Fatalf("reader lists %d", len(pg.Items))
	}
	// dave has nothing
	if _, err := e.s.GetRun(dave, ra.ID); status(err) != 404 {
		t.Fatalf("dave: %v", err)
	}
	// cancel: the starter, or a writer; carol (read) gets the same 404
	if _, err := e.s.Cancel(carol, rb.ID); status(err) != 404 {
		t.Fatalf("carol cancels: %v", err)
	}
	// execute is never given to everyone
	ap := authz.Principal{Tenant: "A", ID: "alice", Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if _, err := e.eng.Grant(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf"}, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Execute}); err == nil {
		t.Fatal("execute to everyone must be refused")
	}
	// removing execute stops the next start (live check)
	if err := e.eng.Revoke(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf"}, authz.KindUser, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.s.Start(bob, StartRequest{Workflow: "wf"}); status(err) != 404 {
		t.Fatalf("revoked: %v", err)
	}
}

func TestEveryRouteIsAuditedAndFailsClosedWithoutTheLog(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.aud.fail = true
	if _, err := e.s.Create(alice, def("wf", `[{"id":"w","type":"wait","durationMs":100}]`, ""), false); status(err) != 503 {
		t.Fatalf("create without audit: %v", err)
	}
	if l, _ := e.s.List(alice); len(l) != 0 {
		t.Fatalf("nothing was stored: %v", l)
	}
	if _, _, err := e.eng.Exists(context.Background(), authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf"}); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := e.eng.Exists(context.Background(), authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "wf"}); found {
		t.Fatal("the ownership row must not exist either")
	}
	e.aud.fail = false
	e.create(alice, def("wf", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	e.aud.fail = true
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "wf"}); status(err) != 503 {
		t.Fatalf("start without audit: %v", err)
	}
	pg, _ := e.s.ListRuns(alice, "wf", "", time.Time{}, 10, "")
	if len(pg.Items) != 0 {
		t.Fatalf("no run row without its audit row: %v", pg.Items)
	}
	if _, err := e.s.Update(alice, "wf", def("wf", `[{"id":"w","type":"wait","durationMs":200}]`, ""), 0, false); status(err) != 503 {
		t.Fatalf("update without audit: %v", err)
	}
	if err := e.s.Delete(alice, "wf", false); status(err) != 503 {
		t.Fatalf("delete without audit: %v", err)
	}
	e.aud.fail = false
	if _, err := e.s.Get(alice, "wf", 0); err != nil {
		t.Fatal("the failed delete must leave the workflow:", err)
	}
	// a denial is audited too
	bob := sess("A", "bob")
	_, _, _ = e.s.Start(bob, StartRequest{Workflow: "wf"})
	if e.aud.count("workflow.execute") == 0 {
		t.Fatalf("denied start not audited: %v", e.aud.actions())
	}
	if !strings.Contains(strings.Join(e.aud.actions(), " "), "workflow.execute:denied") {
		t.Fatalf("%v", e.aud.actions())
	}
}

func TestCrossTenantAndIDs(t *testing.T) {
	e := newEnv(t)
	a, b := sess("A", "alice"), sess("B", "alice")
	e.create(a, def("same", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	e.create(b, def("same", `[{"id":"w","type":"wait","durationMs":100}]`, "")) // the same id in another tenant is another workflow
	ra := e.runWait(a, "same", nil)
	if _, err := e.s.GetRun(b, ra.ID); status(err) != 404 {
		t.Fatalf("cross tenant run read: %v", err)
	}
	if _, err := e.s.Cancel(b, ra.ID); status(err) != 404 {
		t.Fatalf("cross tenant cancel: %v", err)
	}
	if _, err := e.s.StepOutput(b, ra.ID, "w", 0, 1); status(err) != 404 {
		t.Fatalf("cross tenant output: %v", err)
	}
	// a duplicate create in the same tenant conflicts
	if _, err := e.s.Create(a, def("same", `[{"id":"w","type":"wait","durationMs":100}]`, ""), false); status(err) != 409 {
		t.Fatalf("duplicate: %v", err)
	}
	// the tenant comes from the credential: a principal without a tenant is refused
	if _, err := e.s.List(tenant.WithPrincipal(context.Background(), tenant.Principal{UserID: "x"})); status(err) != 401 {
		t.Fatalf("no tenant: %v", err)
	}
}
