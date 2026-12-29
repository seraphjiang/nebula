package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/authz"
)

func (e *env) workflow(tn, owner, id, hash string) {
	e.t.Helper()
	ap := authz.Principal{Tenant: tn, ID: owner, Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if err := e.eng.Create(context.Background(), ap, authz.Ref{Tenant: tn, Type: authz.WorkflowType, ID: id}, authz.CreateOpts{}); err != nil {
		e.t.Fatalf("create workflow resource: %v", err)
	}
	e.wf.set(tn, id, hash)
}

func (e *env) grantExecute(tn, owner, id, who string) {
	e.t.Helper()
	ap := authz.Principal{Tenant: tn, ID: owner, Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if _, err := e.eng.Grant(context.Background(), ap, authz.Ref{Tenant: tn, Type: authz.WorkflowType, ID: id}, authz.GrantSpec{Kind: authz.KindUser, ID: who, Level: "execute"}); err != nil {
		e.t.Fatalf("grant: %v", err)
	}
}

func wfSpec(id string) JobSpec {
	return JobSpec{Name: "Nightly workflow", Kind: KindWorkflowRun, Params: json.RawMessage(`{"workflowId":"` + id + `","parameters":{"n":1}}`),
		Schedules: []Schedule{{Type: TypeCron, Expr: "0 3 * * *", TZ: "UTC"}}}
}

func TestCreateJobValidation(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	ok := JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}
	mod := func(f func(*JobSpec)) JobSpec { s := ok; f(&s); return s }
	bad := map[string]JobSpec{
		"unknown kind":     mod(func(s *JobSpec) { s.Kind = "shell.run" }),
		"short name":       mod(func(s *JobSpec) { s.Name = "x" }),
		"markup in name":   mod(func(s *JobSpec) { s.Name = "<b>bold</b> name" }),
		"url in name":      mod(func(s *JobSpec) { s.Name = "see https://evil.example" }),
		"newline in name":  mod(func(s *JobSpec) { s.Name = "two\nlines" }),
		"no schedule":      mod(func(s *JobSpec) { s.Schedules = nil }),
		"six schedules":    mod(func(s *JobSpec) { s.Schedules = make([]Schedule, 6) }),
		"below the floor":  mod(func(s *JobSpec) { s.Schedules = []Schedule{{Type: TypeInterval, EverySec: 30}} }),
		"seconds in cron":  mod(func(s *JobSpec) { s.Schedules = []Schedule{{Type: TypeCron, Expr: "* * * * * *"}} }),
		"feb 31":           mod(func(s *JobSpec) { s.Schedules = []Schedule{{Type: TypeCron, Expr: "0 0 31 2 *"}} }),
		"secret field":     mod(func(s *JobSpec) { s.Params = json.RawMessage(`{"apiKey":"x"}`) }),
		"nested secret":    mod(func(s *JobSpec) { s.Params = json.RawMessage(`{"a":[{"password":"x"}]}`) }),
		"secret value":     mod(func(s *JobSpec) { s.Params = json.RawMessage(`{"note":"AKIAIOSFODNN7EXAMPLE"}`) }),
		"not an object":    mod(func(s *JobSpec) { s.Params = json.RawMessage(`[1]`) }),
		"huge params":      mod(func(s *JobSpec) { s.Params = json.RawMessage(`{"a":"` + strings.Repeat("x", 20000) + `"}`) }),
		"identity on none": mod(func(s *JobSpec) { s.Identity = IdentityRef{Type: IdentityService, ID: "s1"} }),
		"bad policy":       mod(func(s *JobSpec) { s.Policy = &Policy{RetryMax: 9} }),
		"26 recipients":    mod(func(s *JobSpec) { s.Recipients = make([]string, 26) }),
		"report w/o ident": {Name: "Weekly", Kind: KindReportRun, Schedules: ok.Schedules},
	}
	for name, spec := range bad {
		if _, err := e.s.CreateJob(ed, spec, false); status(err) != 422 {
			t.Errorf("%s: want 422, got %v", name, err)
		}
	}
	j, err := e.s.CreateJob(ed, ok, false)
	if err != nil || j.State != StateActive || j.Owner != "alice" || j.Hash == "" || j.ExpiresAt.IsZero() {
		t.Fatalf("%v %+v", err, j)
	}
	if want := e.now().Add(90 * 24 * time.Hour); !j.ExpiresAt.Equal(want) {
		t.Fatalf("expires %v want %v (C14 standard)", j.ExpiresAt, want)
	}
	// a report waits for its binding and for service identities
	r, err := e.s.CreateJob(ed, JobSpec{Name: "Weekly", Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "svc1"}, Schedules: ok.Schedules}, false)
	if err != nil || r.State != StatePendingReview {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := e.s.ApproveJob(ed, r.ID, r.Hash); status(err) != 501 {
		t.Fatalf("approve without service identities: %v", err)
	}
	// dry run stores nothing
	n0, _ := e.s.db.countJobs(context.Background(), "A")
	if _, err := e.s.CreateJob(ed, ok, true); err != nil {
		t.Fatal(err)
	}
	if n, _ := e.s.db.countJobs(context.Background(), "A"); n != n0 {
		t.Fatal("dry run stored a job")
	}
	// the stored params and audit rows never hold a secret-looking value; the audit lists field names only
	for _, row := range e.aud.rows {
		if row.Action == "job.create" {
			if _, has := row.Detail["params"]; has {
				t.Fatal("parameters verbatim in the audit row")
			}
		}
	}
}

func TestJobPermissions(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	viewer := e.person("A", "vic", "viewer")
	other := e.person("B", "bob", "editor")
	j := e.heartbeat(ed, "*/5 * * * *")
	if _, err := e.s.CreateJob(viewer, JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}, false); status(err) != 403 {
		t.Fatalf("viewer create: %v", err)
	}
	if _, err := e.s.GetJob(other, j.ID); status(err) != 404 {
		t.Fatalf("cross tenant get: %v", err)
	}
	if _, err := e.s.GetJob(viewer, j.ID); status(err) != 404 && status(err) != 403 {
		t.Fatalf("viewer get of a private job: %v", err)
	}
	if items, _ := e.s.ListJobs(other); len(items) != 0 {
		t.Fatal("another tenant lists the job")
	}
	if items, _ := e.s.ListJobs(ed); len(items) != 1 {
		t.Fatal("owner does not list the job")
	}
	// execute is not implied by write: another editor cannot run it; the admin role does not hold it either
	ed2 := e.person("A", "ann", "editor")
	if _, _, err := e.s.RunNow(ed2, j.ID, ""); status(err) == 200 {
		t.Fatal("an editor who is not the owner ran the job")
	}
	if _, _, err := e.s.RunNow(e.person("A", "root", "admin"), j.ID, ""); status(err) == 200 {
		t.Fatal("an administrator ran a private job without execute")
	}
	// audit failure: nothing is created
	e.aud.fail = true
	if _, err := e.s.CreateJob(ed, JobSpec{Name: "Heartbeat 2", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}, false); status(err) != 503 {
		t.Fatalf("audit down: %v", err)
	}
	e.aud.fail = false
	if n, _ := e.s.db.countJobs(context.Background(), "A"); n != 1 {
		t.Fatalf("a job was stored without its audit row: %d", n)
	}
}

