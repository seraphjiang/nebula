package main

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
)

type fakeSignaler struct {
	mu    sync.Mutex
	calls []map[string]any
	names []string
}

func (f *fakeSignaler) Signal(_ context.Context, tn, name, template string, vars map[string]any, about string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, tn+"|"+name+"|"+template)
	f.calls = append(f.calls, vars)
	return 1
}

func TestSchedulerLagSignalSendsTheClosedTemplateOnlyForLateStates(t *testing.T) {
	f := &fakeSignaler{}
	fn := schedulerLagSignal(func() lagSignaler { return f })
	fn("A", scheduler.LagOK, scheduler.LagHealth{State: scheduler.LagWarning, LagSeconds: 1500})
	fn("A", scheduler.LagWarning, scheduler.LagHealth{State: scheduler.LagOK})
	fn("B", scheduler.LagOK, scheduler.LagHealth{State: scheduler.LagFailed, LagSeconds: 4000})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := len(f.names)
		f.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.names) != 2 {
		t.Fatalf("%v", f.names)
	}
	seen := map[string]bool{f.names[0]: true, f.names[1]: true}
	if !seen["A|scheduler_lag|system.scheduler_lag"] || !seen["B|scheduler_lag|system.scheduler_lag"] {
		t.Fatalf("%v", f.names)
	}
	for _, v := range f.calls { // only the numbers and a path, no job name
		if len(v) != 2 || v["link"] != "/jobs" {
			t.Fatalf("%v", v)
		}
	}
	// no notification service: nothing happens and nothing panics
	schedulerLagSignal(func() lagSignaler { return nil })("A", "", scheduler.LagHealth{State: scheduler.LagFailed})
}

func TestNoSchedulerIsNeverDegradedOrRechecked(t *testing.T) {
	old := currentScheduler
	currentScheduler = nil
	defer func() { currentScheduler = old }()
	if schedulerLagDegraded() {
		t.Fatal("degraded without a scheduler")
	}
	recheckSchedulerTenant("A") // must not panic
}

// R89-03: the unauthenticated /healthz status is shared by every workspace. A condition that belongs to one workspace (its failing system
// channel, its late clock) is read on an authenticated route, so the Degraded hook of the server may name only instance wide sources.
func TestHealthzDegradedHookNamesOnlyInstanceWideSources(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(src), "Degraded: func() bool {")
	if i < 0 {
		t.Fatal("the Degraded hook moved; update this guard")
	}
	hook := string(src)[i : i+strings.Index(string(src)[i:], "}, BasePath")]
	for _, banned := range []string{"currentNotify", "DegradedAny", "LagOverall", "LagHealth"} {
		if strings.Contains(hook, banned) {
			t.Fatalf("/healthz degraded hook reads a per workspace condition (%s)", banned)
		}
	}
	if !strings.Contains(hook, "schedulerLagDegraded()") || !strings.Contains(hook, "cfg.Degraded()") {
		t.Fatalf("unexpected hook: %s", hook)
	}
}
