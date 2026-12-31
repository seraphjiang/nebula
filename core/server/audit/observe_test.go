package audit

import (
	"context"
	"testing"
)

// p70a: a result kept through Observe reaches the hook, with "became broken" only on the change.
func TestObserveRunsTheHookAndSaysWhenTheChainBecameBroken(t *testing.T) {
	e := newChain(t, 5)
	var got []bool
	var states []string
	e.l.SetCheckHook(func(_ context.Context, r Result, broke bool) {
		got = append(got, broke)
		states = append(states, r.State)
	})
	e.l.Observe(context.Background(), Result{State: StateOK})
	e.l.Observe(context.Background(), Result{State: StateBroken})
	e.l.Observe(context.Background(), Result{State: StateBroken})
	e.l.Observe(context.Background(), Result{State: StateOK})
	want := []bool{false, true, false, false}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("hook calls %v %v", got, states)
		}
	}
	if e.l.State().State != StateOK {
		t.Fatal("the result was not kept")
	}
}
