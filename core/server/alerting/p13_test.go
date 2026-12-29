package alerting

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// fakeJobs stands for the scheduler: Ensure makes a job (or refuses), Info reads it.
type fakeJobs struct {
	jobs    map[string]JobInfo
	ensureN int
	refuse  error
	state   string // state a new job gets
	seen    []GroupJobSpec
}

func newFakeJobs() *fakeJobs { return &fakeJobs{jobs: map[string]JobInfo{}, state: "active"} }

func (f *fakeJobs) Ensure(_ context.Context, g GroupJobSpec) (JobInfo, error) {
	f.ensureN++
	f.seen = append(f.seen, g)
	if g.JobID != "" {
		if j, ok := f.jobs[g.JobID]; ok && j.Identity == g.Identity && j.Every == g.Interval {
			if f.refuse != nil {
				return j, f.refuse
			}
			j.State = "active"
			f.jobs[j.ID] = j
			return j, nil
		}
	}
	if f.refuse != nil {
		return JobInfo{}, f.refuse
	}
	id := "job_" + g.GroupID
	if _, taken := f.jobs[id]; taken { // a replacement job is a new job, as the scheduler makes it
		id += "_" + string(rune('b'+len(f.jobs)-1))
	}
	j := JobInfo{ID: id, State: f.state, Identity: g.Identity, Every: g.Interval, Next: time.Date(2026, 12, 28, 10, 1, 0, 0, time.UTC)}
	f.jobs[j.ID] = j
	return j, nil
}

func (f *fakeJobs) Info(_ context.Context, id string) (JobInfo, error) {
	j, ok := f.jobs[id]
	if !ok {
		return JobInfo{}, ErrJobGone
	}
	return j, nil
}

func TestApprovingAGroupCreatesItsEvaluationJobAndTheViewSaysSo(t *testing.T) {
	e := newEnv(t)
	fj := newFakeJobs()
	e.svc.o.Jobs = fj
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	if g.Schedule != nil {
		t.Fatalf("a group nobody approved has no schedule to report: %+v", g.Schedule)
	}
	a := e.approve(ed, g)
	if fj.ensureN != 1 || a.Schedule == nil || a.Schedule.State != "scheduled" || a.Schedule.JobID != "job_"+g.ID || a.Schedule.Next == nil {
		t.Fatalf("approving schedules the job: n=%d %+v", fj.ensureN, a.Schedule)
	}
	if got := fj.seen[0]; got.Identity != g.Identity || got.Interval != time.Duration(g.Interval) || got.GroupName != "api alerts" || got.Tenant != "A" || got.JobID != "" {
		t.Fatalf("the job is made for what was approved: %+v", got)
	}
	if e.aud.count("alerting.group.schedule") != 1 {
		t.Fatal("scheduling is audited")
	}
	// the stored link survives: a later read says the same, and approving again reuses the job
	v, err := e.svc.GetGroup(as(ed), g.ID)
	if err != nil || v.Schedule == nil || v.Schedule.State != "scheduled" || v.Schedule.JobID != a.Schedule.JobID {
		t.Fatalf("read back: %+v %v", v.Schedule, err)
	}
	e.approve(ed, g)
	if fj.ensureN != 2 || len(fj.jobs) != 1 || fj.seen[1].JobID != a.Schedule.JobID {
		t.Fatalf("a second approval reuses the job: n=%d jobs=%d %+v", fj.ensureN, len(fj.jobs), fj.seen[1])
	}
}

func TestAnApprovedGroupWhoseJobCannotBeMadeSaysItIsNotScheduled(t *testing.T) {
	e := newEnv(t)
	fj := newFakeJobs()
	fj.refuse = apierr.Forbidden("forbidden", "you may not create jobs", "")
	e.svc.o.Jobs = fj
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	a := e.approve(ed, g) // the approval stands
	if a.State != "active" || a.Schedule == nil || a.Schedule.State != "not_scheduled" || !strings.Contains(a.Schedule.Reason, "you may not create jobs") {
		t.Fatalf("approved but not scheduled, with the reason: %s %+v", a.State, a.Schedule)
	}
	v, _ := e.svc.GetGroup(as(ed), g.ID)
	if v.Schedule.State != "not_scheduled" || !strings.Contains(v.Schedule.Reason, "Approve the group again") {
		t.Fatalf("a later read still says so: %+v", v.Schedule)
	}
	// approving again once the refusal is gone schedules it
	fj.refuse = nil
	if a2 := e.approve(ed, g); a2.Schedule.State != "scheduled" {
		t.Fatalf("retry: %+v", a2.Schedule)
	}
}