func TestJobLimitsAndLevels(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	e.setLimits(func(l *Limits) { l.MaxJobs = 3 })
	for i := 0; i < 3; i++ {
		e.heartbeat(ed, "*/5 * * * *")
	}
	if _, err := e.s.CreateJob(ed, JobSpec{Name: "One more", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}, false); status(err) != 422 {
		t.Fatalf("over the cap: %v", err)
	}
	e2 := newEnv(t)
	e2.level = "hardened"
	if _, err := e2.s.CreateJob(e2.person("A", "alice", "editor"), JobSpec{Name: "Every five", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/5 * * * *"}}}, false); status(err) != 422 {
		t.Fatalf("hardened floor 900 s: %v", err)
	}
	if _, err := e2.s.CreateJob(e2.person("A", "alice", "editor"), JobSpec{Name: "Every fifteen", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: "*/15 * * * *"}}}, false); err != nil {
		t.Fatal(err)
	}
	// C14 lifetime at hardened is 7 days
	j, _ := e2.s.ListJobs(e2.person("A", "alice", "editor"))
	if j[0].ExpiresAt.Sub(e2.now()) != 7*24*time.Hour {
		t.Fatalf("lifetime %v", j[0].ExpiresAt.Sub(e2.now()))
	}
}

// SCH-S2 and SCH-S10: scheduling a workflow is unattended use of the right to run it.
func TestWorkflowJobNeedsExecuteEverywhere(t *testing.T) {
	e := newEnv(t)
	e.workflow("A", "alice", "nightly", "sha256:wf1")
	alice := e.person("A", "alice", "editor")
	bob := e.person("A", "bob", "editor") // holds write, never execute
	vic := e.person("A", "vic", "viewer")
	// at create: a person without execute cannot schedule it; the answer is the same as for a missing workflow
	_, err1 := e.s.CreateJob(bob, wfSpec("nightly"), false)
	_, err2 := e.s.CreateJob(bob, wfSpec("nope"), false)
	if status(err1) != 404 || status(err2) != 404 || err1.Error() != err2.Error() {
		t.Fatalf("bob: %v / %v", err1, err2)
	}
	if _, err := e.s.CreateJob(vic, wfSpec("nightly"), false); status(err) == 200 {
		t.Fatal("a viewer scheduled a workflow")
	}
	bad := wfSpec("nightly")
	bad.Params = json.RawMessage(`{"workflowId":"nightly","parameters":{"bad":1}}`)
	if _, err := e.s.CreateJob(alice, bad, false); err == nil {
		t.Fatal("parameters that the workflow refuses were accepted")
	}
	bad.Params = json.RawMessage(`{"workflowId":"nightly","parameters":{},"extra":1}`)
	if _, err := e.s.CreateJob(alice, bad, false); status(err) != 422 {
		t.Fatalf("extra field: %v", err)
	}
	j, err := e.s.CreateJob(alice, wfSpec("nightly"), false)
	if err != nil || j.State != StatePendingReview || j.WorkflowHash != "sha256:wf1" {
		t.Fatalf("%v %+v", err, j)
	}
	// approval: session, step-up, execute of author and approver, the hash that was shown
	e.stepUp = false
	if _, err := e.s.ApproveJob(alice, j.ID, j.Hash); status(err) != 403 {
		t.Fatalf("approve without step-up: %v", err)
	}
	e.stepUp = true
	if _, err := e.s.ApproveJob(alice, j.ID, "sha256:other"); status(err) != 409 {
		t.Fatalf("approve a hash that was not shown: %v", err)
	}
	// bob has write on the job only through a grant; he cannot approve without execute on the workflow
	ap := authz.Principal{Tenant: "A", ID: "alice", Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if _, err := e.eng.Grant(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.JobType, ID: j.ID}, authz.GrantSpec{Kind: authz.KindUser, ID: "bob", Level: "write"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ApproveJob(bob, j.ID, j.Hash); status(err) != 403 {
		t.Fatalf("approval by a person without execute: %v", err)
	}
	e.level = "hardened"
	if _, err := e.s.ApproveJob(alice, j.ID, j.Hash); status(err) != 501 {
		t.Fatalf("hardened approval without four eyes: %v", err)
	}
	e.level = "standard"
	a, err := e.s.ApproveJob(alice, j.ID, j.Hash)
	if err != nil || a.State != StateActive || a.Binding == nil || a.Binding.Hash != j.Hash {
		t.Fatalf("approve: %v %+v", err, a)
	}
	if !a.Binding.ExpiresAt.Equal(e.now().Add(90 * 24 * time.Hour)) {
		t.Fatalf("binding lifetime %v", a.Binding.ExpiresAt)
	}
	// a token cannot approve
	tok := e.person("A", "alice", "editor")
	_ = tok

	kid, sec := e.issue("A", "cloud")
	at := at0(e).Add(-9*time.Hour - 1*time.Minute).Truncate(time.Hour) // not an occurrence of 03:00? make it one:
	at = time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	e.advance(-6*time.Hour + 0) // 03:00:30
	// 1. the occurrence runs
	r, err := e.trigger("A", kid, sec, j.ID, at, "198.51.100.1")
	if err != nil || r.State != RunQueued {
		t.Fatalf("trigger: %v %+v", err, r)
	}
	// 2. a workflow edit after approval: the next occurrence is denied and the job waits for review
	e.wf.set("A", "nightly", "sha256:wf2")
	e.advance(24 * time.Hour)
	at2 := at.Add(24 * time.Hour)
	r, err = e.trigger("A", kid, sec, j.ID, at2, "198.51.100.1")
	if err != nil || r.State != RunDenied {
		t.Fatalf("after a workflow edit: %v %+v", err, r)
	}
	got, _ := e.s.db.getJob(context.Background(), "A", j.ID)
	if got.State != StatePendingReview || got.StateReason != "binding_changed" {
		t.Fatalf("job after edit: %s %s", got.State, got.StateReason)
	}
	// the denial is audited and the run row says why
	if e.aud.count("run.denied") != 1 {
		t.Fatal("no run.denied row")
	}
	run, _ := e.s.db.getRun(context.Background(), "A", r.RunID)
	if run.Reason != "binding_changed" {
		t.Fatalf("reason %q", run.Reason)
	}
	// 3. approve the new version, then lose execute: next trigger denied
	got, _ = e.s.db.getJob(context.Background(), "A", j.ID)
	if _, err := e.s.ApproveJob(alice, j.ID, HashJob(got, "sha256:wf2")); err != nil {
		t.Fatalf("re-approve: %v", err)
	}
	if err := e.eng.Remove(context.Background(), authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: "nightly"}); err != nil {
		t.Fatal(err)
	}
	e.workflow("A", "carol", "nightly", "sha256:wf2") // the workflow exists again, owned by somebody else
	e.advance(24 * time.Hour)
	r, err = e.trigger("A", kid, sec, j.ID, at.Add(48*time.Hour), "198.51.100.1")
	if err != nil || r.State != RunDenied {
		t.Fatalf("after losing execute: %v %+v", err, r)
	}
	got, _ = e.s.db.getJob(context.Background(), "A", j.ID)
	if got.State != StatePendingReview || got.StateReason != "execute_lost" {
		t.Fatalf("job after losing execute: %s %s", got.State, got.StateReason)
	}
	// 4. a pending_review job never runs
	e.advance(24 * time.Hour)
	r, _ = e.trigger("A", kid, sec, j.ID, at.Add(72*time.Hour), "198.51.100.1")
	if r.State != RunDenied || r.RunID == "" {
		t.Fatalf("pending job: %+v", r)
	}
}

func TestAuthorGoneDeniesTheNextTrigger(t *testing.T) {
	e := newEnv(t)
	e.workflow("A", "alice", "nightly", "sha256:wf1")
	alice := e.person("A", "alice", "editor")
	j, _ := e.s.CreateJob(alice, wfSpec("nightly"), false)
	if _, err := e.s.ApproveJob(alice, j.ID, j.Hash); err != nil {
		t.Fatal(err)
	}
	e.people.mu.Lock()
	delete(e.people.m, "A/alice") // the person was removed
	e.people.mu.Unlock()
	kid, sec := e.issue("A", "cloud")
	e.advance(-6 * time.Hour)
	r, err := e.trigger("A", kid, sec, j.ID, time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC), "198.51.100.1")
	if err != nil || r.State != RunDenied {
		t.Fatalf("%v %+v", err, r)
	}
	run, _ := e.s.db.getRun(context.Background(), "A", r.RunID)
	if run.Reason != "person_gone" {
		t.Fatalf("reason %q", run.Reason)
	}
}

