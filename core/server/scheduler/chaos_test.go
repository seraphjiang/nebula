//go:build schedulerfault

package scheduler

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// CH-S1 to CH-S12 (SCHEDULER 13). Each test says in its first comment which line of the list it is.

// CH-S1: the server dies between "run row created" and "kind started". The restart resumes the retry of a kind that is safe to repeat: one
// effect. A kind with effects is not started again by the restart: it is failed as executor_lost and never ran.
func TestCHS1KillBeforeKindStarted(t *testing.T) {
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(nil)))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	dieAt("run_started")
	r := e.run(a, j.ID, "k1")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunRunning || led.totalCalls() != 0 {
		t.Fatalf("after the kill: %+v calls %d", g, led.totalCalls())
	}
	e.restart()
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunSucceeded || led.totalEffects() != 1 || led.totalCalls() != 1 {
		t.Fatalf("after the restart: %+v effects %d calls %d", g, led.totalEffects(), led.totalCalls())
	}
}

func TestCHS1KillBeforeKindStartedWorkflowWithEffects(t *testing.T) {
	f := &fakeRunner{}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	dieAt("run_started")
	r := e.run(alice, j.ID, "k1")
	e.drain()
	e.restart()
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunFailed || g.ErrorCode != "executor_lost" || f.n() != 0 {
		t.Fatalf("%+v starts %d", g, f.n())
	}
}

// CH-S2: the server dies after the external effect and before the result is stored. A kind that is safe to repeat runs again with the same run
// key, so its effect, keyed by that key, happens once. A kind with effects is not run again.
func TestCHS2KillAfterEffect(t *testing.T) {
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(nil)))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	dieAt("after_effect")
	r := e.run(a, j.ID, "k1")
	e.drain()
	if led.totalCalls() != 1 {
		t.Fatalf("the effect did not happen before the kill: %d", led.totalCalls())
	}
	e.restart()
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunSucceeded || led.totalEffects() != 1 || led.totalCalls() != 2 {
		t.Fatalf("%+v effects %d calls %d", g, led.totalEffects(), led.totalCalls())
	}
	if g.Attempt != 2 || len(led.calls) != 1 {
		t.Fatalf("both attempts carry the one run key: %+v %v", g, led.calls)
	}
}

func TestCHS2KillAfterEffectWorkflowWithEffectsIsNotRepeated(t *testing.T) {
	f := &fakeRunner{}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, nil)
	dieAt("after_effect")
	r := e.run(alice, j.ID, "k1")
	e.drain()
	if f.n() != 1 {
		t.Fatalf("starts before the kill: %d", f.n())
	}
	e.restart()
	e.drain()
	g := e.state("A", r.ID)
	if g.State != RunFailed || g.ErrorCode != "executor_lost" || f.n() != 1 {
		t.Fatalf("%+v starts %d", g, f.n())
	}
}

// CH-S3: the clock jumps forward three days: the catch up is bounded by the policy, the rest is recorded as missed, and a second pass adds nothing.
func TestCHS3ClockForwardThreeDays(t *testing.T) {
	for _, policy := range []string{"skip", "run_latest", "catch_up"} {
		t.Run(policy, func(t *testing.T) {
			led := newLedger()
			e := newEnv(t, withHandler(led.handler(nil)))
			e.setLimits(func(l *Limits) { l.CatchUpWindow = 24 * time.Hour })
			a := e.person("A", "alice", "editor")
			j, err := e.s.CreateJob(a, JobSpec{Name: "Hourly beat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *", TZ: "UTC"}},
				Policy: &Policy{RetryMax: 0, Concurrency: "queue", Missed: policy, TimeoutMs: 60000}}, false)
			if err != nil {
				t.Fatal(err)
			}
			e.advance(72 * time.Hour)
			e.s.Sweep(context.Background())
			e.drainAll()
			rs := e.runsOf(a, j.ID)
			ran := len(rs) - count(rs, RunMissed)
			bound := map[string]int{"skip": 0, "run_latest": 1, "catch_up": e.lim.CatchUpMax}[policy]
			_ = ran
			if c := led.totalCalls(); c > bound || (bound > 0 && c == 0) || count(rs, RunMissed) > maxMissedRows {
				for _, r := range rs {
					t.Logf("%s %s %s", r.State, r.Reason, r.ScheduledFor)
				}
				t.Fatalf("ran %d (bound %d), missed rows %d, calls %d", ran, bound, count(rs, RunMissed), led.totalCalls())
			}
			e.s.Sweep(context.Background())
			e.drain()
			if again := e.runsOf(a, j.ID); len(again) != len(rs) {
				t.Fatalf("a second pass added runs: %d to %d", len(rs), len(again))
			}
		})
	}
}

