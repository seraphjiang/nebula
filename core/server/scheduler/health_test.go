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
