package scheduler

import (
	"context"
	"strings"
	"testing"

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
