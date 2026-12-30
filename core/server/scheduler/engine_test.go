package scheduler

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// scripted is a heartbeat handler a test controls.
type scripted struct {
	mu    sync.Mutex
	calls int
	f     func(ctx context.Context, n int) (any, error)
}

func (h *scripted) Run(ctx context.Context, _ *Job, _ *Run) (any, error) {
	h.mu.Lock()
	h.calls++
	n := h.calls
	h.mu.Unlock()
	return h.f(ctx, n)
}

func (h *scripted) count() int { h.mu.Lock(); defer h.mu.Unlock(); return h.calls }

func withHandler(h Handler) envOpt {
	return func(o *Options, _ *env) { o.Handlers = map[string]Handler{KindHeartbeat: h} }
}

func (e *env) run(ctx context.Context, jobID, key string) *Run {
	e.t.Helper()
	r, _, err := e.s.RunNow(ctx, jobID, key)
	if err != nil {
		e.t.Fatalf("run: %v", err)
	}
	return r
}

func (e *env) state(tn, id string) *Run {
	e.t.Helper()
	r, err := e.s.db.getRun(context.Background(), tn, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) drain() {
	e.t.Helper()
	e.s.Dispatch()
	e.s.WaitIdle()
}

func TestRunSucceedsAndResultIsRedacted(t *testing.T) {
	h := &scripted{f: func(context.Context, int) (any, error) {
		return map[string]any{"ok": true, "password": "hunter2"}, nil
	}}
	e := newEnv(t, withHandler(h))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	r := e.run(a, j.ID, "k1")
	if r.State != RunQueued {
		t.Fatalf("%+v", r)
	}
	e.drain()
	got := e.state("A", r.ID)
	if got.State != RunSucceeded || got.Attempt != 1 || got.FinishedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	if got.ResultSummary == "" || containsStr(got.ResultSummary, "hunter2") {
		t.Fatalf("summary %q", got.ResultSummary)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestRetryScheduleAndBounds(t *testing.T) {
	e := newEnv(t)
	lim := DefaultLimits()
	// full jitter: never above base x 2^(n-1), never above the cap, never negative
	for _, rnd := range []float64{0, 0.5, 0.999} {
		e.s.o.Rand = func() float64 { return rnd }
		prev := time.Duration(0)
		for n := 1; n <= 12; n++ {
			d := e.s.backoff(n, lim)
			ceil := min(lim.RetryBase<<(n-1), lim.RetryCap)
			if d < 0 || d > ceil {
				t.Fatalf("n=%d rnd=%v d=%v ceil=%v", n, rnd, d, ceil)
			}
			if rnd > 0.9 && d < prev {
				t.Fatalf("not growing: %v < %v", d, prev)
			}
			prev = d
		}
	}
}

func TestRetryTransientThenSuccess(t *testing.T) {
	h := &scripted{f: func(_ context.Context, n int) (any, error) {
		if n < 3 {
			return nil, Transient("unavailable", "datasource down")
		}
		return map[string]any{"ok": true}, nil
	}}
	e := newEnv(t, withHandler(h))
	e.s.o.Rand = func() float64 { return 1 }
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	r := e.run(a, j.ID, "k")
	e.drain()
	got := e.state("A", r.ID)
	if got.State != RunQueued || got.Attempt != 1 || got.NextAttemptAt.IsZero() || got.ErrorCode != "unavailable" {
		t.Fatalf("after one failure: %+v", got)
	}
	e.drain() // timer not due
	if h.count() != 1 {
		t.Fatalf("ran before its timer: %d", h.count())
	}
	e.advance(time.Minute)
	e.drain()
	e.advance(time.Minute)
	e.drain()
	got = e.state("A", r.ID)
	if got.State != RunSucceeded || got.Attempt != 3 {
		t.Fatalf("%+v", got)
	}
}

func TestRetryStopsAtMaxAndPermanentErrorsDoNot(t *testing.T) {
	h := &scripted{f: func(_ context.Context, n int) (any, error) {
		if n == 99 {
			return nil, nil
		}
		return nil, Transient("unavailable", "down")
	}}
	e := newEnv(t, withHandler(h))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *") // default policy: 2 retries, 3 attempts
	r := e.run(a, j.ID, "k")
	for i := 0; i < 6; i++ {
		e.drain()
		e.advance(time.Hour)
	}
	got := e.state("A", r.ID)
	if got.State != RunFailed || got.Attempt != 3 || h.count() != 3 {
		t.Fatalf("%+v calls=%d", got, h.count())
	}
	h2 := &scripted{f: func(context.Context, int) (any, error) { return nil, errors.New("boom secret=abc") }}
	e2 := newEnv(t, withHandler(h2))
	a2 := e2.person("A", "alice", "editor")
	j2 := e2.heartbeat(a2, "0 3 * * *")
	r2 := e2.run(a2, j2.ID, "k")
	e2.drain()
	e2.advance(time.Hour)
	e2.drain()
	g2 := e2.state("A", r2.ID)
	if g2.State != RunFailed || g2.Attempt != 1 || containsStr(g2.ErrorMessage, "abc") {
		t.Fatalf("%+v", g2)
	}
}

func TestHandlerPanicTimeoutAndCancel(t *testing.T) {
	h := &scripted{f: func(ctx context.Context, n int) (any, error) {
		switch n {
		case 1:
			panic("kaboom")
		case 2:
			<-ctx.Done()
			return nil, ctx.Err()
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}}
	e := newEnv(t, withHandler(h))
	a := e.person("A", "alice", "editor")
	j, err := e.s.CreateJob(a, JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "0 3 * * *"}},
		Policy: &Policy{RetryMax: 0, Concurrency: "forbid", Missed: "skip", TimeoutMs: 1000}}, false)
	if err != nil {
		t.Fatal(err)
	}
	r1 := e.run(a, j.ID, "1")
	e.drain()
	if g := e.state("A", r1.ID); g.State != RunFailed || g.ErrorCode != "handler_panic" {
		t.Fatalf("panic: %+v", g)
	}
	r2 := e.run(a, j.ID, "2")
	e.drain()
	if g := e.state("A", r2.ID); g.State != RunTimedOut {
		t.Fatalf("timeout: %+v", g)
	}
	r3 := e.run(a, j.ID, "3")
	e.s.Dispatch()
	waitFor(t, func() bool { return e.state("A", r3.ID).State == RunRunning })
	if _, err := e.s.CancelRun(a, r3.ID); err != nil {
		t.Fatal(err)
	}
	e.s.WaitIdle()
	if g := e.state("A", r3.ID); g.State != RunCancelled {
		t.Fatalf("cancel: %+v", g)
	}
}

func waitFor(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestConcurrencyPolicies(t *testing.T) {
	block := make(chan struct{})
	var started atomic.Int32
	h := &scripted{f: func(ctx context.Context, _ int) (any, error) {
		started.Add(1)
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return nil, nil
	}}
	e := newEnv(t, withHandler(h))
	a := e.person("A", "alice", "editor")
	mk := func(conc string) *Job {
		j, err := e.s.CreateJob(a, JobSpec{Name: "Heartbeat " + conc, Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "0 3 * * *"}},
			Policy: &Policy{RetryMax: 0, Concurrency: conc, Missed: "skip", TimeoutMs: 60000}}, false)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	// forbid: the second occurrence while one runs is skipped
	jf := mk("forbid")
	r1 := e.run(a, jf.ID, "1")
	e.s.Dispatch()
	waitFor(t, func() bool { return started.Load() == 1 })
	r2 := e.run(a, jf.ID, "2")
	if r2.State != RunSkipped || r2.Reason != "overlap" {
		t.Fatalf("forbid: %+v", r2)
	}
	// queue: one may wait, a third is skipped
	jq := mk("queue")
	q1 := e.run(a, jq.ID, "1")
	e.s.Dispatch()
	waitFor(t, func() bool { return started.Load() == 2 })
	q2 := e.run(a, jq.ID, "2")
	q3 := e.run(a, jq.ID, "3")
	if q2.State != RunQueued || q3.State != RunSkipped {
		t.Fatalf("queue: %+v %+v", q2, q3)
	}
	// replace: the old run is cancelled and the new one takes over
	jr := mk("replace")
	p1 := e.run(a, jr.ID, "1")
	e.s.Dispatch()
	waitFor(t, func() bool { return started.Load() == 3 })
	p2 := e.run(a, jr.ID, "2")
	waitFor(t, func() bool { return e.state("A", p1.ID).State == RunCancelled })
	close(block)
	e.s.WaitIdle()
	e.drain()
	for _, id := range []string{r1.ID, q1.ID, q2.ID, p2.ID} {
		if g := e.state("A", id); g.State != RunSucceeded {
			t.Fatalf("%s: %+v", id, g)
		}
	}
	if g := e.state("A", p1.ID); g.Reason != "replaced" {
		t.Fatalf("%+v", g)
	}
}

func TestReplaceRefusedForNonIdempotentKind(t *testing.T) {
	if _, err := validatePolicy(&Policy{Concurrency: "replace", RetryMax: 1}, "standard", 5, false, kindMaxTimeout); err == nil {
		t.Fatal("replace accepted for a kind with effects")
	}
	if _, err := validatePolicy(&Policy{Concurrency: "forbid", RetryMax: 4}, "standard", 3, true, kindMaxTimeout); err == nil {
		t.Fatal("retry above the ceiling accepted")
	}
}

func TestFairnessAcrossTenantsAndCaps(t *testing.T) {
	var mu sync.Mutex
	var order []string
	release := make(chan struct{})
	h := HandlerFunc(func(ctx context.Context, j *Job, r *Run) (any, error) {
		mu.Lock()
		order = append(order, j.Tenant)
		mu.Unlock()
		<-release
		return nil, nil
	})
	e := newEnv(t, withHandler(h))
	e.setLimits(func(l *Limits) { l.GlobalConcurrentRuns = 1; l.MaxConcurrentRuns = 5 })
	ja := e.heartbeat(e.person("A", "alice", "editor"), "0 3 * * *")
	jb := e.heartbeat(e.person("B", "bob", "editor"), "0 3 * * *")
	a, b := e.person("A", "alice", "editor"), e.person("B", "bob", "editor")
	// tenant A queues many runs of many jobs first, B one run
	for i := 0; i < 4; i++ {
		jx := e.heartbeat(a, "0 4 * * *")
		e.run(a, jx.ID, "x")
	}
	e.run(a, ja.ID, "x")
	e.run(b, jb.ID, "x")
	for i := 0; i < 6; i++ {
		e.s.Dispatch()
		waitFor(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(order) == i+1 })
		release <- struct{}{}
		e.s.WaitIdle()
	}
	mu.Lock()
	defer mu.Unlock()
	if order[0] == order[1] {
		t.Fatalf("one tenant served twice in a row while the other waited: %v", order)
	}
}

