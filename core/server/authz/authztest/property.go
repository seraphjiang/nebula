package authztest

import (
	"fmt"
	"math/rand"
	"testing"
)

// Probe is one (principal, action, object) the old and the new decision are asked about. Names are free text for failure messages.
type Probe struct {
	Principal, Action, Object string
}

// Decider answers a probe: allowed or not.
type Decider func(Probe) bool

// NoMorePermissive is the migration oracle helper (S-045): for every probe, if `now` allows it then `before` allowed it too.
// A probe that `before` allowed and `now` denies is fine (the rule can only get stricter); the reverse is a widening and fails the
// test with a list of the first offenders. It also returns how many probes were compared and how many got stricter, so a test can
// assert that its fixture was not trivially empty.
func NoMorePermissive(t *testing.T, before, now Decider, probes []Probe) (compared, stricter int) {
	t.Helper()
	var widened []string
	for _, p := range probes {
		b, n := before(p), now(p)
		compared++
		if n && !b {
			if len(widened) < 10 {
				widened = append(widened, fmt.Sprintf("%s may %s %s now but could not before", p.Principal, p.Action, p.Object))
			}
		}
		if b && !n {
			stricter++
		}
	}
	if len(widened) > 0 {
		t.Fatalf("a decision became more permissive (S-045):\n  %s", joinLines(widened))
	}
	return compared, stricter
}

func joinLines(s []string) string {
	out := ""
	for i, l := range s {
		if i > 0 {
			out += "\n  "
		}
		out += l
	}
	return out
}

// Seeded returns a generator whose seed is printed, and logged again when the test fails, so a failing random run replays.
func Seeded(t *testing.T) *rand.Rand {
	t.Helper()
	seed := int64(0)
	if s := envSeed(); s != 0 {
		seed = s
	} else {
		seed = rand.Int63()
	}
	t.Logf("authztest seed: %d (replay with AUTHZ_SEED=%d)", seed, seed)
	return rand.New(rand.NewSource(seed))
}
