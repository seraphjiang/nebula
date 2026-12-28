package scheduler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestJobViewNextRunLastRunAndNotScheduled(t *testing.T) {
	e, f := provEnv(t)
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "30 9 * * *")
	v := e.s.view(context.Background(), j, true)
	want := time.Date(2026, 12, 28, 9, 30, 0, 0, time.UTC)
	if v.NextRun == nil || !v.NextRun.Equal(want) || v.LastRun != nil || v.NotScheduled {
		t.Fatalf("%+v", v)
	}
	// a paused job has no next run
	if _, err := e.s.PauseJob(a, j.ID, e.now().Add(time.Hour), "maintenance"); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.s.db.getJob(context.Background(), "A", j.ID)
	if v := e.s.view(context.Background(), cur, false); v.NextRun != nil {
		t.Fatalf("paused job has a next run: %+v", v.NextRun)
	}
	e.advance(2 * time.Hour)
	e.s.Sweep(context.Background())
	cur, _ = e.s.db.getJob(context.Background(), "A", j.ID)
	// the last run is listed without its result and error text
	r := e.run(a, j.ID, "k")
	e.drain()
	_ = r
	v = e.s.view(context.Background(), cur, true)
	if v.LastRun == nil || v.LastRun.ResultSummary != "" || v.LastRun.State != RunSucceeded {
		t.Fatalf("%+v", v.LastRun)
	}
	// a job the clock refused says so
	f.refuse[j.ID] = true
	e.s.markDirty("A")
	e.advance(time.Minute)
	e.s.syncDirty(context.Background())
	v = e.s.view(context.Background(), cur, false)
	if !v.NotScheduled {
		t.Fatalf("%+v", v)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"nextRun"`) || !strings.Contains(string(b), `"notScheduled":true`) || strings.Contains(string(b), "Tenant") {
		t.Fatalf("%s", b)
	}
}