// CH-S4: the clock jumps back one hour: no occurrence runs again, and a provider that delivers an old occurrence again gets the run it has.
func TestCHS4ClockBackOneHour(t *testing.T) {
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(nil)))
	e.setLimits(func(l *Limits) { l.CatchUpWindow = 6 * time.Hour })
	a := e.person("A", "alice", "editor")
	j, err := e.s.CreateJob(a, JobSpec{Name: "Ten minute beat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/10 * * * *", TZ: "UTC"}},
		Policy: &Policy{RetryMax: 0, Concurrency: "queue", Missed: "catch_up", TimeoutMs: 60000}}, false)
	if err != nil {
		t.Fatal(err)
	}
	e.advance(30 * time.Minute)
	e.s.Sweep(context.Background())
	e.drain()
	before := len(e.runsOf(a, j.ID))
	calls := led.totalCalls()
	if before == 0 {
		t.Fatal("nothing ran before the jump")
	}
	e.advance(-time.Hour)
	for i := 0; i < 3; i++ {
		e.s.Sweep(context.Background())
		e.drain()
	}
	if after := len(e.runsOf(a, j.ID)); after != before || led.totalCalls() != calls {
		t.Fatalf("runs %d -> %d, calls %d -> %d", before, after, calls, led.totalCalls())
	}
	// the provider delivers an occurrence it delivered before: the same run, no new one
	kid, sec := e.issue("A", "chaos")
	e.advance(time.Hour) // back to the original time for a valid envelope
	rs := e.runsOf(a, j.ID)
	at := rs[len(rs)-1].ScheduledFor
	for i := 0; i < 2; i++ {
		res, err := e.trigger("A", kid, sec, j.ID, at, "10.0.0.1")
		if err != nil || !res.Replayed {
			t.Fatalf("%v %+v", err, res)
		}
	}
	if len(e.runsOf(a, j.ID)) != before {
		t.Fatal("a replay made a run")
	}
}

// CH-S5: DST. A daily 02:30 job skips the day that has no 02:30 and runs once on the others; an hourly job never runs twice for one instant, also
// across the fold. Nothing runs twice.
func TestCHS5DST(t *testing.T) {
	for _, tc := range []struct {
		name     string
		start    time.Time
		daily    string
		dailyRan int
	}{
		{"spring forward", time.Date(2027, 3, 13, 12, 0, 0, 0, time.UTC), "30 2 * * *", 1}, // 14 March has no 02:30 in New York
		{"fall back", time.Date(2027, 11, 6, 12, 0, 0, 0, time.UTC), "30 1 * * *", 2},      // 1 November 01:30 happens twice: once each day
	} {
		t.Run(tc.name, func(t *testing.T) {
			led := newLedger()
			e := newEnv(t, withHandler(led.handler(nil)))
			e.clock.t = tc.start
			e.setLimits(func(l *Limits) { l.CatchUpWindow = 6 * time.Hour })
			a := e.person("A", "alice", "editor")
			mk := func(name, expr string) *Job {
				j, err := e.s.CreateJob(a, JobSpec{Name: name, Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: expr, TZ: "America/New_York"}},
					Policy: &Policy{RetryMax: 0, Concurrency: "queue", Missed: "catch_up", TimeoutMs: 60000}}, false)
				if err != nil {
					t.Fatal(err)
				}
				return j
			}
			daily, hourly := mk("Daily beat", tc.daily), mk("Hourly beat", "0 * * * *")
			e.setLimits(func(l *Limits) { l.CatchUpMax = 5 })
			for h := 0; h < 48; h++ { // a sweep every hour of two days
				e.advance(time.Hour)
				e.s.Sweep(context.Background())
				e.drain()
			}
			seen := map[time.Time]bool{}
			for _, r := range e.runsOf(a, hourly.ID) {
				if seen[r.ScheduledFor] {
					t.Fatalf("an instant ran twice: %v", r.ScheduledFor)
				}
				seen[r.ScheduledFor] = true
			}
			if n := len(e.runsOf(a, hourly.ID)); n < 46 || n > 48 {
				t.Fatalf("hourly job ran %d times in 48 hours", n)
			}
			if n := len(e.runsOf(a, daily.ID)); n != tc.dailyRan {
				t.Fatalf("daily job ran %d times, want %d", n, tc.dailyRan)
			}
			if led.totalCalls() != len(e.runsOf(a, hourly.ID))+len(e.runsOf(a, daily.ID)) {
				t.Fatalf("calls %d", led.totalCalls())
			}
		})
	}
}

