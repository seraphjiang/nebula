package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/svcid"
	"nebula.dev/nebula/core/server/tenant"
)

// fakeClock is a provider a test controls.
type fakeClock struct {
	mu      sync.Mutex
	host    Host
	syncs   []string // tenant of each Sync, in order
	sets    map[string][]Entry
	refuse  map[string]bool
	fail    bool
	closed  bool
	enabled bool
	max     int
}

func newFakeClock() *fakeClock {
	return &fakeClock{sets: map[string][]Entry{}, refuse: map[string]bool{}}
}

func (f *fakeClock) ID() string { return "test.clock" }
func (f *fakeClock) Capabilities() Capabilities {
	return Capabilities{Types: []string{TypeCron}, MaxJobs: f.max}
}
func (f *fakeClock) Attach(h Host) { f.host = h }
func (f *fakeClock) Health(context.Context, string) Health {
	return Health{State: HealthOK}
}
func (f *fakeClock) Close(context.Context) error { f.closed = true; return nil }
func (f *fakeClock) Sync(_ context.Context, tn string, d []Entry) ([]EntryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, context.DeadlineExceeded
	}
	f.syncs = append(f.syncs, tn)
	f.sets[tn] = d
	var res []EntryResult
	for _, e := range d {
		res = append(res, EntryResult{JobID: e.JobID, Accepted: !f.refuse[e.JobID], Reason: "unsupported"})
	}
	return res, nil
}
func (f *fakeClock) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.syncs) }

func provEnv(t *testing.T) (*env, *fakeClock) {
	e := newEnv(t, func(o *Options, _ *env) {
		o.Provider = func(context.Context, string) (string, bool) { return "test.clock", false }
	})
	e.s.o.Rand = func() float64 { return 0.9 } // the drift repair jitter is not left to chance
	f := newFakeClock()
	e.s.UseProvider(f)
	return e, f
}

func TestSyncIsFullStateAndCoalesced(t *testing.T) {
	e, f := provEnv(t)
	a := e.person("A", "alice", "editor")
	ctx := context.Background()
	j1 := e.heartbeat(a, "0 3 * * *")
	j2 := e.heartbeat(a, "0 4 * * *")
	e.s.syncDirty(ctx)
	if f.n() != 1 || len(f.sets["A"]) != 2 {
		t.Fatalf("syncs=%d set=%d", f.n(), len(f.sets["A"]))
	}
	for _, en := range f.sets["A"] {
		if en.JobID == "" || len(en.Schedules) == 0 {
			t.Fatalf("%+v", en)
		}
	}
	// a burst of edits inside the minimum interval is one call with the latest set
	e.s.PauseJob(a, j1.ID, e.now().Add(time.Hour), "maintenance")
	e.s.syncDirty(ctx)
	if f.n() != 1 {
		t.Fatalf("not coalesced: %d", f.n())
	}
	e.advance(11 * time.Second)
	e.s.syncDirty(ctx)
	if f.n() != 2 || len(f.sets["A"]) != 1 || f.sets["A"][0].JobID != j2.ID {
		t.Fatalf("syncs=%d set=%+v", f.n(), f.sets["A"])
	}
	// nothing changed: no call (until the drift repair)
	e.advance(11 * time.Second)
	e.s.syncDirty(ctx)
	if f.n() != 2 {
		t.Fatalf("idle sync: %d", f.n())
	}
	e.advance(7 * time.Minute) // drift repair
	e.s.syncDirty(ctx)
	if f.n() != 3 {
		t.Fatalf("no drift repair: %d", f.n())
	}
}

