package redact

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/redact/canary"
)

// R61-01 and R61-04: every optimization (trigger prefilter, byte feature gates, variant gates, scan cap) is a transparent
// shortcut. These tests run the same inputs with the shortcuts on and off and require identical output.

// The named inputs of the reviewer's acceptance bar and of earlier findings.
var namedInputs = []struct{ name, in string }{
	{"long-s password", "pa\u017fsword=hunter2xyz"},
	{"long-s secret", "\u017fecret=hunter2xyz"},
	{"single dash password flag", "run -password hunter2xyz now"},
	{"single dash token flag", "run -token abcdef123456 now"},
	{"double dash flag", "run --password hunter2xyz now"},
	{"ipv6 without decimal digits", "peer dead:beef:cafe::face connected"},
	{"ipv6 loopback kept", "peer ::1 connected"},
	{"ipv4", "peer 203.0.113.9 connected"},
	{"kelvin sign key", "\u212Aey=" + strings.Repeat("A", 24)},
	{"fullwidth password", "\uFF50\uFF41\uFF53\uFF53\uFF57\uFF4F\uFF52\uFF44=hunter2xyz"},
	{"cyrillic lookalike", "p\u0430ssword=hunter2xyz"},
	{"stripe", "sk_" + "live_0123456789abcdefABCD"},
	{"escaped", `password="pa\"ss-word-123"`},
	{"url query", "https://x.example/p?a=1&b=2"},
	{"email", "mail bob@example.invalid"},
	{"hex only ipv6", "a:b:c::d"},
	{"plain", "GET /v1/things 200 in 12ms"},
	{"empty", ""},
}

func corpus(seed int64) []string {
	var in []string
	for _, n := range namedInputs {
		in = append(in, n.in)
	}
	for _, c := range canary.Cases() {
		in = append(in, c.Text, c.Raw)
	}
	r := rand.New(rand.NewSource(seed))
	folds := []string{"s", "\u017f", "k", "\u212a", "\uFF50", "\u0430", "-", "--", "\u200b", ":", "\\", "%41", "+"}
	for i := 0; i < 1200/scale; i++ {
		var b strings.Builder
		for j, n := 0, 1+r.Intn(8); j < n; j++ {
			b.WriteString(fragments[r.Intn(len(fragments))])
			if r.Intn(3) == 0 {
				b.WriteString(folds[r.Intn(len(folds))])
			}
			if r.Intn(2) == 0 {
				b.WriteString(fmt.Sprint(r.Intn(100000)))
			}
		}
		s := b.String()
		switch r.Intn(5) {
		case 0:
			s = strings.ToUpper(s)
		case 1:
			s = strings.NewReplacer("s", "\u017f", "k", "\u212a").Replace(s)
		case 2:
			s = strings.Replace(s, "--", "-", -1)
		}
		in = append(in, s)
	}
	return in
}

var frozen = func() time.Time { return time.Time{} }

func off(f func()) {
	gatesOff.Store(true)
	defer gatesOff.Store(false)
	f()
}

// every floor pattern alone, gated and ungated
func TestDifferentialEveryFloorPatternGatesOnAndOff(t *testing.T) {
	inputs := corpus(21)
	for i, p := range floorPatterns {
		single := []floorPattern{p}
		for _, shapes := range []bool{false, true} {
			for _, s := range inputs {
				a, an := floorWith(single, s, "[x]", shapes)
				var b string
				var bn int
				off(func() { b, bn = floorWith(single, s, "[x]", shapes) })
				if a != b || an != bn {
					t.Fatalf("floor pattern %d (%s) shapes=%v: the prefilter changed the result for %q:\n gated   %q %d\n ungated %q %d", i, p.re.String()[:min(50, len(p.re.String()))], shapes, s, a, an, b, bn)
				}
			}
		}
	}
	// and all together
	for _, s := range inputs {
		a, an := Floor(s, "[x]")
		var b string
		var bn int
		off(func() { b, bn = Floor(s, "[x]") })
		if a != b || an != bn {
			t.Fatalf("Floor: %q: %q %d vs %q %d", s, a, an, b, bn)
		}
	}
}

