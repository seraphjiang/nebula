package workflow

import (
	"context"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/authz"
)

func TestWorkflowCallRunsTheChildAsTheSameIdentity(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.create(alice, []byte(`{"format":1,"id":"child","title":"C","params":{"x":{"type":"number","default":1}},"run":{"as":{"kind":"user"},"maxRuntimeMs":30000},
	 "steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}],"outputs":{"x":"${params.x}"}}`))
	e.create(alice, []byte(`{"format":1,"id":"parent","title":"P","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},
	 "steps":[{"id":"c","type":"workflow.call","workflow":"child","args":{"x":42}}],"outputs":{"got":"${steps.c.output.output.x}"}}`))
	r := e.runWait(alice, "parent", nil)
	if r.State != StateSucceeded || !strings.Contains(string(r.Output), `"got":42`) {
		t.Fatalf("%s %+v %s", r.State, r.Error, r.Output)
	}
	pg, _ := e.s.ListRuns(alice, "child", "", time.Time{}, 10, "")
	if len(pg.Items) != 1 || pg.Items[0].Parent != r.ID || pg.Items[0].Trigger.Type != "workflow.call" {
		t.Fatalf("child runs: %+v", pg.Items)
	}
	if e.be.principal[0].UserID != "alice" {
		t.Fatalf("the child ran as %+v", e.be.principal[0])
	}
	// execute is checked on the child: bob may run the parent but not call a child he cannot execute
	e.grant("alice", "parent", "bob", authz.Execute)
	bob := sess("A", "bob")
	r = e.runWait(bob, "parent", nil)
	if r.State != StateFailed || r.Error.Class != ClassDenied {
		t.Fatalf("bob: %s %+v", r.State, r.Error)
	}
	e.grant("alice", "child", "bob", authz.Execute)
	if r := e.runWait(bob, "parent", nil); r.State != StateSucceeded {
		t.Fatalf("bob with execute on the child: %s %+v", r.State, r.Error)
	}
}

func TestCancelRunningAndQueued(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) { l.MaxPerTenant = 1 })
	alice := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	defer close(gate)
	e.create(alice, def("a", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, ""))
	e.create(alice, def("b", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"y"}]`, ""))
	r1, _, _ := e.s.Start(alice, StartRequest{Workflow: "a"})
	r2, _, _ := e.s.Start(alice, StartRequest{Workflow: "b"})
	e.waitState(alice, r1.ID, StateRunning)
	c2, err := e.s.Cancel(alice, r2.ID) // queued: cancelled at once
	if err != nil || c2.State != StateCancelled {
		t.Fatalf("%v %+v", err, c2)
	}
	c1, err := e.s.Cancel(alice, r1.ID)
	if err != nil || c1.State != StateCancelled {
		t.Fatalf("%v %+v", err, c1)
	}
	if again, err := e.s.Cancel(alice, r1.ID); err != nil || again.State != StateCancelled {
		t.Fatalf("cancel is idempotent: %v %+v", err, again)
	}
	var _ = context.Background
}

func TestDeleteCancelsRunsAndRemovesTheWorkflow(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	defer close(gate)
	e.create(alice, def("a", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, ""))
	r, _, _ := e.s.Start(alice, StartRequest{Workflow: "a"})
	e.waitState(alice, r.ID, StateRunning)
	if err := e.s.Delete(alice, "a", false); err != nil {
		t.Fatal(err)
	}
	if got := e.waitTerminal(alice, r.ID); got.State != StateCancelled {
		t.Fatalf("%s", got.State)
	}
	if _, err := e.s.Get(alice, "a", 0); status(err) != 404 {
		t.Fatalf("%v", err)
	}
	if _, _, err := e.s.Start(alice, StartRequest{Workflow: "a"}); status(err) != 404 {
		t.Fatalf("%v", err)
	}
}

func TestUpdateKeepsVersionsAndChecksIfMatch(t *testing.T) {
	e := newEnv(t)
	alice := sess("A", "alice")
	e.create(alice, def("a", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	w2, err := e.s.Update(alice, "a", def("a", `[{"id":"w","type":"wait","durationMs":200}]`, ""), 1, false)
	if err != nil || w2.Version != 2 {
		t.Fatalf("%v %+v", err, w2)
	}
	if _, err := e.s.Update(alice, "a", def("a", `[{"id":"w","type":"wait","durationMs":300}]`, ""), 1, false); status(err) != 409 {
		t.Fatalf("stale If-Match: %v", err)
	}
	old, err := e.s.Get(alice, "a", 1)
	if err != nil || !strings.Contains(string(old.Definition), `"durationMs":100`) {
		t.Fatalf("version 1: %v %+v", err, old)
	}
	// a run pins the version it started with
	r, _, _ := e.s.Start(alice, StartRequest{Workflow: "a", Version: 1})
	if r.Workflow.Version != 1 {
		t.Fatalf("%+v", r.Workflow)
	}
	// the id cannot change, a bad document is a validation error with codes
	if _, err := e.s.Update(alice, "a", def("b", `[{"id":"w","type":"wait","durationMs":100}]`, ""), 0, false); status(err) != 422 {
		t.Fatalf("%v", err)
	}
	_, err = e.s.Create(alice, []byte(`{"format":1,"id":"bad","title":"x","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"a","type":"shell"}]}`), false)
	if status(err) != 422 || !strings.Contains(err.Error(), "validation") {
		t.Fatalf("%v", err)
	}
	if _, err := e.s.ValidateDoc(alice, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	var _ = time.Now
}