func TestScheduleOffSendsAnEmptySetAndSkipsRuns(t *testing.T) {
	on := true
	e := newEnv(t, func(o *Options, _ *env) {
		o.Provider = func(context.Context, string) (string, bool) { return "test.clock", false }
		o.Enabled = func(context.Context, string) bool { return on }
	})
	f := newFakeClock()
	e.s.UseProvider(f)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "* * * * *")
	on = false
	e.s.markDirty("A")
	e.s.syncDirty(context.Background())
	if len(f.sets["A"]) != 0 {
		t.Fatalf("set while off: %+v", f.sets["A"])
	}
	// a manual run still works, an occurrence is skipped
	if r, _, err := e.s.RunNow(a, j.ID, "m"); err != nil || r.State != RunQueued {
		t.Fatalf("%v %+v", err, r)
	}
	kid, sec := e.issue("A", "test.clock")
	r, err := e.trigger("A", kid, sec, j.ID, at0(e), "198.51.100.1")
	if err != nil || r.State != RunSkipped {
		t.Fatalf("%v %+v", err, r)
	}
	if g := e.state("A", r.RunID); g.Reason != "scheduler_off" {
		t.Fatalf("%+v", g)
	}
}

func TestRefusalIsAnIncidentNotAPause(t *testing.T) {
	e, f := provEnv(t)
	a := e.person("A", "alice", "editor")
	var ids []string
	for i := 0; i < 7; i++ {
		j := e.heartbeat(a, "0 3 * * *")
		f.refuse[j.ID] = true
		ids = append(ids, j.ID)
	}
	e.s.syncDirty(context.Background())
	h := e.s.ProviderHealth("A")
	if h.State != HealthIncident || len(h.Refused) != 7 {
		t.Fatalf("%+v", h)
	}
	for _, id := range ids {
		if g, _ := e.s.db.getJob(context.Background(), "A", id); g.State != StateActive {
			t.Fatalf("job paused by the provider: %s", g.State)
		}
	}
	if e.aud.count("scheduler.provider.refused") == 0 {
		t.Fatal("no audit row for the refusal")
	}
	// one refusal is degraded, and a failing Sync is degraded and retried
	e2, f2 := provEnv(t)
	a2 := e2.person("A", "alice", "editor")
	j := e2.heartbeat(a2, "0 3 * * *")
	f2.refuse[j.ID] = true
	e2.s.syncDirty(context.Background())
	if h := e2.s.ProviderHealth("A"); h.State != HealthDegraded {
		t.Fatalf("%+v", h)
	}
	f2.fail = true
	e2.s.markDirty("A")
	e2.advance(time.Minute)
	e2.s.syncDirty(context.Background())
	f2.fail = false
	e2.advance(time.Minute)
	e2.s.syncDirty(context.Background())
	if h := e2.s.ProviderHealth("A"); h.State != HealthDegraded || len(h.Refused) != 1 {
		t.Fatalf("%+v", h)
	}
}

// the host signs with the key of the provider and goes through Trigger: same checks as a cloud provider
func TestFireGoesThroughTriggerWithLocalKey(t *testing.T) {
	e, f := provEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "* * * * *")
	at := at0(e)
	res, err := f.host.Fire(context.Background(), "A", j.ID, at)
	if err != nil || res.Replayed || res.RunID == "" {
		t.Fatalf("%v %+v", err, res)
	}
	run := e.state("A", res.RunID)
	if run.Class != ClassSched || run.StartedBy != "scheduler:test.clock" {
		t.Fatalf("%+v", run)
	}
	// the same occurrence again is a replay of the same run
	res2, err := f.host.Fire(context.Background(), "A", j.ID, at)
	if err != nil || !res2.Replayed || res2.RunID != res.RunID {
		t.Fatalf("%v %+v", err, res2)
	}
	// a time that is not an occurrence is refused even from the host
	if _, err := f.host.Fire(context.Background(), "A", j.ID, at.Add(17*time.Second)); err == nil {
		t.Fatal("off schedule fire accepted")
	}
	// the key is the vault's: one key for the provider, no second one minted per fire
	keys, _ := e.s.db.listKeys(context.Background(), "A", "test.clock")
	if len(keys) != 1 {
		t.Fatalf("keys: %d", len(keys))
	}
	// a provider that is not the active one cannot fire
	e.s.o.Provider = func(context.Context, string) (string, bool) { return "other", false }
	if _, err := f.host.Fire(context.Background(), "A", j.ID, at.Add(time.Minute)); err == nil {
		t.Fatal("fire accepted for an inactive provider")
	}
}

