package redact

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact/canary"
)

var fragments = []string{"password=", "token: ", "Bearer ", "sk-", "sk_live_", "AKIA", "a@b.io", "4111 1111 1111 1111", "10.0.0.1", "https://x/y?z=1", "--password ", " --token ", "key=", "AccountKey=",
	"session", "cookie: ", "authorization: ", "://u:p@h", "eyJabcdefghij.eyJabcdefghij.sig", "0123456789abcdef0123456789abcdef", "hello ", "world", "/ho" + "me/bob/x", "51.50735, -0.12776", "GB82WEST12345698765432", "\"", "\\\"", " ", "=", ":"}

func randomText(r *rand.Rand) string {
	var b strings.Builder
	for i, n := 0, r.Intn(8); i < n; i++ {
		b.WriteString(fragments[r.Intn(len(fragments))])
		if r.Intn(2) == 0 {
			b.WriteString(fmt.Sprint(r.Intn(100000)))
		}
	}
	return b.String()
}

// The trigger prefilter must never change a result: the same text through every pattern without it.
func TestFloorPrefilterEquivalent(t *testing.T) {
	ref := func(s string) (string, int) {
		all := make([]floorPattern, len(floorPatterns))
		for i, p := range floorPatterns {
			p.trig = []string{""} // matches everything: no prefilter
			all[i] = p
		}
		return floorWith(all, s, "[x]", false)
	}
	r := rand.New(rand.NewSource(7))
	inputs := []string{}
	for _, c := range canary.Cases() {
		inputs = append(inputs, c.Text, c.Raw)
	}
	for i := 0; i < 3000; i++ {
		inputs = append(inputs, randomText(r))
	}
	for _, s := range inputs {
		a, an := Floor(s, "[x]")
		b, bn := ref(s)
		if a != b || an != bn {
			t.Fatalf("prefilter changed the result for %q:\n%q %d\n%q %d", s, a, an, b, bn)
		}
	}
}

// A rule whose feature gate says no must have no match.
func TestFeatureGatesAreSound(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	inputs := []string{}
	for _, c := range canary.Cases() {
		inputs = append(inputs, c.Text, c.Raw)
	}
	for i := 0; i < 5000; i++ {
		inputs = append(inputs, randomText(r))
	}
	for _, s := range inputs {
		f := features(s)
		for _, p := range patternRules {
			if f.gate(p.class) {
				continue
			}
			cnt := map[string]int{}
			scanWithoutGate(p, s, cnt)
			if len(cnt) > 0 {
				t.Fatalf("gate for %s said no but the rule matches %q", p.class, s)
			}
		}
	}
}

func scanWithoutGate(p patternRule, s string, counts map[string]int) {
	for _, m := range p.re.FindAllStringSubmatchIndex(s, -1) {
		if p.validate != nil && !p.validate(s[m[0]:m[1]]) {
			continue
		}
		if p.class == "ip" && !ipBoundary(s, m[0], m[1]) {
			continue
		}
		counts[p.class]++
	}
}

// Mutation for the floor rules added in R60-06: remove each pattern in turn, and the canaries that only that pattern covers must
// leak. A canary no single pattern is responsible for would mean the corpus cannot see the rule.
func TestFloorMutationEachNewRuleIsSeenByTheCorpus(t *testing.T) {
	want := map[string]bool{"key-5": true, "key-6": true, "key-7": true, "key-8": true, "key-9": true, "key-10": true, "flag-1": true, "password-3": true}
	loadBearing := map[string]bool{}
	for i := range floorPatterns {
		less := append(append([]floorPattern{}, floorPatterns[:i]...), floorPatterns[i+1:]...)
		for _, c := range canary.Cases() {
			if !want[c.CanaryID] || c.Variant != "plain" {
				continue
			}
			out, _ := floorWith(less, c.Text, "[x]", false)
			if len(canary.Find(out)) > 0 {
				loadBearing[c.CanaryID] = true
			}
		}
	}
	for id := range want {
		if !loadBearing[id] {
			t.Errorf("no single floor pattern is responsible for canary %s: the corpus cannot see a missing rule", id)
		}
	}
}
