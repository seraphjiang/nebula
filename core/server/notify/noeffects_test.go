package notify

import (
	"context"
	"testing"
)

// R92-06: with NoEffects set (predeploy smoke on a copy of live data) a queued message is neither claimed nor sent.
func TestNoEffectsDeliversNothing(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	e.core("A", c.ID, "k1", nil)
	e.svc.o.NoEffects = true
	if n := e.svc.Tick(context.Background()); n != 0 {
		t.Fatalf("Tick handled %d messages with effects off", n)
	}
	if e.hitCount() != 0 {
		t.Fatalf("a request left with effects off: %d", e.hitCount())
	}
	e.svc.o.NoEffects = false
	e.svc.Tick(context.Background())
	if e.hitCount() != 1 {
		t.Fatalf("the message must still be queued and go once effects are on: %d", e.hitCount())
	}
}