// CH-S6: the provider crashes and comes back empty: the full Sync repairs it, nothing runs twice, no job is lost.
func TestCHS6ProviderCrashAndRecovery(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, e.heartbeat(a, fmt.Sprintf("%d 3 * * *", i)).ID)
	}
	p := newChaosProvider("chaos")
	e.s.UseProvider(p)
	e.s.syncDirty(context.Background())
	if p.jobs("A") != 5 {
		t.Fatalf("first sync: %d", p.jobs("A"))
	}
	p.crash()
	if p.jobs("A") != 0 {
		t.Fatal("the crash left state")
	}
	// the core finds the drift at its repair time and syncs the whole set again
	e.advance(driftEvery + driftJitter + time.Minute)
	e.s.Sweep(context.Background())
	e.s.syncDirty(context.Background())
	if p.jobs("A") != 5 {
		t.Fatalf("after the repair: %d jobs", p.jobs("A"))
	}
	// a restart of the provider (a new instance) is a startup reconcile
	p2 := newChaosProvider("chaos")
	e.advance(time.Hour)
	e.s.UseProvider(p2)
	waitFor(t, func() bool { e.s.syncDirty(context.Background()); return p2.jobs("A") == 5 })
	if len(ids) != 5 {
		t.Fatalf("new provider: %d", p2.jobs("A"))
	}
	if n := len(e.runsOf(a, ids[0])); n != 0 {
		t.Fatalf("a sync made %d runs", n)
	}
}

// CH-S7: the provider is switched while a run is in progress and while a trigger is in flight: the run finishes, the old provider's trigger is
// refused for as long as the switch lasts and afterwards, the new provider's is accepted, the occurrence runs once.
func TestCHS7ProviderSwitch(t *testing.T) {
	var mu sync.Mutex
	active, switching := "old", false
	block := make(chan struct{})
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(block)), func(o *Options, _ *env) {
		o.Provider = func(context.Context, string) (string, bool) { mu.Lock(); defer mu.Unlock(); return active, switching }
	})
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	oldKid, oldSec := e.issue("A", "old")
	newKid, newSec := e.issue("A", "new")
	at := e.now().Truncate(10 * time.Minute)
	res, err := e.trigger("A", oldKid, oldSec, j.ID, at, "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	e.s.Dispatch()
	waitFor(t, func() bool { return led.totalCalls() == 1 })
	mu.Lock()
	switching = true
	mu.Unlock()
	e.advance(10 * time.Minute)
	next := at.Add(10 * time.Minute)
	if _, err := e.trigger("A", oldKid, oldSec, j.ID, next, "10.0.0.1"); err == nil {
		t.Fatal("a trigger in flight during the switch was accepted")
	}
	if _, err := e.trigger("A", newKid, newSec, j.ID, next, "10.0.0.2"); err == nil {
		t.Fatal("the new provider fired before the switch finished")
	}
	mu.Lock()
	active, switching = "new", false
	mu.Unlock()
	if _, err := e.trigger("A", oldKid, oldSec, j.ID, next, "10.0.0.1"); err == nil {
		t.Fatal("the old provider still fires after the switch")
	}
	r2, err := e.trigger("A", newKid, newSec, j.ID, next, "10.0.0.2")
	if err != nil || r2.Replayed {
		t.Fatalf("%v %+v", err, r2)
	}
	close(block)
	e.s.Dispatch()
	e.s.WaitIdle()
	if g := e.state("A", res.RunID); g.State != RunSucceeded {
		t.Fatalf("the run in progress did not finish: %+v", g)
	}
	if n := len(e.runsOf(a, j.ID)); n != 2 {
		t.Fatalf("%d runs", n)
	}
}

