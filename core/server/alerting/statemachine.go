package alerting

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"
)

// The state machine of one alert instance (ALERTING 4, X34.2d). It is a pure function: the evaluator (X34.2e) observes a series, Step says what
// the instance becomes. Nothing else changes a state, so silences, pauses and routing (which only decide who is told) cannot change what
// evaluation concludes.

// ObsKind is what one evaluation round saw of one instance.
type ObsKind int

const (
	ObsOK     ObsKind = iota // the condition is false
	ObsBreach                // the condition is true
	ObsNoData                // the instance (or the whole rule) had no series
	ObsError                 // the query failed, was denied or went over a limit
)

// Instance is the stored state of one alert instance: a rule and the label set of one series.
type Instance struct {
	Rule         string            `json:"rule"`
	Fingerprint  string            `json:"fingerprint"`
	Labels       map[string]string `json:"labels"`
	State        State             `json:"state"`
	Since        time.Time         `json:"since"`
	PendingSince time.Time         `json:"-"` // when the condition became true (for `for`)
	ClearSince   time.Time         `json:"-"` // when the condition became false while firing (for `keepFiring`)
	NoDataRounds int               `json:"-"`
	Ack          *Ack              `json:"ack,omitempty"`
}

// Ack is an acknowledgement: a flag on a firing instance, not a state and not a mute (ALERTING 4).
type Ack struct {
	By   string    `json:"by"`
	At   time.Time `json:"at"`
	Note string    `json:"note,omitempty"`
}

// Transition is a change of state. Notify is true when it is a notification event (to firing, resolved, nodata or error); a flap back from
// resolving to firing is not (it was never resolved as far as anybody was told).
type Transition struct {
	From, To State
	Notify   bool
}

// Fingerprint is the identity of a series within its rule: a hash of the sorted label set.
func Fingerprint(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		b, _ := json.Marshal([2]string{k, labels[k]})
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Step applies one observation at time now. nodataRounds is the number of rounds without data before the nodata state (config
// `alerting.nodata_rounds`). The returned transition is nil when the state did not change.
func Step(in Instance, r Rule, kind ObsKind, now time.Time, nodataRounds int) (Instance, *Transition) {
	if nodataRounds < 1 {
		nodataRounds = 1
	}
	out := in
	move := func(to State) (Instance, *Transition) {
		from := out.State
		if from == to {
			return out, nil
		}
		out.State, out.Since = to, now
		return out, &Transition{From: from, To: to, Notify: Notifies(from, to) && !(from == StateResolving && to == StateFiring)}
	}
	if kind != ObsNoData {
		out.NoDataRounds = 0
	}
	switch kind {
	case ObsBreach:
		switch in.State {
		case StateFiring:
			out.ClearSince = time.Time{}
			return out, nil
		case StateResolving: // true again within keepFiring: it never stopped
			out.ClearSince = time.Time{}
			return move(StateFiring)
		case StatePending:
			if now.Sub(in.PendingSince) >= time.Duration(r.For) {
				return move(StateFiring)
			}
			return out, nil
		default: // normal, resolved, nodata, error: the condition starts to be true
			out.PendingSince, out.ClearSince = now, time.Time{}
			if r.For == 0 {
				return move(StateFiring)
			}
			return move(StatePending)
		}
	case ObsOK:
		out.PendingSince = time.Time{}
		switch in.State {
		case StateFiring:
			if r.KeepFiring == 0 {
				out.ClearSince = time.Time{}
				return move(StateResolved)
			}
			out.ClearSince = now
			return move(StateResolving)
		case StateResolving:
			if now.Sub(in.ClearSince) >= time.Duration(r.KeepFiring) {
				out.ClearSince = time.Time{}
				return move(StateResolved)
			}
			return out, nil
		case StateNoData, StateError: // data is back and clean: resolved is the notice that it recovered
			return move(StateResolved)
		case StateResolved, StatePending:
			return move(StateNormal)
		}
		return out, nil
	case ObsNoData:
		if in.State == StateError { // R91-03: no data only comes from a successful round, so the error is over
			out.NoDataRounds = 0
			return move(StateResolved)
		}
		out.NoDataRounds++
		if out.NoDataRounds < nodataRounds {
			return out, nil
		}
		switch r.NoData {
		case "keep":
			return out, nil
		case "ok":
			return Step(out, r, ObsOK, now, nodataRounds)
		}
		out.PendingSince = time.Time{}
		return move(StateNoData)
	case ObsError:
		if r.OnError == "keep" {
			return out, nil
		}
		out.PendingSince = time.Time{}
		return move(StateError)
	}
	return out, nil
}