func TestPersistedRetryTimerAndExecutorLost(t *testing.T) {
	dir := t.TempDir()
	e := newEnv(t, func(o *Options, _ *env) {})
	_ = dir
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	now := e.now()
	ctx := context.Background()
	mkRun := func(key, state string, attempt int, next time.Time) *Run {
		r := &Run{ID: newID(runIDPrefix), Tenant: "A", JobID: j.ID, JobVersion: j.Version, Class: ClassMan, RunKey: ManKey("A", j.ID, "alice", key), TriggerSource: SourceManual,
			StartedBy: "alice", State: state, Attempt: attempt, CreatedAt: now, NextAttemptAt: next}
		if err := e.s.db.insertRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	waiting := mkRun("w", RunQueued, 1, now.Add(10*time.Minute))
	lost := mkRun("l", RunRunning, 1, time.Time{})
	exhausted := mkRun("x", RunRunning, 9, time.Time{})
	e.s.recoverRuns(ctx)
	e.drain()
	if g := e.state("A", waiting.ID); g.State != RunQueued {
		t.Fatalf("timer not respected: %+v", g)
	}
	e.advance(11 * time.Minute)
	e.drain()
	if g := e.state("A", waiting.ID); g.State != RunSucceeded {
		t.Fatalf("%+v", g)
	}
	if g := e.state("A", lost.ID); g.State != RunSucceeded {
		t.Fatalf("idempotent lost run not retried: %+v", g)
	}
	if g := e.state("A", exhausted.ID); g.State != RunFailed || g.ErrorCode != "executor_lost" {
		t.Fatalf("%+v", g)
	}
}

func TestMissedRunPolicies(t *testing.T) {
	for _, tc := range []struct {
		policy  string
		ran     int
		missed  int
		catchup bool
	}{{"skip", 0, 3, false}, {"run_latest", 1, 3, false}, {"catch_up", 3, 3, true}} {
		t.Run(tc.policy, func(t *testing.T) {
			e := newEnv(t)
			e.setLimits(func(l *Limits) { l.CatchUpWindow = 24 * time.Hour })
			a := e.person("A", "alice", "editor")
			j, err := e.s.CreateJob(a, JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/10 * * * *"}},
				Policy: &Policy{RetryMax: 0, Concurrency: "queue", Missed: tc.policy, TimeoutMs: 60000}}, false)
			if err != nil {
				t.Fatal(err)
			}
			e.advance(2 * time.Hour) // 12 occurrences nobody delivered
			e.s.Sweep(context.Background())
			e.s.WaitIdle()
			rs, _, _ := e.s.ListRuns(a, j.ID, "", 100)
			var ran, missed int
			for _, r := range rs {
				switch r.State {
				case RunMissed:
					missed++
				default:
					ran++
					if r.TriggerSource != SourceCatchUp || r.Class != ClassSched {
						t.Fatalf("%+v", r)
					}
				}
			}
			if ran != tc.ran || missed != tc.missed {
				t.Fatalf("ran=%d missed=%d want %d/%d", ran, missed, tc.ran, tc.missed)
			}
			// a second sweep finds nothing new
			e.s.Sweep(context.Background())
			rs2, _, _ := e.s.ListRuns(a, j.ID, "", 100)
			if len(rs2) != len(rs) {
				t.Fatalf("second sweep added runs: %d -> %d", len(rs), len(rs2))
			}
		})
	}
}

