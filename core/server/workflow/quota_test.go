package workflow

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
)

func TestConcurrencyQueueAndRefusal(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) {
		l.MaxPerTenant = 2
		l.MaxPerStarter = 10
		l.MaxQueued = 3
		l.QueueTimeout = 400 * time.Millisecond
	})
	ctx := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	for i := 0; i < 8; i++ {
		e.create(ctx, def(fmt.Sprintf("w%d", i), `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, ""))
	}
	var ids []string
	for i := 0; i < 5; i++ { // 2 run, 3 wait
		r, _, err := e.s.Start(ctx, StartRequest{Workflow: fmt.Sprintf("w%d", i)})
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		ids = append(ids, r.ID)
	}
	if _, _, err := e.s.Start(ctx, StartRequest{Workflow: "w5"}); status(err) != 429 {
		t.Fatalf("a full queue refuses the start: %v", err)
	}
	waitFor(t, "two running", func() bool {
		n := 0
		for _, id := range ids {
			if r, _ := e.s.GetRun(ctx, id); r != nil && r.State == StateRunning {
				n++
			}
		}
		return n == 2
	})
	// queued runs that wait too long end as unavailable with a plain message; the admitted ones are unaffected
	countUnavail := func() int {
		n := 0
		for _, id := range ids[2:] {
			r, _ := e.s.GetRun(ctx, id)
			if r != nil && r.State == StateFailed && r.Error != nil && r.Error.Class == ClassUnavailable && r.Error.Code == "queue_timeout" {
				n++
			}
		}
		return n
	}
	// wait for the condition (the queue timeout, 400 ms, fires late on a loaded box) instead of a fixed sleep
	waitFor(t, "the three queued runs time out", func() bool { return countUnavail() == 3 })
	unavail := countUnavail()
	if unavail != 3 {
		t.Fatalf("queue timeouts: %d", unavail)
	}
	close(gate)
	for _, id := range ids[:2] {
		if r := e.waitTerminal(ctx, id); r.State != StateSucceeded {
			t.Fatalf("admitted run: %s %+v", r.State, r.Error)
		}
	}
}

func TestQueuedRunsStartInOrderWhenASlotFrees(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) { l.MaxPerTenant = 1; l.MaxPerStarter = 10 })
	ctx := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	e.create(ctx, def("a", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, ""))
	e.create(ctx, def("b", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"y"}]`, ""))
	r1, _, _ := e.s.Start(ctx, StartRequest{Workflow: "a"})
	r2, _, _ := e.s.Start(ctx, StartRequest{Workflow: "b"})
	if got, _ := e.s.GetRun(ctx, r2.ID); got.State != StateQueued {
		t.Fatalf("second run %s", got.State)
	}
	close(gate)
	e.waitTerminal(ctx, r1.ID)
	if r := e.waitTerminal(ctx, r2.ID); r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
}

func TestPerDefinitionConcurrencyAndDailyQuota(t *testing.T) {
	e := newEnv(t)
	ctx := sess("A", "alice")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	e.create(ctx, def("one", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, ""))
	r1, _, _ := e.s.Start(ctx, StartRequest{Workflow: "one"})
	r2, _, _ := e.s.Start(ctx, StartRequest{Workflow: "one"})
	e.waitState(ctx, r1.ID, StateRunning)
	if got, _ := e.s.GetRun(ctx, r2.ID); got.State != StateQueued {
		t.Fatalf("run.concurrency defaults to 1: %s", got.State)
	}
	close(gate)
	e.waitTerminal(ctx, r2.ID)
	e.setLimits(func(l *Limits) { l.RunsPerDay = 2 })
	if _, _, err := e.s.Start(ctx, StartRequest{Workflow: "one"}); status(err) != 429 {
		t.Fatalf("daily quota: %v", err)
	}
	// an operator ceiling wins over the definition
	e.setLimits(func(l *Limits) { l.RunsPerDay = 1000; l.MaxRuntime = 300 * time.Millisecond })
	e.be.queryFn = func(c context.Context, _ query.Request) (*query.Result, error) {
		<-c.Done()
		return nil, c.Err()
	}
	r3 := e.runWait(ctx, "one", nil)
	if r3.State != StateTimedOut || r3.Error.Class != ClassTimeout {
		t.Fatalf("the ceiling is lower than the definition's maxRuntimeMs: %s %+v", r3.State, r3.Error)
	}
}

func TestRestartFailsRunsInProgress(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t)
	_ = e
	d, err := openDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := sess("A", "alice")
	now := time.Now()
	for i, st := range []string{StateQueued, StateStarting, StateRunning, StateSucceeded} {
		r := &Run{ID: fmt.Sprintf("r_%d", i), Workflow: RunWorkflow{ID: "wf", Version: 1, Hash: "h"}, State: st, CreatedAt: now, starter: "alice", Identity: RunIdentity{Kind: "user"}, Trigger: RunTrigger{Type: "manual"}}
		if err := d.insertRun(ctx, "A", r, "", "ph", ""); err != nil {
			t.Fatal(err)
		}
		_ = d.upsertStep(ctx, "A", r.ID, &StepRecord{Key: "s", StepID: "s", State: "running"})
	}
	d.Close()
	aud := &fakeAudit{}
	s, err := Open(dir, Options{Audit: aud})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for id, want := range map[string][2]string{"r_0": {StateFailed, ClassUnavailable}, "r_1": {StateFailed, ClassExecutorLost}, "r_2": {StateFailed, ClassExecutorLost}, "r_3": {StateSucceeded, ""}} {
		r, err := s.db.getRun(ctx, "A", id)
		if err != nil {
			t.Fatal(err)
		}
		cls := ""
		if r.Error != nil {
			cls = r.Error.Class
		}
		if r.State != want[0] || cls != want[1] {
			t.Errorf("%s: %s %+v, want %v", id, r.State, r.Error, want)
		}
	}
	if aud.count("workflow.run.finish") != 3 {
		t.Fatalf("each interrupted run is audited: %v", aud.actions())
	}
	st, _ := s.db.listSteps(ctx, "A", "r_2", false)
	if st[0].State != "failed" {
		t.Fatalf("step %+v", st)
	}
}

func TestOnlyLegalStateTransitions(t *testing.T) {
	states := []string{StatePaused, StateQueued, StateStarting, StateRunning, StateSucceeded, StateFailed, StateCancelled, StateTimedOut, StateLimitExceeded}
	for _, from := range states {
		for _, to := range states {
			ok := CanMove(from, to)
			if Terminal(from) && ok {
				t.Errorf("%s is terminal but moves to %s", from, to)
			}
			if from == to && ok {
				t.Errorf("%s -> %s", from, to)
			}
			if to == StateRunning && from != StateStarting && ok {
				t.Errorf("only starting becomes running, not %s", from)
			}
			if to == StateStarting && from != StateQueued && ok {
				t.Errorf("only queued starts, not %s", from)
			}
		}
	}
	// the store enforces them: a terminal run cannot be moved again
	e := newEnv(t)
	ctx := sess("A", "alice")
	e.create(ctx, def("wf", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	r := e.runWait(ctx, "wf", nil)
	if moved, _ := e.s.db.markState(ctx, "A", r.ID, []string{StateRunning}, StateFailed, nil, time.Now()); moved {
		t.Fatal("a finished run moved")
	}
	var _ sql.NullString
	var _ = connector.TypeJSON
}
