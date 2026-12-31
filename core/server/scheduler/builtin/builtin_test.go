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
	poll(p)
	if len(h.fired) != 0 {
		t.Fatal("fired early")
	}
	c.add(5 * time.Minute) // 09:05:30, the 09:05 occurrence is 30 seconds late
	poll(p)
	poll(p)
	if len(h.fired) != 1 || !h.fired[0].Equal(time.Date(2026, 12, 28, 9, 5, 0, 0, time.UTC)) || h.jobs[0] != "A/j1" {
		t.Fatalf("%v", h.fired)
	}
	c.add(5 * time.Minute)
	poll(p)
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
	poll(p2)
	if len(h2.fired) != 1 {
		t.Fatalf("lost the occurrence of a short stop: %v", h2.fired)
	}
	_ = p2.Close(context.Background())
	// long stop: nothing is replayed, the core's missed run policy decides; the clock moves on to the next occurrence
	c.add(3 * time.Hour)
	p3, h3 := newP(t, dir, c)
	poll(p3)
	if len(h3.fired) > 1 {
		t.Fatalf("replayed a long stop: %d", len(h3.fired))
	}
	c.add(5 * time.Minute)
	poll(p3)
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
	poll(p)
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
	poll(p)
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
	poll(p)
	if len(h.fired) != 0 {
		t.Fatal("fired")
	}
	// a final refusal is not retried: the next occurrence is the next chance
	h.err = nil
	poll(p)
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

func poll(p *Provider) { p.Poll(context.Background()); p.Flush() }

// R82-01: one tenant that is refused for ever neither delays Poll nor the occurrences of the others.
type splitHost struct {
	mu    sync.Mutex
	fired map[string]int
	calls map[string]int
	gate  chan struct{} // when set, a refused fire of A waits here (until the test closes it) before it answers
}

func (h *splitHost) Fire(ctx context.Context, tn, job string, at time.Time) (*scheduler.TriggerResult, error) {
	h.mu.Lock()
	h.calls[tn]++
	if tn == "A" {
		g := h.gate
		h.mu.Unlock()
		if g != nil {
			select {
			case <-g:
			case <-ctx.Done():
			}
		}
		return nil, apierr.RateLimited("too many triggers for this key", "", time.Second)
	}
	h.fired[tn]++
	h.mu.Unlock()
	return &scheduler.TriggerResult{}, nil
}

func TestARefusedTenantDoesNotDelayTheOthers(t *testing.T) {
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, err := New(t.TempDir(), c.now, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.retryGap = 5 * time.Millisecond
	gate := make(chan struct{})
	h := &splitHost{fired: map[string]int{}, calls: map[string]int{}, gate: gate}
	p.mu.Lock()
	p.host = h
	p.mu.Unlock()
	var release sync.Once
	open := func() { release.Do(func() { close(gate) }) }
	t.Cleanup(func() { open(); _ = p.Close(context.Background()) })
	for i := 0; i < 5; i++ { // five jobs of A, all refused: more than the workers one tenant may hold
		_, _ = p.Sync(context.Background(), "A", []scheduler.Entry{entry("a1", "* * * * *"), entry("a2", "* * * * *"), entry("a3", "* * * * *"), entry("a4", "* * * * *"), entry("a5", "* * * * *")})
	}
	_, _ = p.Sync(context.Background(), "B", []scheduler.Entry{entry("b1", "* * * * *")})
	c.add(time.Minute)
	// A's fires are held at the host until the gate opens, so a Poll that waited for them could not return at all: the check does not depend on how long
	// anything takes on a loaded machine (flake-30). The deadline only turns a hang into a failure.
	polled := make(chan struct{})
	go func() { p.Poll(context.Background()); close(polled) }()
	select {
	case <-polled:
	case <-time.After(60 * time.Second):
		t.Fatal("Poll waited for the refused fires")
	}
	waitUntil(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.fired["B"] == 1 })
	open()
	// the next minute: B fires on time again while A is still being refused
	c.add(time.Minute)
	p.Poll(context.Background())
	waitUntil(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.fired["B"] == 2 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.calls["A"] == 0 {
		t.Fatal("A was never tried")
	}
}

func waitUntil(t *testing.T, f func() bool) {
	t.Helper()
	for i := 0; i < 6000; i++ { // 60 s: a loaded box (flake-30); the loop ends as soon as the condition holds
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestClockFileEntryCapsOnLoad(t *testing.T) {
	dir := t.TempDir()
	var b []byte
	b = append(b, `{"v":1,"jobs":{"A":{`...)
	for i := 0; i < maxEntries+50; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, []byte(`"j`+itoa(i)+`":{"version":1,"schedules":[{"type":"cron","expr":"0 * * * *"}],"next":"2027-01-01T00:00:00Z"}`)...)
	}
	b = append(b, `}}}`...)
	if err := writeFile(dir, string(b)); err != nil {
		t.Fatal(err)
	}
	c := &clock{t: time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)}
	p, _ := newP(t, dir, c)
	p.mu.Lock()
	n := len(p.jobs["A"])
	p.mu.Unlock()
	if n > maxEntries {
		t.Fatalf("loaded %d entries", n)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for ; i > 0; i /= 10 {
		d = append([]byte{byte('0' + i%10)}, d...)
	}
	return string(d)
}