func TestSweepExpiryReviewAndPause(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	ctx := context.Background()
	// lifetime
	j1 := e.heartbeat(a, "0 3 * * *")
	e.advance(91 * 24 * time.Hour)
	e.s.Sweep(ctx)
	if g, _ := e.s.db.getJob(ctx, "A", j1.ID); g.State != StateExpired {
		t.Fatalf("%s", g.State)
	}
	// pause limits and resume by time
	e2 := newEnv(t)
	a2 := e2.person("A", "alice", "editor")
	j2 := e2.heartbeat(a2, "0 3 * * *")
	if _, err := e2.s.PauseJob(a2, j2.ID, e2.now().Add(60*24*time.Hour), "too long"); err == nil {
		t.Fatal("pause above the limit accepted")
	}
	if _, err := e2.s.PauseJob(a2, j2.ID, e2.now().Add(time.Hour), ""); err == nil {
		t.Fatal("pause without a reason accepted")
	}
	if _, err := e2.s.PauseJob(a2, j2.ID, e2.now().Add(time.Hour), "maintenance"); err != nil {
		t.Fatal(err)
	}
	r, _, _ := e2.s.RunNow(a2, j2.ID, "p")
	if r.State != RunSkipped {
		t.Fatalf("%+v", r)
	}
	e2.advance(2 * time.Hour)
	e2.s.Sweep(ctx)
	if g, _ := e2.s.db.getJob(ctx, "A", j2.ID); g.State != StateActive {
		t.Fatalf("not resumed: %s", g.State)
	}
	// a person without write cannot pause
	if _, err := e2.s.PauseJob(e2.person("A", "carol", "viewer"), j2.ID, e2.now().Add(time.Hour), "x"); err == nil {
		t.Fatal("viewer paused a job")
	}
	// pause limit tightens with the level
	e2.level = "hardened"
	if _, err := e2.s.PauseJob(a2, j2.ID, e2.now().Add(48*time.Hour), "x"); err == nil {
		t.Fatal("hardened pause above 24h accepted")
	}
}

