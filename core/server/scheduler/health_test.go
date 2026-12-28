package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"
)

// X35.7d: a silent provider is found by the core's own sweep, with no help from the provider or from a job.
func TestSilentProviderRaisesTheLagStatesAndRecovers(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	var mu sync.Mutex
	var seen []string
	e.s.o.OnHealth = func(tn, from string, now LagHealth) {
		mu.Lock()
		seen = append(seen, tn+":"+from+">"+now.State)
		mu.Unlock()
	}
	ctx := context.Background()
	e.s.Sweep(ctx)
	kid, sec := e.issue("A", "mock")
	step := func(d time.Duration) {
		for i := 0; i < int(d/time.Minute); i++ {
			e.advance(time.Minute)
			e.s.Sweep(ctx)
		}
	}
	// the clock delivers for a while
	for i := 0; i < 3; i++ {
		e.advance(10 * time.Minute)
		at := e.now().Truncate(10 * time.Minute)
		if _, err := e.trigger("A", kid, sec, j.ID, at, "10.0.0.1"); err != nil {
			t.Fatal(err)
		}
		e.s.Sweep(ctx)
	}
	if h := e.s.LagHealth("A"); h.State != LagOK || h.LagSeconds != 0 {
		t.Fatalf("%+v", h)
	}
	// then it goes silent: the lag counts from the first occurrence nobody delivered; warning after 2 intervals, failed 5 minutes later
	step(18 * time.Minute)
	if h := e.s.LagHealth("A"); h.State != LagOK {
		t.Fatalf("too early: %+v", h)
	}
	step(15 * time.Minute)
	if h := e.s.LagHealth("A"); h.State != LagWarning || h.Jobs != 1 {
		t.Fatalf("want a warning: %+v", h)
	}
	step(10 * time.Minute)
	if h := e.s.LagHealth("A"); h.State != LagFailed || h.LagSeconds < 25*60 || e.s.LagOverall().State != LagFailed {
		t.Fatalf("want failed: %+v", h)
	}
	// it comes back and delivers the next occurrence (an older one was already run by the core's catch up)
	e.advance(10 * time.Minute)
	at := e.now().Truncate(10 * time.Minute)
	if _, err := e.trigger("A", kid, sec, j.ID, at, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	e.s.Sweep(ctx)
	if h := e.s.LagHealth("A"); h.State != LagOK {
		t.Fatalf("%+v", h)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 2 || seen[len(seen)-1] != "A:scheduler_down>ok" {
		t.Fatalf("transitions %v", seen)
	}
	for _, s := range seen { // a state change is told once, not at every sweep
		if s == "A:ok>ok" {
			t.Fatal(s)
		}
	}
}

func TestAPausedJobIsNotLate(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	ctx := context.Background()
	e.s.Sweep(ctx)
	if _, err := e.s.PauseJob(a, j.ID, e.now().Add(20*time.Hour), "maintenance"); err != nil {
		t.Fatal(err)
	}
	e.advance(26 * time.Hour) // the 03:00 occurrence passes during the pause
	e.s.Sweep(ctx)
	e.s.Sweep(ctx)
	if h := e.s.LagHealth("A"); h.State != LagOK {
		t.Fatalf("%+v", h)
	}
}

func TestMetricsCountFailedDeniedAndMissed(t *testing.T) {
	h := HandlerFunc(func(context.Context, *Job, *Run) (any, error) { return nil, Permanent("boom", "it failed") })
	e := newEnv(t, withHandler(h))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	e.run(a, j.ID, "k1")
	e.drain()
	if m := e.s.Metrics("A"); m.RunsFailed != 1 || m.RunsDenied != 0 {
		t.Fatalf("%+v", m)
	}
	if m := e.s.Metrics("B"); m != (Metrics{}) {
		t.Fatalf("another tenant sees counts: %+v", m)
	}
	// occurrences nobody delivered
	e.advance(3 * time.Hour)
	e.s.Sweep(context.Background())
	e.drain()
	if m := e.s.Metrics("A"); m.OccurrencesMissed == 0 {
		t.Fatalf("%+v", m)
	}
}

func TestRecheckTenantStopsOnlyRunsOfThatTenant(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, &Policy{RetryMax: 0, Concurrency: "queue", Missed: "skip", TimeoutMs: 60000})
	r := e.run(alice, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return f.n() == 1 })
	e.people.mu.Lock()
	delete(e.people.m, "A/alice")
	e.people.mu.Unlock()
	e.s.RecheckTenant(context.Background(), "B") // another workspace: nothing happens
	time.Sleep(20 * time.Millisecond)
	if e.state("A", r.ID).State != RunRunning {
		t.Fatal("a recheck of another workspace stopped the run")
	}
	e.s.RecheckTenant(context.Background(), "A")
	e.s.WaitIdle()
	if g := e.state("A", r.ID); g.State != RunCancelled || g.ErrorCode != "authority_lost" {
		t.Fatalf("%+v", g)
	}
}

// R89-03: the lag of one workspace is its own; only a clock that is late for every workspace with scheduled jobs is an instance condition.
func TestOnlyAnInstanceWideLagIsInstanceWide(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	b := e.person("B", "bob", "editor")
	ja := e.heartbeat(a, "*/10 * * * *")
	jb := e.heartbeat(b, "*/10 * * * *")
	ctx := context.Background()
	e.s.Sweep(ctx)
	kidB, secB := e.issue("B", "mock")
	for i := 0; i < 50; i++ { // B's clock delivers, A's is silent
		e.advance(time.Minute)
		if e.now().Minute()%10 == 0 {
			if _, err := e.trigger("B", kidB, secB, jb.ID, e.now().Truncate(time.Minute), "10.0.0.1"); err != nil {
				t.Fatal(err)
			}
		}
		e.s.Sweep(ctx)
	}
	if h := e.s.LagHealth("A"); h.State == LagOK {
		t.Fatalf("A should be late: %+v", h)
	}
	if h := e.s.LagHealth("B"); h.State != LagOK {
		t.Fatalf("B delivers: %+v", h)
	}
	if e.s.LagInstanceWide() {
		t.Fatal("one workspace's lag was taken for an instance condition")
	}
	_ = ja
	// now B goes silent too
	for i := 0; i < 50; i++ {
		e.advance(time.Minute)
		e.s.Sweep(ctx)
	}
	if !e.s.LagInstanceWide() {
		t.Fatalf("every workspace is late: A %+v B %+v", e.s.LagHealth("A"), e.s.LagHealth("B"))
	}
}