func TestTheScheduleFollowsTheJobState(t *testing.T) {
	e := newEnv(t)
	fj := newFakeJobs()
	e.svc.o.Jobs = fj
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	e.approve(ed, g)
	id := "job_" + g.ID
	for _, c := range []struct{ state, want string }{{"paused", "paused"}, {"pending_review", "waiting"}, {"expired", "not_scheduled"}, {"active", "scheduled"}} {
		j := fj.jobs[id]
		j.State, j.Reason = c.state, ""
		fj.jobs[id] = j
		v, _ := e.svc.GetGroup(as(ed), g.ID)
		if v.Schedule.State != c.want {
			t.Fatalf("job %s -> schedule %s, want %s", c.state, v.Schedule.State, c.want)
		}
	}
	delete(fj.jobs, id) // the job was removed
	if v, _ := e.svc.GetGroup(as(ed), g.ID); v.Schedule.State != "not_scheduled" || !strings.Contains(v.Schedule.Reason, "gone") {
		t.Fatalf("a missing job: %+v", v.Schedule)
	}
}

func TestWithoutASchedulerAnApprovedGroupIsNotScheduled(t *testing.T) {
	e := newEnv(t) // no Jobs wired
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	a := e.approve(ed, g)
	if a.Schedule == nil || a.Schedule.State != "not_scheduled" || !strings.Contains(a.Schedule.Reason, "no scheduler") {
		t.Fatalf("%+v", a.Schedule)
	}
}

func TestADeletedGroupLosesItsJobLink(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Jobs = newFakeJobs()
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	e.approve(ed, g)
	if err := e.svc.DeleteGroup(as(ed), g.ID); err != nil {
		t.Fatal(err)
	}
	if id, err := e.svc.db.groupJob(context.Background(), "A", g.ID); err != nil || id != "" {
		t.Fatalf("link kept: %q %v", id, err)
	}
}

func TestAnUnreadableJobIsUnknownNotRunning(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Jobs = unreadableJobs{newFakeJobs()}
	ed := editor("A", "ed", "prom")
	g := e.group(ed, "api alerts")
	e.rule(ed, g, "High latency", "prom")
	e.approve(ed, g)
	if v, _ := e.svc.GetGroup(as(ed), g.ID); v.Schedule.State != "unknown" {
		t.Fatalf("%+v", v.Schedule)
	}
}

type unreadableJobs struct{ *fakeJobs }

func (unreadableJobs) Info(context.Context, string) (JobInfo, error) {
	return JobInfo{}, errors.New("boom")
}

// X25.p13-9: the Audit log keeps every failure, denial and state change of an evaluation round, and folds routine rounds into one summary row an hour.
func TestRoutineEvaluationRoundsAreSummarisedInTheAuditLog(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(1, map[string]string{"team": "web"}), nil) // below the threshold: nothing changes
	for i := 0; i < 30; i++ {
		if _, err := ee.eval(g); err != nil {
			t.Fatal(err)
		}
		ee.tick(36 * time.Second)
	}
	// 30 rounds in 18 minutes: the first writes a summary, the rest are folded
	if n := ee.aud.count("alerting.evaluate"); n != 1 {
		t.Fatalf("routine rounds wrote %d rows, want 1", n)
	}
	// an hour later one more summary, which says how many rounds it covers
	ee.tick(time.Hour)
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	if n := ee.aud.count("alerting.evaluate"); n != 2 || !strings.Contains(ee.aud.all(), `"rounds":30`) {
		t.Fatalf("hourly summary: %d rows, %s", n, ee.aud.all())
	}
	// a state change is written at once
	ee.answer("q1", vec(9, map[string]string{"team": "web"}), nil)
	before := ee.aud.count("alerting.evaluate")
	if res, _ := ee.eval(g); res.Changes == 0 {
		t.Fatalf("the breach changes state: %+v", res)
	}
	if ee.aud.count("alerting.evaluate") != before+1 {
		t.Fatal("a state change is audited at once")
	}
	// so is every failed round, each one
	ee.answer("q1", nil, errors.New("boom"))
	ee.tick(time.Minute)
	b2 := ee.aud.count("alerting.evaluate")
	for i := 0; i < 2; i++ {
		if res, _ := ee.eval(g); res.Errors == 0 {
			t.Fatalf("an error round: %+v", res)
		}
		ee.tick(time.Minute)
	}
	if ee.aud.count("alerting.evaluate") < b2+2 {
		t.Fatalf("each failed round is audited: %d -> %d", b2, ee.aud.count("alerting.evaluate"))
	}
}