// every pattern class alone, gated and ungated
func TestDifferentialEveryPatternClassGatesOnAndOff(t *testing.T) {
	inputs := corpus(22)
	mark := func(c string) string { return "[" + c + "]" }
	for i, p := range patternRules {
		single := []patternRule{p}
		for _, s := range inputs {
			ca, cb := map[string]int{}, map[string]int{}
			a := scanPatterns(single, s, mark, ca, true)
			var b string
			off(func() { b = scanPatterns(single, s, mark, cb, true) })
			if a != b || fmt.Sprint(ca) != fmt.Sprint(cb) {
				t.Fatalf("pattern rule %d (%s): the gate changed the result for %q:\n gated   %q %v\n ungated %q %v", i, p.class, s, a, ca, b, cb)
			}
		}
	}
}

// the whole engine: every sink, gates on and off, over the corpus and as structured values
func TestDifferentialEngineGatesOnAndOff(t *testing.T) {
	e := NewEngine(Options{Now: frozen}) // the time budget is wall clock: a loaded host must not decide a differential
	inputs := corpus(23)
	for _, sink := range []Sink{SinkLog, SinkTraceAttr, SinkJourney, SinkAudit, SinkAgentEgress} {
		for _, s := range inputs {
			a, ra := e.Apply(context.Background(), sink, map[string]any{"detail": s, "n": 3})
			var b any
			var rb Report
			off(func() { b, rb = e.Apply(context.Background(), sink, map[string]any{"detail": s, "n": 3}) })
			ja, _ := json.Marshal(a)
			jb, _ := json.Marshal(b)
			if string(ja) != string(jb) || ra.Total() != rb.Total() {
				t.Fatalf("sink %s, input %q:\n gated   %s\n ungated %s", sink, s, ja, jb)
			}
		}
	}
}

// R61-04: the scan cap changes nothing for an input under the cap; over it, nothing the uncapped run masks may be written.
func TestDifferentialCapsOnAndOff(t *testing.T) {
	e := NewEngine(Options{Now: frozen})
	under, over := 0, 0
	for _, sink := range []Sink{SinkLog, SinkTraceAttr, SinkJourney, SinkAudit} {
		sp := e.sinks[sink]
		capN := 2 * sp.MaxString
		if sp.MaxString == 0 {
			capN = 2048
		}
		for k, s := range corpus(24) {
			if k%(5*scale) != 0 {
				continue
			}
			for _, pad := range []int{0, capN * 3} {
				in := s + strings.Repeat(" word", pad/5)
				a, _ := e.Apply(context.Background(), sink, map[string]any{"detail": in})
				var b any
				capsOff.Store(true)
				b, _ = e.Apply(context.Background(), sink, map[string]any{"detail": in})
				capsOff.Store(false)
				ja, _ := json.Marshal(a)
				jb, _ := json.Marshal(b)
				if len(in) <= capN {
					under++
					if string(ja) != string(jb) {
						t.Fatalf("sink %s: under the cap the result differs for %q:\n capped   %s\n uncapped %s", sink, in, ja, jb)
					}
					continue
				}
				over++
				if strings.Contains(string(jb), "[redacted:dropped]") { // the uncapped run hit its time budget and dropped the value: nothing to compare
					continue
				}
				// over the cap: the capped output holds no marker that the corpus knows
				if l := canary.Find(string(ja)); len(l) > 0 && len(canary.Find(string(jb))) == 0 {
					t.Fatalf("sink %s: the cap made a leak: %v for %q", sink, l, in)
				}
			}
		}
	}
	if under < 300/scale || over < 300/scale {
		t.Fatalf("corpus too small: %d under, %d over", under, over)
	}
}

func TestClassCacheEvictsInsteadOfStoppingAndLongNamesAreBounded(t *testing.T) {
	for i := 0; i < 10000; i++ {
		fieldClass(fmt.Sprintf("junk_key_%d", i))
	}
	classCache.mu.RLock()
	n := len(classCache.m)
	classCache.mu.RUnlock()
	if n > 4096 {
		t.Errorf("cache holds %d names", n)
	}
	// a name that is still cached after the flood must be a recent one: the cache keeps working
	fieldClass("signing_key")
	classCache.mu.RLock()
	_, ok := classCache.m["signing_key"]
	classCache.mu.RUnlock()
	if !ok {
		t.Error("cache stopped caching")
	}
	if fieldClass(strings.Repeat("a", 5000)) != ClassSecret {
		t.Error("a name over 1 KiB is not treated as a secret")
	}
}
