package alerting

import (
	"math/rand"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

func run(r Rule, kinds []ObsKind, step time.Duration) (Instance, []Transition) {
	in := Instance{State: StateNormal, Since: t0}
	var trs []Transition
	for i, k := range kinds {
		var tr *Transition
		in, tr = Step(in, r, k, t0.Add(time.Duration(i)*step), 3)
		if tr != nil {
			trs = append(trs, *tr)
		}
	}
	return in, trs
}

// ALR-U: no transition skips `for`.
func TestForIsNeverSkipped(t *testing.T) {
	r := Rule{For: Duration(2 * time.Minute)}
	in, trs := run(r, []ObsKind{ObsBreach, ObsBreach, ObsBreach}, time.Minute) // t=0 pending, t=1 still pending, t=2 firing
	if in.State != StateFiring || len(trs) != 2 || trs[0].To != StatePending || trs[0].Notify || trs[1].To != StateFiring || !trs[1].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
	// a clean round while pending goes back to normal and the clock restarts
	in, _ = run(r, []ObsKind{ObsBreach, ObsOK, ObsBreach, ObsBreach}, time.Minute)
	if in.State != StatePending {
		t.Fatalf("the pending clock must restart: %v", in.State)
	}
	// without `for` the first true round fires
	if in, _ = run(Rule{}, []ObsKind{ObsBreach}, time.Minute); in.State != StateFiring {
		t.Fatalf("%v", in.State)
	}
}

// ALR-U: keepFiring holds the alert and a flap back is not a new notification; resolved only after a clean round.
func TestKeepFiringAndResolved(t *testing.T) {
	r := Rule{KeepFiring: Duration(2 * time.Minute)}
	in, trs := run(r, []ObsKind{ObsBreach, ObsOK, ObsBreach}, time.Minute)
	if in.State != StateFiring || len(trs) != 3 || trs[1].To != StateResolving || trs[1].Notify || trs[2].From != StateResolving || trs[2].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
	in, trs = run(r, []ObsKind{ObsBreach, ObsOK, ObsOK, ObsOK}, time.Minute) // clean at 1, hold until 3
	if in.State != StateResolved || !trs[len(trs)-1].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
	// a resolved instance goes quietly back to normal on the next clean round
	in, trs = run(Rule{}, []ObsKind{ObsBreach, ObsOK, ObsOK}, time.Minute)
	if in.State != StateNormal || trs[len(trs)-1].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
}

func TestNoDataAndErrorStates(t *testing.T) {
	r := Rule{}
	in, trs := run(r, []ObsKind{ObsNoData, ObsNoData}, time.Minute)
	if in.State != StateNormal || len(trs) != 0 {
		t.Fatalf("nodata needs three rounds: %v", in.State)
	}
	in, trs = run(r, []ObsKind{ObsNoData, ObsNoData, ObsNoData, ObsNoData}, time.Minute)
	if in.State != StateNoData || len(trs) != 1 || !trs[0].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
	// data in between resets the count
	in, _ = run(r, []ObsKind{ObsNoData, ObsNoData, ObsOK, ObsNoData, ObsNoData}, time.Minute)
	if in.State != StateNormal {
		t.Fatalf("%v", in.State)
	}
	// recovery from nodata and error is a resolved notice
	in, trs = run(r, []ObsKind{ObsError, ObsOK}, time.Minute)
	if in.State != StateResolved || !trs[1].Notify {
		t.Fatalf("%v %+v", in.State, trs)
	}
	// noData ok and keep, onError keep
	if in, _ = run(Rule{NoData: "ok"}, []ObsKind{ObsBreach, ObsNoData, ObsNoData, ObsNoData}, time.Minute); in.State != StateResolved {
		t.Fatalf("noData ok: %v", in.State)
	}
	if in, _ = run(Rule{NoData: "keep"}, []ObsKind{ObsBreach, ObsNoData, ObsNoData, ObsNoData}, time.Minute); in.State != StateFiring {
		t.Fatalf("noData keep: %v", in.State)
	}
	if in, _ = run(Rule{OnError: "keep"}, []ObsKind{ObsBreach, ObsError}, time.Minute); in.State != StateFiring {
		t.Fatalf("onError keep: %v", in.State)
	}
}

// ALR-U property: over random observation sequences, firing is only entered after the condition held for `for`, a notification event only
// follows a real change, and resolved never follows anything but firing, resolving, nodata or error.
func TestStateMachineProperties(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	for iter := 0; iter < 300; iter++ {
		r := Rule{For: Duration(time.Duration(rnd.Intn(4)) * time.Minute), KeepFiring: Duration(time.Duration(rnd.Intn(4)) * time.Minute)}
		in := Instance{State: StateNormal, Since: t0}
		var breachSince time.Time
		for i := 0; i < 60; i++ {
			now := t0.Add(time.Duration(i) * time.Minute)
			k := ObsKind(rnd.Intn(4))
			prev := in.State
			var tr *Transition
			in, tr = Step(in, r, k, now, 3)
			if k == ObsBreach && breachSince.IsZero() {
				breachSince = now
			} else if k != ObsBreach {
				breachSince = time.Time{}
			}
			if tr == nil {
				if in.State != prev {
					t.Fatal("state changed without a transition")
				}
				continue
			}
			if tr.From != prev || tr.To != in.State || tr.From == tr.To {
				t.Fatalf("bad transition %+v for %v -> %v", tr, prev, in.State)
			}
			if tr.To == StateFiring && prev == StatePending && now.Sub(in.PendingSince) < time.Duration(r.For) {
				t.Fatalf("fired before for elapsed: %+v", r)
			}
			if tr.To == StateFiring && (prev == StateNormal || prev == StateResolved) && r.For != 0 {
				t.Fatalf("fired without pending although for is set: %+v", r)
			}
			if tr.To == StateResolved && !(prev == StateFiring || prev == StateResolving || prev == StateNoData || prev == StateError) {
				t.Fatalf("resolved after %v", prev)
			}
			if tr.Notify != (Notifies(tr.From, tr.To) && !(tr.From == StateResolving && tr.To == StateFiring)) {
				t.Fatalf("notify flag wrong: %+v", tr)
			}
			if !in.State.Valid() {
				t.Fatalf("invalid state %v", in.State)
			}
		}
	}
}

func TestFingerprintIsStableAndOrderFree(t *testing.T) {
	a := Fingerprint(map[string]string{"env": "prod", "team": "core"})
	b := Fingerprint(map[string]string{"team": "core", "env": "prod"})
	if a != b || a == Fingerprint(map[string]string{"env": "prod", "team": "other"}) || Fingerprint(nil) == "" {
		t.Fatal("fingerprint")
	}
	if Fingerprint(map[string]string{"a": "b,c"}) == Fingerprint(map[string]string{"a": "b", "c": ""}) {
		t.Fatal("ambiguous encoding")
	}
}

// R91-03: a scalar rule that errored and then gets a successful empty round must not stay in error: an empty observation only comes from a
// successful round, so the error is over (it resolves at once, whatever nodata_rounds says).
func TestErrorEndsOnSuccessfulEmptyRound(t *testing.T) {
	for _, nd := range []string{"", "keep", "ok", "nodata"} {
		in, trs := run(Rule{NoData: nd}, []ObsKind{ObsError, ObsNoData}, time.Minute)
		if in.State == StateError || len(trs) != 2 || !trs[1].Notify {
			t.Fatalf("noData=%q: %v %+v", nd, in.State, trs)
		}
	}
	// a nodata round without a prior error still waits for the rounds
	if in, _ := run(Rule{}, []ObsKind{ObsNoData}, time.Minute); in.State != StateNormal {
		t.Fatal(in.State)
	}
}