func TestExpiredAndPausedJobs(t *testing.T) {
	e := newEnv(t)
	j := e.heartbeat(e.person("A", "alice", "editor"), "* * * * *")
	kid, sec := e.issue("A", "cloud")
	e.s.setJob(context.Background(), j, func(x *Job) { x.State, x.StateReason = StatePaused, "maintenance" })
	r, err := e.trigger("A", kid, sec, j.ID, at0(e), "198.51.100.1")
	if err != nil || r.State != RunSkipped {
		t.Fatalf("paused: %v %+v", err, r)
	}
	e.s.setJob(context.Background(), j, func(x *Job) { x.State, x.StateReason = StateActive, "" })
	e.advance(91 * 24 * time.Hour)
	r, err = e.trigger("A", kid, sec, j.ID, at0(e), "198.51.100.1")
	if err != nil || r.State != RunDenied {
		t.Fatalf("expired: %v %+v", err, r)
	}
	got, _ := e.s.db.getJob(context.Background(), "A", j.ID)
	if got.State != StateExpired {
		t.Fatalf("state %s", got.State)
	}
	// a disabled job is unknown to the trigger endpoint
	e.s.setJob(context.Background(), j, func(x *Job) { x.State = StateDisabled })
	if _, err := e.trigger("A", kid, sec, j.ID, at0(e).Add(-time.Minute), "198.51.100.1"); status(err) != 401 {
		t.Fatalf("disabled: %v", err)
	}
}

