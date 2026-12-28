package scheduler

import (
	"context"
	"errors"
	"fmt"
	"nebula.dev/nebula/core/server/apierr"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner stands for the workflow module.
type fakeRunner struct {
	mu       sync.Mutex
	starts   []WorkflowStart
	startErr func(n int) error
	outcome  func(n int) WorkflowOutcome
	block    chan struct{}
	cancels  []string
	byKey    map[string]string
	readOnly bool
}

func (f *fakeRunner) Start(_ context.Context, r WorkflowStart) (WorkflowRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, r)
	if f.startErr != nil {
		if err := f.startErr(len(f.starts)); err != nil {
			return WorkflowRef{}, err
		}
	}
	if f.byKey == nil {
		f.byKey = map[string]string{}
	}
	if id, ok := f.byKey[r.Key]; ok {
		return WorkflowRef{ID: id, ReadOnly: f.readOnly}, nil
	}
	id := "wr_" + string(rune('a'+len(f.byKey)))
	f.byKey[r.Key] = id
	return WorkflowRef{ID: id, ReadOnly: f.readOnly}, nil
}

func (f *fakeRunner) Wait(ctx context.Context, _, id string) (WorkflowOutcome, error) {
	if f.block != nil {
		select {
		case <-f.block:
		case <-ctx.Done():
			return WorkflowOutcome{}, ctx.Err()
		}
	}
	f.mu.Lock()
	n := len(f.starts)
	f.mu.Unlock()
	o := WorkflowOutcome{State: "succeeded"}
	if f.outcome != nil {
		o = f.outcome(n)
	}
	o.RunID, o.Workflow = id, "nightly"
	return o, nil
}

func (f *fakeRunner) Cancel(_, id string) {
	f.mu.Lock()
	f.cancels = append(f.cancels, id)
	f.mu.Unlock()
}

func (f *fakeRunner) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.starts) }

