package mock_test

import (
	"context"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/scheduler"
	"nebula.dev/nebula/core/server/scheduler/mock"
	"nebula.dev/nebula/core/server/scheduler/schedtest"
)

func setup(t *testing.T) (*mock.Provider, *schedtest.Host, time.Time) {
	start := time.Date(2027, 1, 4, 10, 0, 30, 0, time.UTC)
	p := mock.New(start)
	h := &schedtest.Host{}
	p.Attach(h)
	_, err := p.Sync(context.Background(), "A", []scheduler.Entry{{JobID: "j", Version: 1, Schedules: []scheduler.Schedule{{Type: scheduler.TypeCron, Expr: "*/10 * * * *", TZ: "UTC"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return p, h, start
}

func TestDuplicate(t *testing.T) {
	p, h, start := setup(t)
	p.SetScript(mock.Script{Duplicate: true})
	p.Advance(context.Background(), start.Add(25*time.Minute))
	if n := len(h.Fired()); n != 4 {
		t.Fatalf("%d deliveries, want 2 occurrences twice", n)
	}
}

func TestOutOfOrder(t *testing.T) {
	p, h, start := setup(t)
	p.SetScript(mock.Script{Reverse: true})
	p.Advance(context.Background(), start.Add(35*time.Minute))
	f := h.Fired()
	if len(f) != 3 || !f[0].At.After(f[1].At) || !f[1].At.After(f[2].At) {
		t.Fatalf("%+v", f)
	}
}

func TestDropped(t *testing.T) {
	p, h, start := setup(t)
	p.SetScript(mock.Script{DropEvery: 2})
	p.Advance(context.Background(), start.Add(45*time.Minute))
	if n := len(h.Fired()); n != 2 {
		t.Fatalf("%d of 4 occurrences delivered", n)
	}
	// a dropped occurrence is not made up later
	p.SetScript(mock.Script{})
	p.Advance(context.Background(), start.Add(45*time.Minute))
	if n := len(h.Fired()); n != 2 {
		t.Fatalf("%d", n)
	}
}

func TestEarlyAndLate(t *testing.T) {
	p, h, start := setup(t)
	p.SetScript(mock.Script{Early: 5 * time.Minute})
	p.Advance(context.Background(), start.Add(6*time.Minute)) // 10:06:30, the 10:10 occurrence is 3.5 minutes away
	f := h.Fired()
	if len(f) != 1 || !f[0].At.After(p.Now()) {
		t.Fatalf("%+v at %v", f, p.Now())
	}
	// late: one long jump delivers everything that was due, oldest first
	p.SetScript(mock.Script{})
	p.Advance(context.Background(), start.Add(2*time.Hour))
	if n := len(h.Fired()); n != 12 {
		t.Fatalf("%d deliveries after a two hour stall", n)
	}
}

func TestCrashAndResync(t *testing.T) {
	p, h, start := setup(t)
	p.Crash()
	p.Advance(context.Background(), start.Add(time.Hour))
	if len(h.Fired()) != 0 || p.Jobs("A") != 0 {
		t.Fatal("a crashed provider delivered")
	}
}
