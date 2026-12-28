package svcid

import (
	"sync"
	"testing"
	"time"
)

// X35.7d: whoever depends on an identity (the scheduler, for runs that are executing) is told when its authority ends or changes.
func TestOnAuthorityIsCalledWhenAuthorityEnds(t *testing.T) {
	run := func(name string, f func(e *env, aID string)) {
		t.Run(name, func(t *testing.T) {
			e, a, x := openEnv(t)
			if _, err := e.svc.Bind(as(a), e.bindReq(x.ID, "read", "query")); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var got []string
			e.svc.o.OnAuthority = func(tn string) { mu.Lock(); got = append(got, tn); mu.Unlock() }
			f(e, x.ID)
			mu.Lock()
			defer mu.Unlock()
			if len(got) == 0 || got[0] != "A" {
				t.Fatalf("not told: %v", got)
			}
		})
	}
	run("disable", func(e *env, id string) {
		if _, err := e.svc.SetState(as(admin("A", "alice")), id, ActionDisable, false); err != nil {
			t.Fatal(err)
		}
	})
	run("revoke", func(e *env, id string) {
		if _, err := e.svc.SetState(as(admin("A", "alice")), id, ActionRevoke, false); err != nil {
			t.Fatal(err)
		}
	})
	run("unbind", func(e *env, id string) {
		if err := e.svc.Unbind(as(admin("A", "alice")), SubjectWorkflow, "nightly"); err != nil {
			t.Fatal(err)
		}
	})
	run("expiry", func(e *env, id string) {
		e.advance(400 * 24 * time.Hour)
		if n, err := e.svc.Sweep(t.Context()); err != nil || n == 0 {
			t.Fatalf("%d %v", n, err)
		}
	})
	run("level cap", func(e *env, id string) {
		e.advance(400 * 24 * time.Hour)
		if _, err := e.svc.SweepLevel(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestOnAuthorityIsNotCalledForADryRunOrARefusal(t *testing.T) {
	e, a, x := openEnv(t)
	called := false
	e.svc.o.OnAuthority = func(string) { called = true }
	if _, err := e.svc.SetState(as(a), x.ID, ActionDisable, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetState(as(a), x.ID, "nonsense", false); err == nil {
		t.Fatal("accepted")
	}
	if called {
		t.Fatal("told about a change that did not happen")
	}
}