// wfJob creates and approves a workflow.run job (author alice, who holds execute).
func wfJob(t *testing.T, e *env, pol *Policy) (*Job, context.Context) {
	t.Helper()
	e.workflow("A", "alice", "nightly", "sha256:wf1")
	alice := e.person("A", "alice", "editor")
	sp := wfSpec("nightly")
	sp.Policy = pol
	j, err := e.s.CreateJob(alice, sp, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ApproveJob(alice, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	j, _ = e.s.db.getJob(context.Background(), "A", j.ID)
	return j, alice
}

func withRunner(f *fakeRunner) envOpt {
	return func(o *Options, _ *env) { o.WorkflowRunner = f }
}

func TestWorkflowRunStartsTheExactVersionAndLinksTheRun(t *testing.T) {
	f := &fakeRunner{}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	r := e.run(alice, j.ID, "k")
	e.drain()
	got := e.state("A", r.ID)
	if got.State != RunSucceeded || f.n() != 1 {
		t.Fatalf("%+v starts %d", got, f.n())
	}
	st := f.starts[0]
	if st.Tenant != "A" || st.Workflow != "nightly" || st.Hash != "sha256:wf1" || st.Job != j.ID || st.JobRun != r.ID || st.Key != r.RunKey+"/1" {
		t.Fatalf("%+v", st)
	}
	if !containsStr(got.ResultSummary, "wr_a") || !containsStr(got.ResultSummary, `"state":"succeeded"`) {
		t.Fatalf("no link to the workflow run: %q", got.ResultSummary)
	}
}

func TestWorkflowRetryOnlyBeforeStartOrWhenItOnlyReads(t *testing.T) {
	// a refusal before any run exists is retried
	f := &fakeRunner{startErr: func(n int) error {
		if n == 1 {
			return &RunnerError{Code: "busy", Message: "too many runs are waiting", Retry: true}
		}
		return nil
	}}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	r := e.run(alice, j.ID, "k")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunQueued || g.ErrorCode != "busy" {
		t.Fatalf("%+v", g)
	}
	e.advance(time.Hour)
	e.drain()
	if g := e.state("A", r.ID); g.State != RunSucceeded || g.Attempt != 2 {
		t.Fatalf("%+v", g)
	}
	// a run that started and failed, with effects, is final whatever the class
	f2 := &fakeRunner{outcome: func(int) WorkflowOutcome {
		return WorkflowOutcome{State: "failed", ErrorClass: "unavailable", ReadOnly: false}
	}}
	e2 := newEnv(t, withRunner(f2))
	j2, a2 := wfJob(t, e2, nil)
	r2 := e2.run(a2, j2.ID, "k")
	for i := 0; i < 3; i++ {
		e2.drain()
		e2.advance(time.Hour)
	}
	if g := e2.state("A", r2.ID); g.State != RunFailed || g.Attempt != 1 || f2.n() != 1 || !containsStr(g.ResultSummary, "wr_a") {
		t.Fatalf("%+v starts %d", g, f2.n())
	}
	// a read only workflow with a transient failure is started again as a new attempt (a new key)
	f3 := &fakeRunner{outcome: func(n int) WorkflowOutcome {
		if n == 1 {
			return WorkflowOutcome{State: "failed", ErrorClass: "unavailable", ReadOnly: true}
		}
		return WorkflowOutcome{State: "succeeded"}
	}}
	e3 := newEnv(t, withRunner(f3))
	j3, a3 := wfJob(t, e3, nil)
	r3 := e3.run(a3, j3.ID, "k")
	e3.drain()
	e3.advance(time.Hour)
	e3.drain()
	if g := e3.state("A", r3.ID); g.State != RunSucceeded || f3.n() != 2 || f3.starts[0].Key == f3.starts[1].Key {
		t.Fatalf("%+v starts %+v", g, f3.starts)
	}
	// a final refusal (workflow edited, delegation gone) is never retried
	f4 := &fakeRunner{startErr: func(int) error { return &RunnerError{Code: "workflow_changed", Message: "edited"} }}
	e4 := newEnv(t, withRunner(f4))
	j4, a4 := wfJob(t, e4, nil)
	r4 := e4.run(a4, j4.ID, "k")
	e4.drain()
	e4.advance(time.Hour)
	e4.drain()
	if g := e4.state("A", r4.ID); g.State != RunFailed || g.ErrorCode != "workflow_changed" || f4.n() != 1 {
		t.Fatalf("%+v", g)
	}
}

func TestWorkflowAuthorityIsCheckedAtEveryAttempt(t *testing.T) {
	f := &fakeRunner{startErr: func(n int) error {
		if n == 1 {
			return &RunnerError{Code: "unavailable", Message: "x", Retry: true}
		}
		return nil
	}}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	r := e.run(alice, j.ID, "k")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunQueued {
		t.Fatalf("%+v", g)
	}
	// while it waits for the retry the author is gone: the next attempt is denied and never reaches the workflow module
	e.people.mu.Lock()
	delete(e.people.m, "A/alice")
	e.people.mu.Unlock()
	e.advance(time.Hour)
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunDenied || f.n() != 1 {
		t.Fatalf("%+v starts %d", g, f.n())
	}
	if jb, _ := e.s.db.getJob(context.Background(), "A", j.ID); jb.State != StatePendingReview {
		t.Fatalf("job %s", jb.State)
	}
}

func TestWorkflowEditedAfterApprovalNeverRunsUnderTheOldApproval(t *testing.T) {
	f := &fakeRunner{}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	e.wf.set("A", "nightly", "sha256:wf2") // an edit after approval
	r := e.run(alice, j.ID, "k")
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunDenied || g.Reason != "binding_changed" || f.n() != 0 {
		t.Fatalf("%+v starts %d", g, f.n())
	}
}

func TestWorkflowJobApprovedAtAWeakerLevelIsPendedWhenTheLevelRises(t *testing.T) {
	f := &fakeRunner{}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	e.level = "hardened"
	r := e.run(alice, j.ID, "k")
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunDenied || g.Reason != "level_raised" || f.n() != 0 {
		t.Fatalf("%+v", g)
	}
	if jb, _ := e.s.db.getJob(context.Background(), "A", j.ID); jb.State != StatePendingReview {
		t.Fatalf("%s", jb.State)
	}
}

func TestWorkflowRunIsCancelledWithItsSchedulerRun(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, &Policy{RetryMax: 0, Concurrency: "forbid", Missed: "skip", TimeoutMs: 60000})
	r := e.run(alice, j.ID, "k")
	e.s.Dispatch()
	waitFor(t, func() bool { return e.state("A", r.ID).State == RunRunning })
	// an occurrence that finds the job busy is skipped while the workflow run is going
	r2 := e.run(alice, j.ID, "k2")
	if r2.State != RunSkipped || r2.Reason != "overlap" {
		t.Fatalf("%+v", r2)
	}
	if _, err := e.s.CancelRun(alice, r.ID); err != nil {
		t.Fatal(err)
	}
	e.s.WaitIdle()
	if g := e.state("A", r.ID); g.State != RunCancelled {
		t.Fatalf("%+v", g)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cancels) != 1 {
		t.Fatalf("the workflow run kept going: %v", f.cancels)
	}
}

func TestWorkflowKindWithoutARunnerPausesTheJob(t *testing.T) {
	e := newEnv(t)
	j, alice := wfJob(t, e, nil)
	r := e.run(alice, j.ID, "k")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunDenied || g.Reason != "kind_missing" {
		t.Fatalf("%+v", g)
	}
}

// R83-01: a run that started and has effects is not started again when it is cut off at the job's time limit.
func TestTimeoutAfterStartIsFinalForAWorkflowWithEffects(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})} // never released: the attempt ends at the job's time limit
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, &Policy{RetryMax: 2, Concurrency: "forbid", Missed: "skip", TimeoutMs: 1000})
	r := e.run(alice, j.ID, "k")
	e.s.Dispatch()
	e.s.WaitIdle()
	g := e.state("A", r.ID)
	if g.State != RunTimedOut || g.ErrorCode != "timeout" || g.Attempt != 1 {
		t.Fatalf("%+v", g)
	}
	for i := 0; i < 3; i++ {
		e.advance(time.Hour)
		e.drain()
	}
	if f.n() != 1 {
		t.Fatalf("started %d workflow runs", f.n())
	}
	f.mu.Lock()
	if len(f.cancels) != 1 {
		t.Fatalf("the timed out run was not stopped: %v", f.cancels)
	}
	f.mu.Unlock()
	// a workflow that only reads is retried after a timeout, as a new run
	f2 := &fakeRunner{block: make(chan struct{}), readOnly: true}
	e2 := newEnv(t, withRunner(f2))
	j2, a2 := wfJob(t, e2, &Policy{RetryMax: 2, Concurrency: "forbid", Missed: "skip", TimeoutMs: 1000})
	r2 := e2.run(a2, j2.ID, "k")
	e2.s.Dispatch()
	e2.s.WaitIdle()
	if g := e2.state("A", r2.ID); g.State != RunQueued || g.ErrorCode != "timeout" || f2.n() != 1 {
		t.Fatalf("%+v starts %d", g, f2.n())
	}
}