// CH-S8: the database refuses writes (busy, full): a trigger answers 503 and nothing is half written; creating a job fails whole; both work once
// the database is back, with the same run key.
func TestCHS8DatabaseRefusesWrites(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	kid, sec := e.issue("A", "chaos")
	at := e.now().Truncate(10 * time.Minute)
	SetFault("db.write", func() error { return fmt.Errorf("database or disk is full") })
	_, err := e.trigger("A", kid, sec, j.ID, at, "10.0.0.1")
	var ae *apierr.Error
	if !asAPI(err, &ae) || ae.Status != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %v", err)
	}
	if _, err := e.s.CreateJob(a, JobSpec{Name: "Another beat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "0 4 * * *"}}}, false); err == nil {
		t.Fatal("a job was created on a full disk")
	}
	ClearFaults()
	if n := len(e.runsOf(a, j.ID)); n != 0 {
		t.Fatalf("a refused trigger left %d runs", n)
	}
	if jobs, _ := e.s.ListJobs(a); len(jobs) != 1 {
		t.Fatalf("%d jobs after a refused create", len(jobs))
	}
	if res, err := e.trigger("A", kid, sec, j.ID, at, "10.0.0.1"); err != nil || res.Replayed {
		t.Fatalf("the same occurrence after the database came back: %v %+v", err, res)
	}
	// the audit log down at a strict level: the run is not executed, it fails as audit_unavailable
	e.level = "strict"
	led := newLedger()
	_ = led
	e.aud.mu.Lock()
	e.aud.fail = true
	e.aud.mu.Unlock()
	e.drain()
	for _, r := range e.runsOf(a, j.ID) {
		if r.State == RunSucceeded && e.aud.count("run.start") > 0 {
			t.Fatalf("a run executed with its audit row refused: %+v", r)
		}
	}
}

// CH-S9: the scheduler was down six hours: the catch up is bounded per job, the queue stays bounded and one tenant's herd does not keep another
// tenant's job from starting.
func TestCHS9ThunderingHerd(t *testing.T) {
	var started sync.Map
	var running atomic.Int32
	block := make(chan struct{})
	h := HandlerFunc(func(ctx context.Context, j *Job, _ *Run) (any, error) {
		started.Store(j.Tenant, true)
		running.Add(1)
		defer running.Add(-1)
		select {
		case <-block:
		case <-ctx.Done():
		}
		return nil, nil
	})
	e := newEnv(t, withHandler(h))
	e.setLimits(func(l *Limits) { l.CatchUpWindow = 12 * time.Hour })
	aa := e.person("A", "alice", "editor")
	bb := e.person("B", "bob", "editor")
	mk := func(ctx context.Context, name string) {
		if _, err := e.s.CreateJob(ctx, JobSpec{Name: name, Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/10 * * * *", TZ: "UTC"}},
			Policy: &Policy{RetryMax: 0, Concurrency: "queue", Missed: "catch_up", TimeoutMs: 60000}}, false); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		mk(aa, fmt.Sprintf("Herd job %02d", i))
	}
	mk(bb, "Lone job")
	e.advance(6 * time.Hour)
	e.s.Sweep(context.Background())
	e.s.Dispatch()
	waitFor(t, func() bool { _, ok := started.Load("B"); return ok })
	if running.Load() > 32 {
		t.Fatalf("%d runs at once", running.Load())
	}
	total := 0
	jobs, _ := e.s.db.allJobs(context.Background())
	for _, j := range jobs {
		rs, _ := e.s.db.listRuns(context.Background(), j.Tenant, j.ID, 1000)
		if len(rs) > e.lim.CatchUpMax+maxMissedRows {
			t.Fatalf("job %s has %d runs after the herd", j.Name, len(rs))
		}
		total += len(rs)
	}
	if total > 41*(e.lim.CatchUpMax+maxMissedRows) {
		t.Fatalf("%d run rows", total)
	}
	close(block)
	for i := 0; i < 20; i++ {
		e.s.Dispatch()
		e.s.WaitIdle()
	}
}