func TestRetentionAndHistoryPaging(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) {
		l.HistoryMaxPerJob = 5
		l.HistoryDays = 30
		l.ManualPerJobHour = 1000
		l.ManualPerPersonHour = 1000
		l.IdentityRunsPerHour = 1000
	})
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	for i := 0; i < 12; i++ {
		e.run(a, j.ID, string(rune('a'+i)))
		e.drain()
		e.advance(time.Second)
	}
	rs, next, err := e.s.ListRuns(a, j.ID, "", 5)
	if err != nil || len(rs) != 5 || next == "" {
		t.Fatalf("%v %d %q", err, len(rs), next)
	}
	rs2, _, _ := e.s.ListRuns(a, j.ID, next, 50)
	if len(rs2) != 7 || rs2[0].ID == rs[0].ID {
		t.Fatalf("page 2: %d", len(rs2))
	}
	e.s.Sweep(context.Background())
	if all, _, _ := e.s.ListRuns(a, j.ID, "", 100); len(all) != 12 {
		t.Fatalf("runs inside the catch-up window were pruned: %d", len(all))
	}
	e.advance(2 * time.Hour)
	e.s.Sweep(context.Background())
	all, _, _ := e.s.ListRuns(a, j.ID, "", 100)
	if len(all) != 5 {
		t.Fatalf("kept %d", len(all))
	}
	e.advance(31 * 24 * time.Hour)
	e.s.Sweep(context.Background())
	all, _, _ = e.s.ListRuns(a, j.ID, "", 100)
	for _, r := range all {
		if r.CreatedAt.Before(e.now().Add(-30 * 24 * time.Hour)) {
			t.Fatalf("old run kept: %+v", r)
		}
	}
	// a viewer of another tenant sees nothing of it
	if _, _, err := e.s.ListRuns(e.person("B", "bob", "editor"), j.ID, "", 10); err == nil {
		t.Fatal("cross tenant history")
	}
}