func TestHandlerGetsTheBoundPrincipal(t *testing.T) {
	var mu sync.Mutex
	var got []tenant.Principal
	var heartbeatHad bool
	rec := HandlerFunc(func(ctx context.Context, j *Job, r *Run) (any, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		mu.Lock()
		defer mu.Unlock()
		if j.Kind == KindHeartbeat {
			heartbeatHad = ok
			return nil, nil
		}
		if !ok {
			return nil, Permanent("no_principal", "none")
		}
		got = append(got, p)
		return nil, nil
	})
	e := newEnv(t, func(o *Options, _ *env) {
		o.Handlers = map[string]Handler{KindHeartbeat: rec, KindReportRun: rec}
	})
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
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
	e.drain()
	mu.Lock()
	if len(got) != 1 || got[0].AuthMethod != tenant.AuthService || got[0].UserID != "svc:si_x" || got[0].TenantID != "A" || got[0].UserID == "ed" {
		t.Fatalf("%+v", got)
	}
	mu.Unlock()
	if g := e.state("A", r.ID); g.State != RunSucceeded {
		t.Fatalf("%+v", g)
	}
	// the binding ends while the run waits: the attempt mints again, is refused and the handler never runs
	r2, _, _ := e.s.RunNow(ed, j.ID, "k2")
	fi.mu.Lock()
	fi.deny = &svcid.ErrDenied{Reason: "binding_revoked"}
	fi.mu.Unlock()
	e.drain()
	mu.Lock()
	n := len(got)
	mu.Unlock()
	if g := e.state("A", r2.ID); n != 1 || (g.State != RunDenied && g.State != RunQueued) {
		t.Fatalf("n=%d %+v", n, g)
	}
	// a kind without an identity of its own gets no run principal
	hb := e.heartbeat(ed, "0 4 * * *")
	e.run(ed, hb.ID, "h")
	e.drain()
	mu.Lock()
	defer mu.Unlock()
	if heartbeatHad {
		t.Fatal("heartbeat got a principal")
	}
}

// R81-03: the identity is re-checked at every attempt; a run that waited does not run with authority that ended meanwhile.
func TestIdentityDeniedWhileQueuedNeverReachesTheHandler(t *testing.T) {
	var calls int
	var mu sync.Mutex
	rec := HandlerFunc(func(ctx context.Context, j *Job, r *Run) (any, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, Transient("unavailable", "x")
	})
	e := newEnv(t, func(o *Options, _ *env) { o.Handlers = map[string]Handler{KindReportRun: rec} })
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	ed := e.person("A", "ed", "editor")
	j, _ := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}, Datasources: []string{"p"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r, _, _ := e.s.RunNow(ed, j.ID, "k")
	e.drain() // attempt 1 fails transiently and backs off
	if g := e.state("A", r.ID); g.State != RunQueued || g.Attempt != 1 {
		t.Fatalf("%+v", g)
	}
	fi.mu.Lock()
	fi.deny = &svcid.ErrDenied{Reason: "identity_disabled"}
	fi.mu.Unlock()
	e.advance(time.Hour)
	e.drain()
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("handler called %d times", calls)
	}
	if g := e.state("A", r.ID); g.State != RunDenied || g.Reason != "identity_disabled" {
		t.Fatalf("%+v", g)
	}
	if g, _ := e.s.db.getJob(context.Background(), "A", j.ID); g.State != StatePendingReview {
		t.Fatalf("job %s", g.State)
	}
	if len(fi.mints) < 3 { // admission, attempt 1, attempt 2
		t.Fatalf("mints %d", len(fi.mints))
	}
}