// R84-01: the time limit of a workflow.run job follows the run limit of its workflow, is part of the approved hash, and a shorter explicit one is refused.
func TestWorkflowJobTimeoutFollowsTheWorkflowRunLimit(t *testing.T) {
	e := newEnv(t, withRunner(&fakeRunner{}))
	e.workflow("A", "alice", "nightly", "sha256:wf1")
	e.wf.setRuntime("A", "nightly", 30*time.Minute)
	alice := e.person("A", "alice", "editor")
	j, err := e.s.CreateJob(alice, wfSpec("nightly"), false)
	if err != nil {
		t.Fatal(err)
	}
	if want := (30*time.Minute + workflowTimeoutGrace).Milliseconds(); j.Policy.TimeoutMs != want {
		t.Fatalf("timeout %d, want %d", j.Policy.TimeoutMs, want)
	}
	// a shorter explicit limit is a 422 that names both numbers
	sp := wfSpec("nightly")
	sp.Policy = &Policy{TimeoutMs: 600000}
	_, err = e.s.CreateJob(alice, sp, false)
	if status(err) != 422 || !strings.Contains(fmt.Sprint(errDetail(err)), "600000") || !strings.Contains(fmt.Sprint(errDetail(err)), "1800000") {
		t.Fatalf("want 422 naming both, got %v", err)
	}
	// a longer explicit one is kept, within the ceiling of the kind
	sp.Policy = &Policy{TimeoutMs: 2 * 3600 * 1000}
	if j2, err := e.s.CreateJob(alice, sp, false); err != nil || j2.Policy.TimeoutMs != 2*3600*1000 {
		t.Fatalf("%v", err)
	}
	// the limit is in the hash the person approves
	h := j.Hash
	j.Policy.TimeoutMs = 1000000
	if HashJob(j, j.WorkflowHash) == h {
		t.Fatal("the time limit is not part of the job hash")
	}
	j.Policy.TimeoutMs = (30*time.Minute + workflowTimeoutGrace).Milliseconds()
	// other kinds keep the 15 minute ceiling
	hb := JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "0 3 * * *"}}, Policy: &Policy{TimeoutMs: 3600000}}
	if _, err := e.s.CreateJob(alice, hb, false); status(err) != 422 {
		t.Fatalf("a heartbeat with a one hour limit: %v", err)
	}
	// approving works and the approved job still passes the authority check at the next run
	if _, err := e.s.ApproveJob(alice, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r := e.run(alice, j.ID, "k")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunSucceeded {
		t.Fatalf("%+v", g)
	}
}

