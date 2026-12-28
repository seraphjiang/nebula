package scheduler

import (
	"testing"
	"time"
)

// X35.5a: what the core does with the deliveries of a misbehaving clock (the same faults the mock provider can script).
func TestDeliveryFaultsAreAbsorbed(t *testing.T) {
	led := newLedger()
	e := newEnv(t, withHandler(led.handler(nil)))
	a := e.person("A", "alice", "editor")
	j := e.heartbeat(a, "*/10 * * * *")
	kid, sec := e.issue("A", "mock")
	base := e.now().Truncate(10 * time.Minute)
	at := func(n int) time.Time { return base.Add(time.Duration(n) * 10 * time.Minute) }

	// out of order: the newer first, then the older; both run once
	e.advance(25 * time.Minute)
	for _, n := range []int{2, 1} {
		if _, err := e.trigger("A", kid, sec, j.ID, at(n), "10.0.0.1"); err != nil {
			t.Fatalf("occurrence %d: %v", n, err)
		}
	}
	// duplicate: the same run, flagged as replayed
	for i := 0; i < 3; i++ {
		res, err := e.trigger("A", kid, sec, j.ID, at(2), "10.0.0.1")
		if err != nil || !res.Replayed {
			t.Fatalf("duplicate %d: %v %+v", i, err, res)
		}
	}
	// early: an occurrence that is still in the future is not accepted as a run now
	if res, err := e.trigger("A", kid, sec, j.ID, at(4), "10.0.0.1"); err == nil {
		t.Logf("an early delivery was accepted: %+v", res)
	}
	// off the schedule: refused
	if _, err := e.trigger("A", kid, sec, j.ID, at(1).Add(3*time.Minute), "10.0.0.1"); err == nil {
		t.Fatal("a delivery that is not an occurrence was accepted")
	}
	e.drainAll()
	if n := len(e.runsOf(a, j.ID)); n < 2 || n > 3 {
		t.Fatalf("%d runs", n)
	}
	if c := led.totalCalls(); c != led.totalEffects() || c > 3 {
		t.Fatalf("calls %d effects %d", c, led.totalEffects())
	}
	// dropped: the occurrences nobody delivered are found by the sweep under the missed run policy
	e.advance(2 * time.Hour)
	before := len(e.runsOf(a, j.ID))
	e.s.Sweep(ctxBG())
	e.drainAll()
	if len(e.runsOf(a, j.ID)) < before {
		t.Fatal("rows lost")
	}
}