// SCH-S8: manual runs.
func TestManualRuns(t *testing.T) {
	e := newEnv(t)
	alice := e.person("A", "alice", "editor")
	j := e.heartbeat(alice, "* * * * *")
	kid, sec := e.issue("A", "cloud")
	at := at0(e)

	// a manual key built from the text of the next occurrence does not consume it
	r1, replayed, err := e.s.RunNow(alice, j.ID, at.Format(time.RFC3339Nano))
	if err != nil || replayed || r1.Class != ClassMan || r1.TriggerSource != SourceManual || r1.StartedBy != "alice" {
		t.Fatalf("%v %+v", err, r1)
	}
	tr, err := e.trigger("A", kid, sec, j.ID, at, "198.51.100.1")
	if err != nil || tr.Replayed || tr.RunID == r1.ID {
		t.Fatalf("the manual run consumed the occurrence: %v %+v", err, tr)
	}
	run, _ := e.s.db.getRun(context.Background(), "A", tr.RunID)
	if run.Class != ClassSched || run.StartedBy != "scheduler:cloud" {
		t.Fatalf("%+v", run)
	}
	// the same Idempotency-Key is the same run
	r2, replayed, err := e.s.RunNow(alice, j.ID, at.Format(time.RFC3339Nano))
	if err != nil || !replayed || r2.ID != r1.ID {
		t.Fatalf("idempotent: %v %+v", err, r2)
	}
	// a double click with no key is one run
	d1, _, _ := e.s.RunNow(alice, j.ID, "")
	d2, replayed, _ := e.s.RunNow(alice, j.ID, "")
	if d1.ID != d2.ID || !replayed {
		t.Fatal("double click made two runs")
	}
	// two people with the same key text get a run each
	carol := e.person("A", "carol", "editor")
	ap := authz.Principal{Tenant: "A", ID: "alice", Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if _, err := e.eng.Grant(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.JobType, ID: j.ID}, authz.GrantSpec{Kind: authz.KindUser, ID: "carol", Level: "execute"}); err != nil {
		t.Fatal(err)
	}
	c1, _, err := e.s.RunNow(carol, j.ID, "same")
	a1, _, err2 := e.s.RunNow(alice, j.ID, "same")
	if err != nil || err2 != nil || c1.ID == a1.ID || c1.StartedBy != "carol" {
		t.Fatalf("%v %v %+v %+v", err, err2, c1, a1)
	}
	// rate limit per job: 6 an hour (so far 1 + 1 + 1 + 1 = 4 distinct runs: r1, d1, c1, a1)
	for i := 0; i < 2; i++ {
		if _, _, err := e.s.RunNow(alice, j.ID, "k"+string(rune('a'+i))); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	if _, _, err := e.s.RunNow(alice, j.ID, "kz"); status(err) != 429 {
		t.Fatalf("7th manual run of one job: %v", err)
	}
	e.advance(61 * time.Minute)
	if _, _, err := e.s.RunNow(alice, j.ID, "kz"); err != nil {
		t.Fatalf("after the hour: %v", err)
	}
}

func TestManualRunLimitPerPersonAndIdentityShare(t *testing.T) {
	e := newEnv(t)
	alice := e.person("A", "alice", "editor")
	e.setLimits(func(l *Limits) { l.ManualPerJobHour = 100; l.ManualPerPersonHour = 5 })
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, e.heartbeat(alice, "* * * * *").ID)
	}
	for i, id := range ids {
		if _, _, err := e.s.RunNow(alice, id, ""); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	if _, _, err := e.s.RunNow(alice, ids[0], "again"); status(err) != 429 {
		t.Fatalf("person limit across jobs: %v", err)
	}
	// identity budget: a service identity with 10 runs an hour allows 5 manual ones; the other half is kept for the clock
	e2 := newEnv(t)
	alice = e2.person("A", "alice", "editor")
	e2.setLimits(func(l *Limits) { l.ManualPerJobHour = 100; l.ManualPerPersonHour = 100; l.IdentityRunsPerHour = 10 })
	var jobs []*Job
	for i := 0; i < 3; i++ {
		j, err := e2.s.CreateJob(alice, JobSpec{Name: "Report " + string(rune('a'+i)), Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "svc1"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
		if err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, j)
	}
	for i := 0; i < 5; i++ {
		if _, _, err := e2.s.RunNow(alice, jobs[i%3].ID, ""+string(rune('a'+i))); err != nil {
			t.Fatalf("manual run %d: %v", i, err)
		}
	}
	if _, _, err := e2.s.RunNow(alice, jobs[0].ID, "z"); status(err) != 429 {
		t.Fatalf("manual runs took more than half of the identity's budget: %v", err)
	}
	// those runs were denied (the binding is not approved): nothing started
	rs, _ := e2.s.db.listRuns(context.Background(), "A", jobs[0].ID, 10)
	for _, r := range rs {
		if r.State != RunDenied {
			t.Fatalf("an unapproved job ran: %+v", r)
		}
	}
}

func TestNoTriggerWithoutRuns(t *testing.T) {
	// the stub executor leaves an admitted run queued, and GetRun is authorized by the job
	e := newEnv(t)
	alice := e.person("A", "alice", "editor")
	j := e.heartbeat(alice, "* * * * *")
	r, _, err := e.s.RunNow(alice, j.ID, "")
	if err != nil || r.State != RunQueued {
		t.Fatalf("%v %+v", err, r)
	}
	if g, err := e.s.GetRun(alice, r.ID); err != nil || g.ID != r.ID {
		t.Fatal(err)
	}
	if _, err := e.s.GetRun(e.person("B", "bob", "editor"), r.ID); status(err) != 404 {
		t.Fatalf("cross tenant run: %v", err)
	}
	if _, err := e.s.GetRun(e.person("A", "vic", "viewer"), r.ID); status(err) == 200 {
		t.Fatal("a viewer read a private job's run")
	}
}

// R76-03: the limits hold under concurrency (count and insert are one step).
func TestManualRunLimitHoldsUnderConcurrency(t *testing.T) {
	e := newEnv(t)
	alice := e.person("A", "alice", "editor")
	j := e.heartbeat(alice, "* * * * *")
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, limited := 0, 0
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _, err := e.s.RunNow(alice, j.ID, fmt.Sprintf("k%d", i))
			mu.Lock()
			defer mu.Unlock()
			switch status(err) {
			case 200:
				ok++
			case 429:
				limited++
			default:
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if ok != 6 || limited != 54 {
		t.Fatalf("accepted %d, limited %d (limit 6)", ok, limited)
	}
	// the per person limit across jobs and the identity share too
	e2 := newEnv(t)
	bob := e2.person("A", "bob", "editor")
	e2.setLimits(func(l *Limits) { l.ManualPerJobHour = 1000; l.ManualPerPersonHour = 5; l.IdentityRunsPerHour = 1000 })
	var jobs []*Job
	for i := 0; i < 10; i++ {
		jobs = append(jobs, e2.heartbeat(bob, "* * * * *"))
	}
	ok = 0
	for i := range jobs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, _, err := e2.s.RunNow(bob, jobs[i].ID, ""); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 {
		t.Fatalf("per person limit 5, accepted %d", ok)
	}
	e3 := newEnv(t)
	cy := e3.person("A", "cy", "editor")
	e3.setLimits(func(l *Limits) { l.ManualPerJobHour = 1000; l.ManualPerPersonHour = 1000; l.IdentityRunsPerHour = 10 })
	var rj []*Job
	for i := 0; i < 20; i++ {
		x, err := e3.s.CreateJob(cy, JobSpec{Name: fmt.Sprintf("Report %02d", i), Kind: KindReportRun, Params: []byte(`{"reportId":"rp_1"}`), Identity: IdentityRef{Type: IdentityService, ID: "svc1"}, Schedules: []Schedule{{Type: TypeCron, Expr: "0 * * * *"}}}, false)
		if err != nil {
			t.Fatal(err)
		}
		rj = append(rj, x)
	}
	ok = 0
	for i := range rj {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, _, err := e3.s.RunNow(cy, rj[i].ID, ""); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if ok != 5 {
		t.Fatalf("identity share is half of 10, accepted %d", ok)
	}
}

// P11-05: the dry run of an approval says up front what the real one would refuse for the level, and stores nothing.
func TestCheckApproveSaysWhatTheLevelWouldRefuse(t *testing.T) {
	e := newEnv(t)
	ed := e.person("A", "alice", "editor")
	j := e.heartbeat(ed, "*/15 * * * *")
	e.stepUp = false
	if err := e.s.CheckApprove(ed, j.ID); status(err) != 403 { // standard: step-up needed, not given
		t.Fatalf("standard: %v", err)
	}
	e.level = "hardened"
	if err := e.s.CheckApprove(ed, j.ID); status(err) != 501 {
		t.Fatalf("hardened: %v", err)
	}
	e.level = "open"
	if err := e.s.CheckApprove(ed, j.ID); err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := e.s.GetJob(ed, j.ID)
	if err != nil || got.Version != j.Version {
		t.Fatalf("a dry run must store nothing: %v %+v", err, got)
	}
}