// R84-02: a run stopped because the server stops is cancelled (server stopped), not failed.
func TestRunStoppedByShutdownIsCancelledNotFailed(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	r := e.run(alice, j.ID, "k")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	e.s.attempt(ctx, &runCtl{cancel: cancel, tenant: "A", job: j.ID}, &pend{tenant: "A", runID: r.ID, jobID: j.ID})
	g := e.state("A", r.ID)
	if g.State != RunCancelled || g.ErrorCode != "server_stopped" {
		t.Fatalf("%+v", g)
	}
	if !strings.Contains(reasonForTest(g), "stopped") {
		t.Fatalf("no plain reason: %+v", g)
	}
}

func reasonForTest(r *Run) string { return r.ErrorMessage }

func errDetail(err error) string {
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		return ""
	}
	var b strings.Builder
	for _, d := range ae.Details {
		b.WriteString(d.Path + ": " + d.Issue + "\n")
	}
	return b.String()
}

// R85-02: a workflow edited after the job was made must not make the job impossible to approve: the view carries the hash approval checks now.
func TestJobOfAnEditedWorkflowCanBeApprovedWithTheViewHash(t *testing.T) {
	e := newEnv(t, withRunner(&fakeRunner{}))
	e.workflow("A", "alice", "nightly", "sha256:wf1")
	e.wf.setRuntime("A", "nightly", time.Minute)
	alice := e.person("A", "alice", "editor")
	j, err := e.s.CreateJob(alice, wfSpec("nightly"), false)
	if err != nil {
		t.Fatal(err)
	}
	if v := e.s.view(alice, j, false); v.WorkflowChanged || v.Hash != j.Hash {
		t.Fatalf("unchanged workflow: %+v", v)
	}
	e.wf.set("A", "nightly", "sha256:wf2")
	e.wf.setRuntime("A", "nightly", 45*time.Minute)
	stale, err := e.s.GetJob(alice, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	v := e.s.view(alice, stale, false)
	if !v.WorkflowChanged || v.Hash == stale.Hash || v.Policy.TimeoutMs != (45*time.Minute+workflowTimeoutGrace).Milliseconds() {
		t.Fatalf("view: %+v", v)
	}
	_, err = e.s.ApproveJob(alice, j.ID, stale.Hash)
	if status(err) != 409 || !strings.Contains(errDetail(err), v.Hash) {
		t.Fatalf("old hash: want 409 naming the current hash, got %v / %q", err, errDetail(err))
	}
	got, err := e.s.ApproveJob(alice, j.ID, v.Hash)
	if err != nil || got.State != StateActive || got.WorkflowHash != "sha256:wf2" {
		t.Fatalf("%v %+v", err, got)
	}
}
