// Package schedtest is the conformance kit for scheduler providers (X35.2e, SCHEDULER 21). Conform drives a provider through the Host interface
// with a recording host and checks the contract: full-state idempotent Sync, refusal of what it cannot do, one delivery per occurrence, nothing
// for a removed job, Health and an idempotent Close. The core side of late, early, duplicate and dropped deliveries is checked by the chaos
// suite of the core (tag schedulerfault) with the mock provider.
package schedtest

import (
	"context"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
)

// Driver is a provider under test and the way to move its clock.
type Driver struct {
	Provider scheduler.Provider
	// Advance moves the provider clock to t and lets it deliver what is due, then returns once the deliveries finished.
	Advance func(ctx context.Context, t time.Time)
}

// Factory builds a provider whose clock starts at start and attaches nothing: Conform attaches its own host.
type Factory func(t *testing.T, start time.Time) Driver

// Host records what a provider delivers.
type Host struct {
	mu    sync.Mutex
	fired []Fire
}

// Fire is one delivery.
type Fire struct {
	Tenant, Job string
	At          time.Time
}

func (h *Host) Fire(_ context.Context, tn, job string, at time.Time) (*scheduler.TriggerResult, error) {
	h.mu.Lock()
	h.fired = append(h.fired, Fire{tn, job, at})
	h.mu.Unlock()
	return &scheduler.TriggerResult{RunID: "r", State: "queued"}, nil
}

// Fired returns the deliveries so far.
func (h *Host) Fired() []Fire {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Fire(nil), h.fired...)
}

func (h *Host) count(job string) (n int) {
	for _, f := range h.Fired() {
		if f.Job == job {
			n++
		}
	}
	return
}

func cron(id, expr string) scheduler.Entry {
	return scheduler.Entry{JobID: id, Version: 1, Schedules: []scheduler.Schedule{{Type: scheduler.TypeCron, Expr: expr, TZ: "UTC"}}}
}

// Conform runs the contract checks against the factory.
func Conform(t *testing.T, f Factory) {
	start := time.Date(2027, 1, 4, 10, 0, 30, 0, time.UTC)
	// The clock moves a minute at a time, as a real one does: a provider may leave an occurrence that is older than its own late window to
	// the missed run pass of the core, so one long jump is not a fair test of delivery.
	setup := func(t *testing.T) (Driver, *Host) {
		d := f(t, start)
		h := &Host{}
		d.Provider.Attach(h)
		t.Cleanup(func() { _ = d.Provider.Close(context.Background()) })
		cur, raw := start, d.Advance
		d.Advance = func(ctx context.Context, to time.Time) {
			for cur.Before(to) {
				cur = cur.Add(time.Minute)
				if cur.After(to) {
					cur = to
				}
				raw(ctx, cur)
			}
		}
		return d, h
	}
	ctx := context.Background()

	t.Run("identity and capabilities", func(t *testing.T) {
		d, _ := setup(t)
		if d.Provider.ID() == "" {
			t.Fatal("empty id")
		}
		c := d.Provider.Capabilities()
		if len(c.Types) == 0 || c.MinIntervalSec < 0 {
			t.Fatalf("capabilities %+v", c)
		}
		if h := d.Provider.Health(ctx, "A"); h.State == "" {
			t.Fatal("health has no state")
		}
	})

	t.Run("sync accepts and each occurrence is delivered once", func(t *testing.T) {
		d, h := setup(t)
		res, err := d.Provider.Sync(ctx, "A", []scheduler.Entry{cron("j1", "*/10 * * * *")})
		if err != nil || len(res) != 1 || !res[0].Accepted || res[0].JobID != "j1" {
			t.Fatalf("%v %+v", err, res)
		}
		d.Advance(ctx, start.Add(35*time.Minute))
		if n := h.count("j1"); n != 3 {
			t.Fatalf("%d deliveries in 35 minutes of a 10 minute job: %+v", n, h.Fired())
		}
		seen := map[time.Time]bool{}
		for _, f := range h.Fired() {
			if seen[f.At] || f.Tenant != "A" || f.At.Second() != 0 {
				t.Fatalf("bad or repeated delivery %+v", f)
			}
			seen[f.At] = true
		}
		d.Advance(ctx, start.Add(35*time.Minute))
		if n := h.count("j1"); n != 3 {
			t.Fatalf("moving nowhere delivered again: %d", n)
		}
	})

	t.Run("sync is idempotent and full state", func(t *testing.T) {
		d, h := setup(t)
		set := []scheduler.Entry{cron("j1", "*/10 * * * *"), cron("j2", "*/10 * * * *")}
		for i := 0; i < 3; i++ {
			if _, err := d.Provider.Sync(ctx, "A", set); err != nil {
				t.Fatal(err)
			}
		}
		d.Advance(ctx, start.Add(15*time.Minute))
		if h.count("j1") != 1 || h.count("j2") != 1 {
			t.Fatalf("repeated Sync changed deliveries: %+v", h.Fired())
		}
		// a job missing from the next Sync is gone
		if _, err := d.Provider.Sync(ctx, "A", set[:1]); err != nil {
			t.Fatal(err)
		}
		d.Advance(ctx, start.Add(45*time.Minute))
		if h.count("j2") != 1 {
			t.Fatalf("a removed job was delivered again: %d", h.count("j2"))
		}
		if h.count("j1") < 3 {
			t.Fatalf("the kept job stopped: %d", h.count("j1"))
		}
		// an empty set clears the tenant
		if _, err := d.Provider.Sync(ctx, "A", nil); err != nil {
			t.Fatal(err)
		}
		n := len(h.Fired())
		d.Advance(ctx, start.Add(3*time.Hour))
		if len(h.Fired()) != n {
			t.Fatal("an empty Sync left a job running")
		}
	})

	t.Run("tenants are separate", func(t *testing.T) {
		d, h := setup(t)
		_, _ = d.Provider.Sync(ctx, "A", []scheduler.Entry{cron("ja", "*/10 * * * *")})
		_, _ = d.Provider.Sync(ctx, "B", []scheduler.Entry{cron("jb", "*/10 * * * *")})
		_, _ = d.Provider.Sync(ctx, "A", nil)
		d.Advance(ctx, start.Add(25*time.Minute))
		if h.count("ja") != 0 || h.count("jb") != 2 {
			t.Fatalf("%+v", h.Fired())
		}
	})

	t.Run("refuses what it cannot do and takes the rest", func(t *testing.T) {
		d, h := setup(t)
		bad := scheduler.Entry{JobID: "bad", Version: 1, Schedules: []scheduler.Schedule{{Type: "lunar", Expr: "full"}}}
		res, err := d.Provider.Sync(ctx, "A", []scheduler.Entry{bad, cron("ok", "*/10 * * * *")})
		if err != nil || len(res) != 2 {
			t.Fatalf("%v %+v", err, res)
		}
		for _, r := range res {
			if r.JobID == "bad" && (r.Accepted || r.Reason == "") {
				t.Fatalf("the unsupported entry: %+v", r)
			}
			if r.JobID == "ok" && !r.Accepted {
				t.Fatalf("a good entry refused: %+v", r)
			}
		}
		d.Advance(ctx, start.Add(15*time.Minute))
		if h.count("bad") != 0 || h.count("ok") != 1 {
			t.Fatalf("%+v", h.Fired())
		}
	})

	t.Run("close is idempotent", func(t *testing.T) {
		d, _ := setup(t)
		if err := d.Provider.Close(ctx); err != nil {
			t.Fatal(err)
		}
		if err := d.Provider.Close(ctx); err != nil {
			t.Fatalf("second close: %v", err)
		}
	})
}
