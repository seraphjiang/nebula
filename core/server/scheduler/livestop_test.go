package scheduler

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/svcid"
)

// X35.2f: a run that is already executing is stopped when its job loses authority, whatever the kind, and is never started again.

func TestRunningWorkflowStopsWhenTheAuthorIsGone(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, &Policy{RetryMax: 2, Concurrency: "queue", Missed: "skip", TimeoutMs: 60000})
	r := e.run(alice, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return f.n() == 1 })
	e.people.mu.Lock()
	delete(e.people.m, "A/alice")
	e.people.mu.Unlock()
	e.s.Sweep(context.Background())
	e.s.WaitIdle()
	g := e.state("A", r.ID)
	if g.State != RunCancelled || g.ErrorCode != "authority_lost" || g.ErrorMessage == "" {
		t.Fatalf("%+v", g)
	}
	if cur, _ := e.s.db.getJob(context.Background(), "A", j.ID); cur.State != StatePendingReview {
		t.Fatalf("job %s", cur.State)
	}
	// not started again, not by retry and not by a restart of the sweep
	for i := 0; i < 3; i++ {
		e.s.Sweep(context.Background())
		e.drain()
	}
	if f.n() != 1 {
		t.Fatalf("%d starts", f.n())
	}
	if e.aud.count("run.stopped") != 1 {
		t.Fatalf("%d run.stopped rows", e.aud.count("run.stopped"))
	}
}

func TestRunningRunStopsWhenTheLevelIsRaised(t *testing.T) {
	e := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	var stopped atomic.Bool
	e.s.o.Handlers = map[string]Handler{KindReportRun: HandlerFunc(func(ctx context.Context, _ *Job, _ *Run) (any, error) {
		<-ctx.Done()
		stopped.Store(true)
		return nil, ctx.Err()
	})}
	ed := e.person("A", "ed", "editor")
	j, _ := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r, _, _ := e.s.RunNow(ed, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return e.state("A", r.ID).State == RunRunning })
	e.level = "strict" // approved at standard
	e.s.Sweep(context.Background())
	e.s.WaitIdle()
	if g := e.state("A", r.ID); g.State != RunCancelled || g.ErrorCode != "authority_lost" || !stopped.Load() {
		t.Fatalf("%+v stopped %v", g, stopped.Load())
	}
	if cur, _ := e.s.db.getJob(context.Background(), "A", j.ID); cur.State != StatePendingReview || cur.StateReason != "level_raised" {
		t.Fatalf("%+v", cur)
	}
}

func TestRunningIdentityRunStopsWhenTheIdentityIsRevoked(t *testing.T) {
	e := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	var stopped atomic.Bool
	e.s.o.Handlers = map[string]Handler{KindReportRun: HandlerFunc(func(ctx context.Context, _ *Job, _ *Run) (any, error) {
		<-ctx.Done()
		stopped.Store(true)
		return nil, ctx.Err()
	})}
	ed := e.person("A", "ed", "editor")
	j, err := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}, Datasources: []string{"p"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r, _, err := e.s.RunNow(ed, j.ID, "k1")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Dispatch()
	waitFor(t, func() bool { return e.state("A", r.ID).State == RunRunning })
	// the sweep with the identity in good standing leaves the run alone
	e.s.Sweep(context.Background())
	time.Sleep(20 * time.Millisecond)
	if e.state("A", r.ID).State != RunRunning {
		t.Fatal("a run in good standing was stopped")
	}
	// the identity module refuses from now on: the next sweep (or the hook) stops the run
	fi.mu.Lock()
	fi.deny = &svcid.ErrDenied{Reason: "identity_revoked"}
	fi.mu.Unlock()
	e.s.RecheckJob(context.Background(), "A", j.ID)
	e.s.WaitIdle()
	if g := e.state("A", r.ID); g.State != RunCancelled || g.ErrorCode != "authority_lost" || !stopped.Load() {
		t.Fatalf("%+v", g)
	}
	if cur, _ := e.s.db.getJob(context.Background(), "A", j.ID); cur.State != StatePendingReview || cur.StateReason != "identity_revoked" {
		t.Fatalf("%+v", cur)
	}
}

func TestAnUnavailableIdentityModuleDoesNotStopARun(t *testing.T) {
	e := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	e.s.o.Handlers = map[string]Handler{KindReportRun: HandlerFunc(func(ctx context.Context, _ *Job, _ *Run) (any, error) { <-ctx.Done(); return nil, ctx.Err() })}
	ed := e.person("A", "ed", "editor")
	j, _ := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r, _, _ := e.s.RunNow(ed, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return e.state("A", r.ID).State == RunRunning })
	fi.mu.Lock()
	fi.deny = &svcid.ErrDenied{Reason: "unavailable"}
	fi.mu.Unlock()
	e.s.Sweep(context.Background())
	time.Sleep(20 * time.Millisecond)
	if e.state("A", r.ID).State != RunRunning {
		t.Fatal("a transient failure of the identity module stopped a run")
	}
}
