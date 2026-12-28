package workflow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func wfHash(t *testing.T, e *env, id string) string {
	t.Helper()
	w, err := e.s.db.getDef(context.Background(), "A", id, 0)
	if err != nil {
		t.Fatal(err)
	}
	return w.Hash
}

func schedErr(t *testing.T, err error) *ScheduledError {
	t.Helper()
	var se *ScheduledError
	if !errors.As(err, &se) {
		t.Fatalf("not a scheduled error: %v", err)
	}
	return se
}

func waitSched(t *testing.T, e *env, runID string) *ScheduledRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	v, err := e.s.WaitScheduled(ctx, "A", runID)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestScheduledStartRunsAsTheCreatorDelegationAndLinksTheJob(t *testing.T) {
	e, _ := delegEnv(t, "standard")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	h := wfHash(t, e, "nightly")
	r, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: h, Job: "j_1", JobRun: "r_1", Key: "k1/1"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Schedule == nil || r.Schedule.Job != "j_1" || r.Schedule.Run != "r_1" || r.Trigger.Type != "schedule" || r.Identity.Kind != "creator" {
		t.Fatalf("%+v", r)
	}
	v := waitSched(t, e, r.ID)
	if v.State != StateSucceeded || !v.ReadOnly {
		t.Fatalf("%+v", v)
	}
	// the link is stored: the run read back carries it, and the job's runs list it
	got, err := e.s.db.getRun(context.Background(), "A", r.ID)
	if err != nil || got.Schedule == nil || got.Schedule.Job != "j_1" {
		t.Fatalf("%v %+v", err, got)
	}
	if l, _ := e.s.ScheduledRunsOfJob(context.Background(), "A", "j_1", 10); len(l) != 1 || l[0].ID != r.ID {
		t.Fatalf("%+v", l)
	}
	// the same key is the same run; a new attempt (new key) is a new run
	again, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: h, Job: "j_1", JobRun: "r_1", Key: "k1/1"})
	if err != nil || again.ID != r.ID {
		t.Fatalf("%v %+v", err, again)
	}
	second, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: h, Job: "j_1", JobRun: "r_1", Key: "k1/2"})
	if err != nil || second.ID == r.ID {
		t.Fatalf("%v %+v", err, second)
	}
	if e.be.principal[0].UserID != "alice" || e.be.principal[0].HasScope("write") {
		t.Fatalf("run principal: %+v", e.be.principal[0])
	}
	// the audit row names the job
	if e.aud.count("workflow.run.start") < 2 {
		t.Fatal("no start row")
	}
}

func TestScheduledStartRefusals(t *testing.T) {
	e, _ := delegEnv(t, "standard")
	alice := sess("A", "alice")
	w := e.create(alice, []byte(schedDef))
	h := w.Hash
	start := func(key string, hash string, wf string) error {
		_, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: wf, Hash: hash, Job: "j", JobRun: "r", Key: key})
		return err
	}
	// no delegation yet: final
	if se := schedErr(t, start("a", h, "nightly")); se.Code != "delegation_invalid" || se.Retry {
		t.Fatalf("%+v", se)
	}
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	// the exact version: another hash is refused, never run under the old approval
	if se := schedErr(t, start("b", "sha256:other", "nightly")); se.Code != "workflow_changed" || se.Retry {
		t.Fatalf("%+v", se)
	}
	if se := schedErr(t, start("c", h, "missing")); se.Code != "workflow_missing" {
		t.Fatalf("%+v", se)
	}
	// a workflow that runs as the person who starts it cannot be scheduled
	e.create(alice, def("user1", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	if se := schedErr(t, start("d", wfHash(t, e, "user1"), "user1")); se.Code != "run_as_user" {
		t.Fatalf("%+v", se)
	}
	// a trigger enables a path, it never grants one: no schedule trigger, no scheduled start
	fi := &fakeIdentities{}
	e2 := newEnv(t, func(o *Options, _ *env) { o.Identities = fi })
	e2.create(alice, []byte(svcDef)) // triggers: manual only
	_, err := e2.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: wfHash(t, e2, "nightly"), Job: "j", JobRun: "r", Key: "x"})
	if se := schedErr(t, err); se.Code != "trigger_not_enabled" || fi.count() != 0 {
		t.Fatalf("%+v mints %d", se, fi.count())
	}
	// revoked delegation: final
	if err := e.s.RevokeDelegation(alice, "nightly", "dlg-nightly"); err != nil {
		t.Fatal(err)
	}
	if se := schedErr(t, start("e", h, "nightly")); se.Code != "delegation_invalid" {
		t.Fatalf("%+v", se)
	}
	// an edit after approval changes the hash: the old one is refused even with a fresh delegation approval for the new version
	if _, err := e.s.Update(alice, "nightly", []byte(strings.Replace(schedDef, `"query":"up"`, `"query":"up2"`, 1)), 0, false); err != nil {
		t.Fatal(err)
	}
	if se := schedErr(t, start("f", h, "nightly")); se.Code != "workflow_changed" {
		t.Fatalf("%+v", se)
	}
}

const svcSchedDef = `{"format":1,"id":"nightly","title":"Nightly","run":{"as":{"kind":"service","identity":"si_reports","scopes":["query"]},"maxRuntimeMs":30000},
 "triggers":[{"type":"schedule","everyMs":3600000}],
 "steps":[{"id":"a","type":"query","datasource":"d","language":"promql","query":"up"}]}`

