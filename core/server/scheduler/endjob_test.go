package scheduler

import (
	"context"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

func apiHint(err error) string { return apierr.From(err).Hint }

// R97-01: an ended job is terminal, no longer counts toward the job limit and never runs; ending needs `write` and widens nothing.
func TestAnEndedJobFreesItsSlotAndNeverRuns(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	other := e.person("A", "olga", "viewer")
	e.setLimits(func(l *Limits) { l.MaxJobs = 2 })
	a := e.heartbeat(ed, "*/5 * * * *")
	e.heartbeat(ed, "*/5 * * * *")
	spec := JobSpec{Name: "One more", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}
	_, err := e.s.CreateJob(ed, spec, false)
	if status(err) != 422 {
		t.Fatalf("over the cap: %v", err)
	}
	if strings.Contains(apiHint(err), "Delete") {
		t.Fatalf("the hint names an action that does not exist: %q", apiHint(err))
	}
	if _, err := e.s.EndJob(other, a.ID, "no right"); err == nil {
		t.Fatal("a person without write ended a job")
	}
	if _, err := e.s.EndJob(ed, a.ID, ""); err == nil {
		t.Fatal("ending needs a reason")
	}
	ended, err := e.s.EndJob(ed, a.ID, "replaced by a new job")
	if err != nil || ended.State != StateDisabled {
		t.Fatalf("%+v %v", ended, err)
	}
	if _, err := e.s.CreateJob(ed, spec, false); err != nil {
		t.Fatalf("the slot of an ended job is free: %v", err)
	}
	r, _, _ := e.s.RunNow(ed, a.ID, "x")
	if r != nil && r.State != RunDenied {
		t.Fatalf("an ended job does not run: %+v", r)
	}
	if _, err := e.s.ResumeJob(ed, a.ID); err == nil {
		t.Fatal("an ended job cannot be resumed")
	}
	if _, err := e.s.PauseJob(ed, a.ID, e.now().Add(60), "x"); err == nil {
		t.Fatal("an ended job cannot be paused back to life")
	}
	if _, err := e.s.EndJob(ed, a.ID, "again"); err != nil { // ending twice is harmless
		t.Fatal(err)
	}
	e.s.Sweep(context.Background())
	if g, _ := e.s.db.getJob(context.Background(), "A", a.ID); g.State != StateDisabled {
		t.Fatalf("the sweep revived it: %s", g.State)
	}
}

// R99-01: `disabled` (ended) is terminal. Every path that writes a job state refuses to leave it, each with its own test.
func endedJob(t *testing.T, e *env, ed context.Context) *Job {
	t.Helper()
	j := e.heartbeat(ed, "* * * * *")
	if _, err := e.s.EndJob(ed, j.ID, "replaced"); err != nil {
		t.Fatal(err)
	}
	return j
}

func stateOf(e *env, id string) string {
	g, err := e.s.db.getJob(context.Background(), "A", id)
	if err != nil {
		return "missing"
	}
	return g.State
}

func TestAnEndedJobIsNotApprovedAgain(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	j := endedJob(t, e, ed)
	_, err := e.s.ApproveJob(ed, j.ID, j.Hash)
	if status(err) != 409 || apierr.From(err).Code != "job_ended" {
		t.Fatalf("approve an ended job: %v", err)
	}
	if st := stateOf(e, j.ID); st != StateDisabled {
		t.Fatalf("state %s", st)
	}
	if err := e.s.CheckApprove(ed, j.ID); status(err) != 409 || apierr.From(err).Code != "job_ended" { // the dry run says so up front
		t.Fatalf("dry run: %v", err)
	}
	// the refusal comes before the hash is looked at: a wrong or empty hash gets the same answer
	for _, h := range []string{"", "sha256:wrong"} {
		if _, err := e.s.ApproveJob(ed, j.ID, h); apierr.From(err).Code != "job_ended" {
			t.Fatalf("hash %q: %v", h, err)
		}
	}
	// a person who may not write the job still gets the ordinary refusal, not a statement about its state
	if _, err := e.s.ApproveJob(e.person("A", "olga", "viewer"), j.ID, j.Hash); apierr.From(err).Code == "job_ended" {
		t.Fatal("the state of a job is not told to someone without write")
	}
}

func TestAnEndedIdentityJobIsNotBoundAndApprovedAgain(t *testing.T) {
	e := newEnv(t)
	fi := &fakeJobIdentities{bound: map[string]BoundJob{}}
	e.s.o.Identities = fi
	ed := e.person("A", "ed", "editor")
	j, err := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "si_x"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := e.s.BindingHash(context.Background(), "A", j.ID)
	fi.bound[j.ID] = BoundJob{Identity: "si_x", Hash: h, Scopes: []string{"read"}, Datasources: []string{"p"}} // a live binding, as after a re-bind
	if _, err := e.s.EndJob(ed, j.ID, "replaced"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ApproveJob(ed, j.ID, j.Hash); apierr.From(err).Code != "job_ended" {
		t.Fatalf("approve with a live binding: %v", err)
	}
	if st := stateOf(e, j.ID); st != StateDisabled {
		t.Fatalf("state %s", st)
	}
}

func TestNoOtherPathLeavesTheEndedState(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	ctx := context.Background()
	j := endedJob(t, e, ed)
	still := func(what string) {
		t.Helper()
		if st := stateOf(e, j.ID); st != StateDisabled {
			t.Fatalf("%s moved the ended job to %s", what, st)
		}
	}
	// resume and pause (people)
	if _, err := e.s.ResumeJob(ed, j.ID); err == nil {
		t.Fatal("resume")
	}
	still("resume")
	if _, err := e.s.PauseJob(ed, j.ID, e.now().Add(time.Hour), "x"); err == nil {
		t.Fatal("pause")
	}
	still("pause")
	// a manual run is denied and changes nothing
	if r, _, _ := e.s.RunNow(ed, j.ID, "i1"); r != nil && r.State != RunDenied {
		t.Fatalf("run now: %+v", r)
	}
	still("a manual run")
	// the sweep and the recheck hook, also long after the lifetime ran out (no expiry, no review state, no resume)
	e.s.Sweep(ctx)
	e.s.RecheckJob(ctx, "A", j.ID)
	still("the sweep")
	e.advance(100 * 24 * time.Hour)
	e.s.Sweep(ctx)
	e.s.RecheckJob(ctx, "A", j.ID)
	still("the sweep after the lifetime")
	// a stale background decision made from a copy read before the job ended: the resume of a pause that lapsed, an expiry, a review move, a denial
	stale := &Job{ID: j.ID, Tenant: "A", State: StatePaused, Kind: j.Kind}
	for name, f := range map[string]func(x *Job){
		"a late resume":      func(x *Job) { x.State, x.StateReason = StateActive, "" },
		"a late expiry":      func(x *Job) { x.State, x.StateReason = StateExpired, "lifetime" },
		"a late review move": func(x *Job) { x.State, x.StateReason = StatePendingReview, "binding" },
		"a late pause":       func(x *Job) { x.State, x.StateReason = StatePaused, "kind_missing" },
	} {
		e.s.setJob(ctx, stale, f)
		still(name)
	}
	// the trigger of a provider
	kid, sec := e.issue("A", "builtin")
	at := at0(e)
	if _, err := e.sendEnv(NewEnvelope("A", kid, sec, j.ID, at, e.now(), 5*time.Minute), "198.51.100.1"); status(err) != 401 {
		t.Fatalf("trigger: %v", err)
	}
	still("a trigger")
	if rs := e.runsOf(ed, j.ID); len(rs) != 0 {
		for _, r := range rs {
			if r.State != RunDenied && r.State != RunCancelled {
				t.Fatalf("an ended job has a live run: %+v", r)
			}
		}
	}
}

// R118: Status is the state of one job read at service level, for a caller that already authorised the person for what the job belongs to. It carries no
// body or owner, is tenant bound, and a missing job is a plain 404 (never confused with "not yours").
func TestStatusReadsWithoutThePersonCheckButOnlyTheState(t *testing.T) {
	e := newEnv(t)
	owner := e.person("A", "alice", "editor")
	stranger := e.person("A", "olga", "viewer")
	otherTenant := e.person("B", "bob", "editor")
	a := e.heartbeat(owner, "*/5 * * * *")
	if _, err := e.s.GetJob(stranger, a.ID); err == nil {
		t.Fatal("premise: the stranger cannot read the job")
	}
	st, err := e.s.Status(stranger, a.ID)
	if err != nil || st.ID != a.ID || st.State != a.State || st.Kind != KindHeartbeat {
		t.Fatalf("a stranger reads the state: %+v %v", st, err)
	}
	if _, err := e.s.Status(otherTenant, a.ID); status(err) != 404 {
		t.Fatalf("another tenant gets a plain 404: %v", err)
	}
	if _, err := e.s.Status(owner, "j_doesnotexist"); status(err) != 404 {
		t.Fatalf("a missing job is a plain 404: %v", err)
	}
	if _, err := e.s.Status(context.Background(), a.ID); err == nil {
		t.Fatal("no credential, no read")
	}
}
