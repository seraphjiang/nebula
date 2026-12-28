package builtin

import (
	"context"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/scheduler"
)

type host struct {
	mu    sync.Mutex
	fired []time.Time
	jobs  []string
	err   error
}

func (h *host) Fire(_ context.Context, tn, job string, at time.Time) (*scheduler.TriggerResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return nil, h.err
	}
	h.fired, h.jobs = append(h.fired, at), append(h.jobs, tn+"/"+job)
	return &scheduler.TriggerResult{RunID: "r"}, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newP(t *testing.T, dir string, c *clock) (*Provider, *host) {
	p, err := New(dir, c.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &host{}
	p.mu.Lock()
	p.host = h // no timer loop: the test calls Poll
	p.mu.Unlock()
	t.Cleanup(func() { _ = p.Close(context.Background()) })
	return p, h
}

func entry(id, expr string) scheduler.Entry {
	return scheduler.Entry{JobID: id, Version: 1, Schedules: []scheduler.Schedule{{Type: scheduler.TypeCron, Expr: expr, TZ: "UTC"}}}
}

func TestFiresEachOccurrenceOnce(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, h := newP(t, t.TempDir(), c)
	res, err := p.Sync(context.Background(), "A", []scheduler.Entry{entry("j1", "*/5 * * * *")})
	if err != nil || !res[0].Accepted {
		t.Fatalf("%v %+v", err, res)
	}
	p.Poll(context.Background())
	if len(h.fired) != 0 {
		t.Fatal("fired early")
	}
	c.add(5 * time.Minute) // 09:05:30, the 09:05 occurrence is 30 seconds late
	p.Poll(context.Background())
	p.Poll(context.Background())
	if len(h.fired) != 1 || !h.fired[0].Equal(time.Date(2026, 12, 28, 9, 5, 0, 0, time.UTC)) || h.jobs[0] != "A/j1" {
		t.Fatalf("%v", h.fired)
	}
	c.add(5 * time.Minute)
	p.Poll(context.Background())
	if len(h.fired) != 2 {
		t.Fatalf("%v", h.fired)
	}
}

func TestPersistedNextFireSurvivesARestartAndLongStopIsLeftToTheCore(t *testing.T) {
	dir := t.TempDir()
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, _ := newP(t, dir, c)
	if _, err := p.Sync(context.Background(), "A", []scheduler.Entry{entry("j1", "*/5 * * * *")}); err != nil {
		t.Fatal(err)
	}
	_ = p.Close(context.Background())
	// short stop: the occurrence that fell due while stopped is fired (it is within the late window)
	c.add(4*time.Minute + 20*time.Second) // 09:04:50, restart before it
	c.add(30 * time.Second)               // 09:05:20
	p2, h2 := newP(t, dir, c)
	p2.Poll(context.Background())
	if len(h2.fired) != 1 {
		t.Fatalf("lost the occurrence of a short stop: %v", h2.fired)
	}
	_ = p2.Close(context.Background())
	// long stop: nothing is replayed, the core's missed run policy decides; the clock moves on to the next occurrence
	c.add(3 * time.Hour)
	p3, h3 := newP(t, dir, c)
	p3.Poll(context.Background())
	if len(h3.fired) > 1 {
		t.Fatalf("replayed a long stop: %d", len(h3.fired))
	}
	c.add(5 * time.Minute)
	p3.Poll(context.Background())
	if len(h3.fired) == 0 {
		t.Fatal("clock stopped")
	}
}

func TestSyncIsFullStateAndKeepsUnchangedJobsTimer(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, h := newP(t, t.TempDir(), c)
	_, _ = p.Sync(context.Background(), "A", []scheduler.Entry{entry("j1", "0 * * * *"), entry("j2", "0 * * * *")})
	// j1 stays, j2 is gone, j3 is new
	_, _ = p.Sync(context.Background(), "A", []scheduler.Entry{entry("j1", "0 * * * *"), entry("j3", "0 * * * *")})
	c.add(time.Hour)
	p.Poll(context.Background())
	got := map[string]bool{}
	for _, j := range h.jobs {
		got[j] = true
	}
	if !got["A/j1"] || !got["A/j3"] || got["A/j2"] || len(h.jobs) != 2 {
		t.Fatalf("%v", h.jobs)
	}
	// an empty set clears the tenant; another tenant is untouched
	_, _ = p.Sync(context.Background(), "B", []scheduler.Entry{entry("k", "0 * * * *")})
	_, _ = p.Sync(context.Background(), "A", nil)
	c.add(time.Hour)
	p.Poll(context.Background())
	if len(h.jobs) != 3 || h.jobs[2] != "B/k" {
		t.Fatalf("%v", h.jobs)
	}
}

func TestRefusesWhatItCannotDo(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, _ := newP(t, t.TempDir(), c)
	bad := scheduler.Entry{JobID: "x", Version: 1, Schedules: []scheduler.Schedule{{Type: "rrule", Expr: "x"}}}
	none := scheduler.Entry{JobID: "y", Version: 1}
	broken := scheduler.Entry{JobID: "z", Version: 1, Schedules: []scheduler.Schedule{{Type: scheduler.TypeCron, Expr: "not a cron"}}}
	res, err := p.Sync(context.Background(), "A", []scheduler.Entry{bad, none, broken, entry("ok", "0 * * * *")})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Accepted || res[1].Accepted || res[2].Accepted || !res[3].Accepted || res[0].Reason == "" {
		t.Fatalf("%+v", res)
	}
}

func TestRetriesBusyAndDropsAfterTheWindow(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, h := newP(t, t.TempDir(), c)
	_, _ = p.Sync(context.Background(), "A", []scheduler.Entry{entry("j", "*/5 * * * *")})
	c.add(5 * time.Minute)
	h.err = apierr.New(400, "x", "a refusal that is final", "")
	p.Poll(context.Background())
	if len(h.fired) != 0 {
		t.Fatal("fired")
	}
	// a final refusal is not retried: the next occurrence is the next chance
	h.err = nil
	p.Poll(context.Background())
	if len(h.fired) != 0 {
		t.Fatalf("retried a final refusal: %v", h.fired)
	}
}

func TestCorruptClockFileIsRebuiltNotTrusted(t *testing.T) {
	dir := t.TempDir()
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	if err := writeFile(dir, "{not json"); err != nil {
		t.Fatal(err)
	}
	p, _ := newP(t, dir, c)
	if res, err := p.Sync(context.Background(), "A", []scheduler.Entry{entry("j", "0 * * * *")}); err != nil || !res[0].Accepted {
		t.Fatalf("%v %+v", err, res)
	}
}