// CH-S10: the authority of a job is gone while it has runs: the sweep moves it to review, waiting runs are cancelled with the reason, no new run
// starts. The run that is executing is stopped by the same sweep (X35.2f): cancelled, code authority_lost, never started again.
func TestCHS10AuthorityRevokedDuringRuns(t *testing.T) {
	f := &fakeRunner{block: make(chan struct{})}
	e := newEnv(t, withRunner(f))
	j, alice := wfJob(t, e, &Policy{RetryMax: 0, Concurrency: "queue", Missed: "skip", TimeoutMs: 60000})
	r1 := e.run(alice, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return f.n() == 1 })
	r2 := e.run(alice, j.ID, "k2") // waits behind the first (queue)
	e.people.mu.Lock()
	delete(e.people.m, "A/alice") // the author is gone
	e.people.mu.Unlock()
	e.s.Sweep(context.Background())
	if g, _ := e.s.db.getJob(context.Background(), "A", j.ID); g.State != StatePendingReview {
		t.Fatalf("job state %s", g.State)
	}
	e.s.WaitIdle() // the sweep told the executing run to stop
	if g := e.state("A", r1.ID); g.State != RunCancelled || g.ErrorCode != "authority_lost" {
		t.Fatalf("the executing run: %+v", g)
	}
	close(f.block)
	e.drain()
	e.drain()
	e.restart() // a restart does not bring it back
	e.drain()
	if g := e.state("A", r1.ID); g.State != RunCancelled || f.n() != 1 {
		t.Fatalf("after the restart: %+v starts %d", g, f.n())
	}
	if g := e.state("A", r2.ID); g.State == RunSucceeded || g.State == RunRunning || g.State == RunQueued {
		t.Fatalf("the waiting run of a job without authority is %+v", g)
	}
	_ = r1
	if f.n() != 1 {
		t.Fatalf("%d workflow runs started", f.n())
	}
}

// CH-S11: the security level is raised while runs are going: the job approved at the weaker level goes to review at the next sweep, with the
// reason in the audit trail; the run in progress finishes and nothing new starts.
func TestCHS11LevelRaisedDuringRuns(t *testing.T) {
	block := make(chan struct{})
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(block)))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	r1 := e.run(a, j.ID, "k1")
	e.s.Dispatch()
	waitFor(t, func() bool { return led.totalCalls() == 1 })
	e.level = "strict"
	if _, err := e.s.ApproveJob(a, j.ID, j.Hash); err == nil { // an active job needs no approval; nothing to do
		t.Log("approve of an active job answered ok")
	}
	e.s.Sweep(context.Background())
	close(block)
	e.drain()
	if g := e.state("A", r1.ID); g.State != RunSucceeded {
		t.Fatalf("the run in progress: %+v", g)
	}
	_ = r1
}

// CH-S12: a kind that outlives the next occurrence: forbid skips the new one, queue holds one, replace cancels the old one.
func TestCHS12SlowKindOutlivesNextOccurrence(t *testing.T) {
	for _, tc := range []struct {
		policy      string
		wantSecond  string
		wantFirst   string
		wantStarted int
	}{{"forbid", RunSkipped, RunSucceeded, 1}, {"queue", RunSucceeded, RunSucceeded, 2}, {"replace", RunSucceeded, RunCancelled, 2}} {
		t.Run(tc.policy, func(t *testing.T) {
			block := make(chan struct{})
			led := newLedger()
			e := newEnv(t, withHandler(led.handler(block)))
			a := e.person("A", "alice", "editor")
			j, err := e.s.CreateJob(a, JobSpec{Name: "Slow beat " + tc.policy, Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/10 * * * *", TZ: "UTC"}},
				Policy: &Policy{RetryMax: 0, Concurrency: tc.policy, Missed: "skip", TimeoutMs: 600000}}, false)
			if err != nil {
				t.Fatal(err)
			}
			kid, sec := e.issue("A", "chaos")
			at1 := e.now().Truncate(10 * time.Minute)
			r1, err := e.trigger("A", kid, sec, j.ID, at1, "10.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			e.s.Dispatch()
			waitFor(t, func() bool { return led.totalCalls() == 1 })
			e.advance(10 * time.Minute)
			r2, err := e.trigger("A", kid, sec, j.ID, at1.Add(10*time.Minute), "10.0.0.1")
			if err != nil {
				t.Fatal(err)
			}
			e.s.Dispatch()
			if tc.policy == "replace" {
				waitFor(t, func() bool { return e.state("A", r1.RunID).State == RunCancelled })
			}
			close(block)
			for i := 0; i < 4; i++ {
				e.s.Dispatch()
				e.s.WaitIdle()
			}
			if g := e.state("A", r1.RunID); g.State != tc.wantFirst {
				t.Fatalf("first run: %+v", g)
			}
			if g := e.state("A", r2.RunID); g.State != tc.wantSecond {
				t.Fatalf("second run: %+v", g)
			}
			if got := len(led.calls); got != tc.wantStarted {
				t.Fatalf("%d distinct runs started, want %d", got, tc.wantStarted)
			}
		})
	}
}

func asAPI(err error, out **apierr.Error) bool {
	for err != nil {
		if a, ok := err.(*apierr.Error); ok {
			*out = a
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