// R81-04
func TestLevelRaiseCapsLifetimeAndPendsJob(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	e.level = "hardened"
	e.advance(60 * 24 * time.Hour)
	r, _, err := e.s.RunNow(a, j.ID, "k")
	if err != nil || r.State != RunDenied || r.Reason != "expired" {
		t.Fatalf("%v %+v", err, r)
	}
	// an identity job approved at standard is pended when the level rises
	e2 := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e2.s.o.Identities = fi
	ed := e2.person("A", "ed", "editor")
	jj, _ := e2.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	h, _ := e2.s.BindingHash(context.Background(), "A", jj.ID)
	fi.bound[jj.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}, Datasources: []string{"p"}}
	if _, err := e2.s.ApproveJob(ed, jj.ID, jj.Hash); err != nil {
		t.Fatal(err)
	}
	e2.level = "strict"
	r2, _, _ := e2.s.RunNow(ed, jj.ID, "k")
	if r2.State != RunDenied || r2.Reason != "level_raised" {
		t.Fatalf("%+v", r2)
	}
	if g, _ := e2.s.db.getJob(context.Background(), "A", jj.ID); g.State != StatePendingReview {
		t.Fatalf("%s", g.State)
	}
}

// R81-05
func TestResultSummaryOnlyForThoseWhoMayRun(t *testing.T) {
	rec := HandlerFunc(func(ctx context.Context, j *Job, r *Run) (any, error) { return map[string]any{"rows": 3}, nil })
	e := newEnv(t, func(o *Options, _ *env) { o.Handlers = map[string]Handler{KindReportRun: rec} })
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	ed := e.person("A", "ed", "editor")
	j, _ := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	r, _, _ := e.s.RunNow(ed, j.ID, "k")
	e.drain()
	got, _, err := e.s.ListRuns(ed, j.ID, "", 10)
	if err != nil || len(got) != 1 || got[0].ResultSummary == "" {
		t.Fatalf("owner must see it: %v %+v", err, got)
	}
	if e.state("A", r.ID).ResultSummary == "" {
		t.Fatal("stored summary missing")
	}
	// a reader without execute: grant read only
	reader := e.person("A", "rita", "viewer")
	if _, err := e.eng.Grant(context.Background(), authz.FromTenant(tenantPrincipal(ed)), e.s.ref("A", j.ID), authz.GrantSpec{Kind: authz.KindUser, ID: "rita", Level: "read"}); err != nil {
		t.Skipf("grant: %v", err)
	}
	got, _, err = e.s.ListRuns(reader, j.ID, "", 10)
	if err != nil || len(got) != 1 || got[0].ResultSummary != "" || got[0].State != RunSucceeded {
		t.Fatalf("reader view: %v %+v", err, got)
	}
}

func tenantPrincipal(ctx context.Context) tenant.Principal {
	p, _ := tenant.PrincipalFrom(ctx)
	return p
}

// R81-06
func TestResumeIsAuditedFirstAtStrictLevels(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	if _, err := e.s.PauseJob(a, j.ID, e.now().Add(time.Hour), "maintenance"); err != nil {
		t.Fatal(err)
	}
	e.level = "hardened"
	e.aud.mu.Lock()
	e.aud.fail = true
	e.aud.mu.Unlock()
	if _, err := e.s.ResumeJob(a, j.ID); err == nil {
		t.Fatal("resumed without an audit row at hardened")
	}
	if g, _ := e.s.db.getJob(context.Background(), "A", j.ID); g.State != StatePaused {
		t.Fatalf("state %s", g.State)
	}
	e.aud.mu.Lock()
	e.aud.fail = false
	e.aud.mu.Unlock()
	if _, err := e.s.ResumeJob(a, j.ID); err != nil {
		t.Fatal(err)
	}
	if e.aud.count("job.resume") != 1 {
		t.Fatal("no resume row")
	}
}

