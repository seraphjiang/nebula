package alerting

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// R96-01: a job that is not the group's current job never evaluates it.

func (ee *evalEnv) evalJob(g *GroupView, job, identity string) (GroupResult, error) {
	return ee.svc.EvaluateGroup(tenant.WithPrincipal(context.Background(), runP()), "A", g.ID, job, identity, "run1")
}

func supersededEnv(t *testing.T) (*evalEnv, *fakeJobs, *GroupView) {
	ee := newEvalEnv(t)
	fj := newFakeJobs()
	ee.svc.o.Jobs = fj
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.answer("q1", vec(1, map[string]string{"team": "web"}), nil)
	ee.approve(ee.ed, g)
	return ee, fj, g
}

func TestAnIntervalEditRetiresTheOldJobAtRunTime(t *testing.T) {
	ee, fj, g := supersededEnv(t)
	old := "job_" + g.ID
	if _, err := ee.evalJob(g, old, "si_alert"); err != nil {
		t.Fatalf("the current job evaluates: %v", err)
	}
	iv := Duration(5 * time.Minute)
	if _, err := ee.svc.UpdateGroup(as(ee.ed), g.ID, GroupUpdate{Interval: &iv}); err != nil {
		t.Fatal(err)
	}
	a := ee.approve(ee.ed, g)
	if a.Schedule.JobID == old || len(fj.jobs) != 2 {
		t.Fatalf("a second job is made: %+v %d", a.Schedule, len(fj.jobs))
	}
	runs := ee.executions()
	// the old job is still alive (a pause lapsed, the sweep resumed it): it is refused, with the same identity, and nothing changes
	ee.tick(25 * time.Hour)
	if _, err := ee.evalJob(g, old, "si_alert"); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("old job: %v", err)
	}
	if ee.executions() != runs {
		t.Fatal("a superseded job must not run a query")
	}
	if _, err := ee.evalJob(g, a.Schedule.JobID, "si_alert"); err != nil {
		t.Fatalf("the new job evaluates: %v", err)
	}
	// refused rounds are audited once per job per hour
	for i := 0; i < 5; i++ {
		_, _ = ee.evalJob(g, old, "si_alert")
	}
	if n := ee.aud.count("alerting.evaluate.superseded"); n != 1 {
		t.Fatalf("superseded rows: %d", n)
	}
	ee.tick(time.Hour)
	_, _ = ee.evalJob(g, old, "si_alert")
	if n := ee.aud.count("alerting.evaluate.superseded"); n != 2 {
		t.Fatalf("one more an hour later: %d", n)
	}
	if _, err := ee.evalJob(g, "", "si_alert"); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("no job id with a recorded job is refused: %v", err)
	}
}

func TestAnIdentityEditRefusesTheOldJobAsSuperseded(t *testing.T) {
	ee, fj, g := supersededEnv(t)
	old := "job_" + g.ID
	nid := "si_other"
	if _, err := ee.svc.UpdateGroup(as(ee.ed), g.ID, GroupUpdate{Identity: &nid}); err != nil {
		t.Fatal(err)
	}
	a := ee.approve(ee.ed, g)
	if a.Schedule == nil || a.Schedule.JobID == old || len(fj.jobs) != 2 {
		t.Fatalf("%+v", a.Schedule)
	}
	if _, err := ee.evalJob(g, old, "si_alert"); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("the old job is superseded, not an identity mismatch forever: %v", err)
	}
}

// unreadableOld stands for a second approver who cannot read the first job and cannot retire it.
type unreadableOld struct {
	*fakeJobs
	note string
}

func (u unreadableOld) Ensure(ctx context.Context, g GroupJobSpec) (JobInfo, error) {
	old := g.JobID
	g.JobID = "" // the approver cannot read the old job: it is treated as absent
	ji, err := u.fakeJobs.Ensure(ctx, g)
	if old != "" {
		ji.Note = u.note
	}
	return ji, err
}

func TestAReApproverWhoCannotReadTheOldJobStillStopsItAndSaysSo(t *testing.T) {
	ee, fj, g := supersededEnv(t)
	old := "job_" + g.ID
	ee.svc.o.Jobs = unreadableOld{fj, "The earlier evaluation job could not be paused."}
	iv := Duration(5 * time.Minute)
	if _, err := ee.svc.UpdateGroup(as(ee.ed), g.ID, GroupUpdate{Interval: &iv}); err != nil {
		t.Fatal(err)
	}
	a := ee.approve(ee.ed, g)
	if a.Schedule.JobID == old || !strings.Contains(a.Schedule.Reason, "could not be paused") {
		t.Fatalf("the failure to retire is in the schedule reason: %+v", a.Schedule)
	}
	if !strings.Contains(ee.aud.all(), "could not be paused") {
		t.Fatal("and in the audit row")
	}
	if _, err := ee.evalJob(g, old, "si_alert"); !errors.Is(err, ErrSuperseded) {
		t.Fatalf("old job: %v", err)
	}
}

func TestAGroupWithNoRecordedJobStillEvaluatesForAHandMadeJob(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	if _, err := ee.evalJob(g, "job_manual", "si_alert"); err != nil {
		t.Fatal(err)
	}
}

// R96-03: the fold bookkeeping does not grow without bound.
func TestFoldBookkeepingIsPruned(t *testing.T) {
	ee := newEvalEnv(t)
	g := ee.group(ee.ed, "api")
	ee.ruleQ(g, "Latency", "q1")
	ee.approve(ee.ed, g)
	ee.answer("q1", vec(1, map[string]string{"team": "web"}), nil)
	if _, err := ee.eval(g); err != nil {
		t.Fatal(err)
	}
	// stale entries of groups that no longer evaluate
	ee.svc.ev.mu.Lock()
	ee.svc.ev.quiet["A|gone1"] = &quietRounds{last: ee.now.Add(-3 * time.Hour), n: 2}
	ee.svc.ev.quiet["A|gone2"] = &quietRounds{last: ee.now.Add(-time.Minute), n: 1}
	ee.svc.ev.mu.Unlock()
	ee.tick(3 * time.Hour)
	if _, err := ee.eval(g); err != nil { // a written round prunes what is older than two windows
		t.Fatal(err)
	}
	ee.svc.ev.mu.Lock()
	n := len(ee.svc.ev.quiet)
	_, g1 := ee.svc.ev.quiet["A|gone1"]
	_, g2 := ee.svc.ev.quiet["A|gone2"]
	ee.svc.ev.mu.Unlock()
	if g1 || g2 || n != 1 {
		t.Fatalf("pruned: %d entries, gone1=%v gone2=%v", n, g1, g2)
	}
	// deleting a group drops its entry at once
	if err := ee.svc.DeleteGroup(as(ee.ed), g.ID); err != nil {
		t.Fatal(err)
	}
	ee.svc.ev.mu.Lock()
	n = len(ee.svc.ev.quiet)
	ee.svc.ev.mu.Unlock()
	if n != 0 {
		t.Fatalf("a deleted group leaves %d entries", n)
	}
}