func TestMissingKindPausesJob(t *testing.T) {
	e := newEnv(t, func(o *Options, _ *env) { o.Handlers = map[string]Handler{} })
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	e.s.o.Handlers = map[string]Handler{}
	r := e.run(a, j.ID, "k")
	e.drain()
	if g := e.state("A", r.ID); g.State != RunDenied || g.Reason != "kind_missing" {
		t.Fatalf("%+v", g)
	}
	if g, _ := e.s.db.getJob(context.Background(), "A", j.ID); g.State != StatePaused || g.StateReason != "kind_missing" {
		t.Fatalf("%+v", g)
	}
	// R120-02: a pause the scheduler made is not "by a person": its reason is a code, and Status says so
	if st, err := e.s.Status(a, j.ID); err != nil || st.State != StatePaused || st.ByPerson {
		t.Fatalf("a system pause: %+v %v", st, err)
	}
}

// R120-02: only PauseJob records who paused; the mark goes when the state moves on, so a later system pause does not inherit it.
// R122-05: the reason of a job pause follows the same input rule as the reason of a group pause: no control, zero width or direction characters, no markup, no link.
func TestPauseReasonIsPlainText(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	for name, reason := range map[string]string{"markup": "<b>bold</b>", "a link": "see https://example.test/x", "a control": "line\nbreak", "a direction mark": "ok\u202eevil", "a zero width": "a\u200bb", "a backtick": "`x`"} {
		if _, err := e.s.PauseJob(a, j.ID, e.now().Add(time.Hour), reason); err == nil {
			t.Errorf("%s accepted as a pause reason: %q", name, reason)
		}
	}
	if st, _ := e.s.Status(a, j.ID); st.State != StateActive {
		t.Fatalf("a refused pause changed the job: %+v", st)
	}
	if _, err := e.s.PauseJob(a, j.ID, e.now().Add(time.Hour), "Planned maintenance: window 02:00-03:00"); err != nil {
		t.Errorf("plain text is accepted: %v", err)
	}
}

func TestStatusSaysWhetherAPersonPausedTheJob(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	if st, _ := e.s.Status(a, j.ID); st.ByPerson {
		t.Fatalf("an active job: %+v", st)
	}
	if _, err := e.s.PauseJob(a, j.ID, e.now().Add(time.Hour), "maintenance"); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.s.Status(a, j.ID); st.State != StatePaused || st.Reason != "maintenance" || !st.ByPerson {
		t.Fatalf("paused by a person: %+v", st)
	}
	if _, err := e.s.ResumeJob(a, j.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ := e.s.db.getJob(context.Background(), "A", j.ID); g.StatePausedBy != "" {
		t.Fatalf("the mark outlived the pause: %q", g.StatePausedBy)
	}
	e.s.o.Handlers = map[string]Handler{}
	e.run(a, j.ID, "k")
	e.drain()
	if st, _ := e.s.Status(a, j.ID); st.State != StatePaused || st.Reason != "kind_missing" || st.ByPerson {
		t.Fatalf("a later system pause is not by a person: %+v", st)
	}
}

func TestScheduledRunsRespectIdentityBudget(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "* * * * *")
	j.Identity.ID = "svc1"
	e.s.setJob(context.Background(), j, func(x *Job) { x.Identity = IdentityRef{Type: IdentityService, ID: "svc1"} })
	e.setLimits(func(l *Limits) { l.IdentityRunsPerHour = 2 })
	kid, sec := e.issue("A", "cloud")
	at := at0(e)
	var skipped int
	for i := 0; i < 5; i++ {
		r, err := e.trigger("A", kid, sec, j.ID, at.Add(-time.Duration(i)*time.Minute), "198.51.100.1")
		if err != nil {
			t.Fatal(err)
		}
		if r.State == RunSkipped {
			skipped++
		}
		e.drain()
	}
	if skipped != 3 {
		t.Fatalf("skipped %d", skipped)
	}
}