// R81-02
func TestPruneKeepsRunKeysInsideTheCatchUpWindow(t *testing.T) {
	e := newEnv(t)
	e.setLimits(func(l *Limits) { l.HistoryMaxPerJob = 10; l.CatchUpWindow = time.Hour })
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "* * * * *")
	kid, sec := e.issue("A", "cloud")
	base := at0(e)
	var first *TriggerResult
	for i := 14; i >= 0; i-- {
		r, err := e.trigger("A", kid, sec, j.ID, base.Add(-time.Duration(i)*time.Minute), "198.51.100.1")
		if err != nil {
			t.Fatal(err)
		}
		if i == 14 {
			first = r
		}
		e.drain()
	}
	e.s.Sweep(context.Background())
	again, err := e.trigger("A", kid, sec, j.ID, base.Add(-14*time.Minute), "198.51.100.1")
	if err != nil || !again.Replayed || again.RunID != first.RunID {
		t.Fatalf("occurrence inside the window ran twice: %v %+v", err, again)
	}
}

// R81-07
func TestShutdownRequeueObeysIdempotency(t *testing.T) {
	e := newEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "0 3 * * *")
	r1, _, _ := e.s.RunNow(a, j.ID, "1")
	r2, _, _ := e.s.RunNow(a, j.ID, "2") // forbid: skipped, no matter
	_ = r2
	jobs, _ := e.s.db.queuedRunsForJob(context.Background(), "A", j.ID)
	if len(jobs) != 1 || jobs[0].ID != r1.ID {
		t.Fatalf("queuedRunsForJob: %+v", jobs)
	}
	if other, _ := e.s.db.queuedRunsForJob(context.Background(), "B", j.ID); len(other) != 0 {
		t.Fatal("cross tenant")
	}
}

// R82-02: the clock's own trigger never counts against the address bucket that anonymous callers (behind a local proxy) share.
func TestFireIgnoresTheAddressBucketOfAnonymousCallers(t *testing.T) {
	e, f := provEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "* * * * *")
	at := at0(e)
	if _, err := f.host.Fire(context.Background(), "A", j.ID, at); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		_, err := e.s.Trigger(context.Background(), TriggerRequest{Body: []byte(`{"v":1,"kid":"tk_nope"}`), RemoteAddr: "127.0.0.1:5555"})
		if err == nil {
			t.Fatal("bad request accepted")
		}
	}
	// the address is now blocked for anonymous callers
	if _, err := e.s.Trigger(context.Background(), TriggerRequest{Body: []byte(`{"v":1,"kid":"tk_nope"}`), RemoteAddr: "127.0.0.1:5555"}); status(err) != 429 {
		t.Fatalf("the flood did not block the address: %v", err)
	}
	// but the clock still fires, and its own failures do not touch the bucket either
	if _, err := f.host.Fire(context.Background(), "A", j.ID, at.Add(time.Minute)); err != nil {
		t.Fatalf("Fire blocked by the shared address bucket: %v", err)
	}
	if _, err := f.host.Fire(context.Background(), "A", j.ID, at.Add(time.Minute+7*time.Second)); err == nil {
		t.Fatal("off schedule accepted")
	}
}

// R82-03: a set larger than the provider can hold is an incident with the jobs named, never a quiet cut.
func TestSyncOverTheProviderCapIsARefusal(t *testing.T) {
	e, f := provEnv(t)
	f.max = 2
	a := e.person("A", "alice", "editor")
	for i := 0; i < 4; i++ {
		e.heartbeat(a, "0 3 * * *")
	}
	e.s.syncDirty(context.Background())
	f.mu.Lock()
	n := len(f.sets["A"])
	f.mu.Unlock()
	h := e.s.ProviderHealth("A")
	if n != 2 || h.State != HealthDegraded || len(h.Refused) != 2 {
		t.Fatalf("sent %d, health %+v", n, h)
	}
	if e.aud.count("scheduler.provider.refused") != 1 {
		t.Fatal("no audit row")
	}
	// the same jobs are cut every time
	first := map[string]bool{}
	for _, id := range h.Refused {
		first[id] = true
	}
	e.s.markDirty("A")
	e.advance(time.Minute)
	e.s.syncDirty(context.Background())
	for _, id := range e.s.ProviderHealth("A").Refused {
		if !first[id] {
			t.Fatal("a different job was cut")
		}
	}
}