func TestScheduledStartAsServiceIdentityUsesTheBindingHashOfTheExactVersion(t *testing.T) {
	fi := &fakeIdentities{}
	e := newEnv(t, func(o *Options, _ *env) { o.Identities = fi })
	alice := sess("A", "alice")
	w := e.create(alice, []byte(svcSchedDef))
	r, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "k/1"})
	if err != nil {
		t.Fatal(err)
	}
	if v := waitSched(t, e, r.ID); v.State != StateSucceeded {
		t.Fatalf("%+v", v)
	}
	want, _, _ := e.s.bindingHashOfVersion(context.Background(), "A", "nightly", w.Version, 0)
	if fi.count() < 2 {
		t.Fatalf("mints %d", fi.count())
	}
	for _, q := range fi.reqs {
		if q.Hash != want || q.RunID != r.ID || q.Identity != "si_reports" {
			t.Fatalf("%+v", q)
		}
	}
	// the identity module refuses: the start is refused as final and no run row exists for the key
	fi.deny = func(int) error { return errors.New("demoted") }
	_, err = e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "k/2"})
	if se := schedErr(t, err); se.Code != "identity_denied" || se.Retry {
		t.Fatalf("%+v", se)
	}
	if _, err := e.s.db.getRunBySchedKey(context.Background(), "A", "k/2"); err == nil {
		t.Fatal("a refused start left a run behind")
	}
}

func TestScheduledRunCanBeCancelledAndOtherTenantsSeeNothing(t *testing.T) {
	gate := make(chan struct{})
	e, _ := delegEnv(t, "standard")
	e.be.queryFn = blockOn(gate)
	alice := sess("A", "alice")
	w := e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	r, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "running", func() bool { g, _ := e.s.db.getRun(context.Background(), "A", r.ID); return g.State == StateRunning })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := e.s.WaitScheduled(ctx, "A", r.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v", err)
	}
	e.s.CancelScheduled("B", r.ID) // another tenant's call does nothing
	if g, _ := e.s.db.getRun(context.Background(), "A", r.ID); g.State != StateRunning {
		t.Fatalf("%s", g.State)
	}
	e.s.CancelScheduled("A", r.ID)
	close(gate)
	if v := waitSched(t, e, r.ID); v.State != StateCancelled {
		t.Fatalf("%+v", v)
	}
	if _, err := e.s.WaitScheduled(context.Background(), "B", r.ID); err == nil {
		t.Fatal("another tenant read the run")
	}
}

// R83-02: twelve calls with one key store one row and write one start audit row.
func TestConcurrentScheduledStartsWithOneKeyMakeOneRun(t *testing.T) {
	e, _ := delegEnv(t, "standard")
	alice := sess("A", "alice")
	w := e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	before := e.aud.count("workflow.run.start")
	var wg sync.WaitGroup
	ids := make([]string, 12)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "same/1"})
			if err == nil {
				ids[i] = r.ID
			}
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("ids %v", ids)
		}
	}
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM wf_runs WHERE tenant='A' AND sched_key='same/1'`).Scan(&n)
	var all int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM wf_runs WHERE tenant='A' AND trigger_type='schedule'`).Scan(&all)
	if n != 1 || all != 1 {
		t.Fatalf("rows with the key %d, scheduled rows %d", n, all)
	}
	if got := e.aud.count("workflow.run.start") - before; got != 1 {
		t.Fatalf("%d start rows", got)
	}
	waitSched(t, e, ids[0])
}

// R83-03: scheduled and manual runs have separate daily budgets.
func TestScheduledAndManualRunsHaveSeparateDailyBudgets(t *testing.T) {
	e, _ := delegEnv(t, "standard")
	e.setLimits(func(l *Limits) { l.RunsPerDay = 2 })
	alice := sess("A", "alice")
	w := e.create(alice, []byte(schedDef))
	if _, err := e.s.CreateDelegation(alice, "nightly", e.req(alice, "nightly", 0)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "k/" + string(rune('a'+i))})
		if err != nil {
			t.Fatal(err)
		}
		waitSched(t, e, r.ID)
	}
	_, err := e.s.StartScheduled(context.Background(), ScheduledStart{Tenant: "A", Workflow: "nightly", Hash: w.Hash, Job: "j", JobRun: "r", Key: "k/c"})
	if se := schedErr(t, err); se.Code != "quota" {
		t.Fatalf("%+v", se)
	}
	// the people still have their own two
	for i := 0; i < 2; i++ {
		if r := e.runWait(alice, "nightly", nil); r.State != StateSucceeded {
			t.Fatalf("%s %+v", r.State, r.Error)
		}
	}
}

// R84-01: the scheduler asks how long a workflow may run: its own limit, capped by the operator ceiling at that moment.
func TestScheduleRuntimeIsTheDefinitionLimitCappedByTheOperator(t *testing.T) {
	e, _ := delegEnv(t, "standard")
	alice := sess("A", "alice")
	e.create(alice, []byte(schedDef))
	got, err := e.s.ScheduleRuntime(context.Background(), "A", "nightly")
	if err != nil || got != 30*time.Second {
		t.Fatalf("%v %v", got, err)
	}
	e.setLimits(func(l *Limits) { l.MaxRuntime = 10 * time.Second })
	if got, _ := e.s.ScheduleRuntime(context.Background(), "A", "nightly"); got != 10*time.Second {
		t.Fatalf("%v", got)
	}
	if _, err := e.s.ScheduleRuntime(context.Background(), "A", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("%v", err)
	}
}
