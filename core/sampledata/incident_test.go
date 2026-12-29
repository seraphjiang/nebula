package sampledata

import (
	"strings"
	"testing"
	"time"
)

var incNow = time.Date(2026, 3, 4, 14, 7, 11, 0, time.UTC)

func errRatio(spans []Span, svc string, from, to time.Time) float64 {
	n, bad := 0, 0
	for _, s := range spans {
		if s.Service != svc || s.Kind != "SERVER" || s.Start.Before(from) || !s.Start.Before(to) {
			continue
		}
		n++
		if s.Error {
			bad++
		}
	}
	if n == 0 {
		return 0
	}
	return float64(bad) / float64(n)
}

func TestIncidentIsDeterministic(t *testing.T) {
	a, ka := GenerateIncident(incNow, 5)
	b, kb := GenerateIncident(incNow, 5)
	if len(a.Spans) != len(b.Spans) || len(a.Logs) != len(b.Logs) || ka.FirstBad != kb.FirstBad {
		t.Fatal("same seed must give the same counts")
	}
	if a.Spans[0].SpanID != b.Spans[0].SpanID || a.Spans[len(a.Spans)-1].SpanID != b.Spans[len(b.Spans)-1].SpanID {
		t.Fatal("span ids differ")
	}
	if a.Logs[0].Body != b.Logs[0].Body || a.Logs[len(a.Logs)-1].Body != b.Logs[len(b.Logs)-1].Body {
		t.Fatal("logs differ")
	}
}

func TestPaymentErrorsStartAtFirstBad(t *testing.T) {
	d, k := GenerateIncident(incNow, 5)
	if want := d.To.Add(-25 * time.Minute); !k.FirstBad.Equal(want) {
		t.Fatalf("FirstBad = %v, want %v", k.FirstBad, want)
	}
	if k.Service != "payment" {
		t.Fatalf("service = %q", k.Service)
	}
	if r := errRatio(d.Spans, "payment", d.From, k.FirstBad.Add(-5*time.Minute)); r >= 0.03 {
		t.Fatalf("payment error ratio before = %.3f", r)
	}
	if r := errRatio(d.Spans, "payment", k.FirstBad.Add(2*time.Minute), d.To); r <= 0.4 {
		t.Fatalf("payment error ratio after = %.3f", r)
	}
}

func TestCheckoutTimeoutsFollow(t *testing.T) {
	d, k := GenerateIncident(incNow, 5)
	before := errRatio(d.Spans, "checkout", d.From, k.FirstBad)
	after := errRatio(d.Spans, "checkout", k.FirstBad.Add(2*time.Minute), d.To)
	if after < 3*before || after == 0 {
		t.Fatalf("checkout ratio before %.3f after %.3f", before, after)
	}
	failPay := map[string]bool{}
	for _, s := range d.Spans {
		if s.Service == "payment" && s.Error {
			failPay[s.TraceID] = true
		}
	}
	for _, s := range d.Spans {
		if s.Service == "checkout" && s.Error && !failPay[s.TraceID] {
			t.Fatalf("failing checkout trace %s has no failing payment span", s.TraceID)
		}
	}
}

func TestDeployMarkerLog(t *testing.T) {
	d, k := GenerateIncident(incNow, 5)
	n := 0
	for _, l := range d.Logs {
		if !strings.Contains(l.Body, "deployed") {
			continue
		}
		n++
		if l.Service != "payment" || l.Level != "INFO" || !l.Time.Equal(k.FirstBad) {
			t.Fatalf("bad deploy log: %+v", l)
		}
	}
	if n != 1 {
		t.Fatalf("deploy logs = %d, want 1", n)
	}
}

func TestKeyHasCauseWordsAndAlertTime(t *testing.T) {
	d, k := GenerateIncident(incNow, 5)
	if want := d.To.Add(-10 * time.Minute); !k.AlertFiredAt.Equal(want) {
		t.Fatalf("AlertFiredAt = %v, want %v", k.AlertFiredAt, want)
	}
	found := false
	for _, w := range k.CauseWords {
		found = found || w == "deploy"
	}
	if !found {
		t.Fatalf("CauseWords = %v", k.CauseWords)
	}
	for _, w := range k.CauseWords {
		if strings.Contains(strings.ToLower(w), k.Service) || strings.Contains(k.Service, strings.ToLower(w)) {
			t.Fatalf("cause word %q overlaps the service name %q: an answer naming only the service would pass", w, k.Service)
		}
	}
}

// The second drill: red herrings that must not change the answer key (docs/DRILL.md "Noise").
func TestNoisyIncidentKeepsTheKeyAndTheBaseData(t *testing.T) {
	plain, kp := GenerateIncident(incNow, 5)
	zero, kz := GenerateIncidentOpts(incNow, 5, IncidentOptions{})
	noisy, kn := GenerateIncidentOpts(incNow, 5, IncidentOptions{Noise: true})
	again, ka := GenerateIncidentOpts(incNow, 5, IncidentOptions{Noise: true})
	// off by default: the zero options are exactly the old generator (runs 1 to 3 stay reproducible)
	if len(plain.Logs) != len(zero.Logs) || len(plain.Spans) != len(zero.Spans) || kz.Decoys != nil || kp.Decoys != nil {
		t.Fatal("the zero options changed the plain incident")
	}
	// the key is the same with and without noise, apart from the decoy list
	same := func(a, b IncidentKey) bool {
		return a.Service == b.Service && a.FirstBad.Equal(b.FirstBad) && a.AlertFiredAt.Equal(b.AlertFiredAt) && strings.Join(a.CauseWords, ",") == strings.Join(b.CauseWords, ",")
	}
	if !same(kp, kn) || len(kn.Decoys) != 4 {
		t.Fatalf("key %+v vs %+v", kp, kn)
	}
	// deterministic with noise
	if len(noisy.Logs) != len(again.Logs) || len(ka.Decoys) != 4 {
		t.Fatal("noise is not deterministic")
	}
	for i := range noisy.Logs {
		if noisy.Logs[i] != again.Logs[i] {
			t.Fatalf("log %d differs", i)
		}
	}
	for i, d := range kn.Decoys {
		if e := ka.Decoys[i]; d.Kind != e.Kind || !d.At.Equal(e.At) || !d.Until.Equal(e.Until) || d.Text != e.Text || strings.Join(d.Words, ",") != strings.Join(e.Words, ",") {
			t.Fatalf("decoy %d differs", i)
		}
	}
	// traces and metrics are untouched; every plain log is still there, the noise only adds
	if len(noisy.Spans) != len(plain.Spans) || len(noisy.Metrics) != len(plain.Metrics) {
		t.Fatal("noise touched spans or metrics")
	}
	for i := range plain.Spans {
		if plain.Spans[i].SpanID != noisy.Spans[i].SpanID || plain.Spans[i].Error != noisy.Spans[i].Error {
			t.Fatalf("span %d differs", i)
		}
	}
	have := map[Log]int{}
	for _, l := range noisy.Logs {
		have[l]++
	}
	for _, l := range plain.Logs {
		if have[l] == 0 {
			t.Fatalf("a plain log is missing with noise: %+v", l)
		}
		have[l]--
	}
	extra := 0
	for _, n := range have {
		extra += n
	}
	if len(noisy.Logs)-len(plain.Logs) != extra || extra < 20 {
		t.Fatalf("extra logs %d", extra)
	}
}

func TestDecoysSitAtTheirOffsets(t *testing.T) {
	d, k := GenerateIncidentOpts(incNow, 5, IncidentOptions{Noise: true})
	by := map[string]Decoy{}
	for _, x := range k.Decoys {
		by[x.Kind] = x
		if x.Text == "" || len(x.Words) == 0 || x.At.Before(d.From) || x.Until.After(d.To) {
			t.Fatalf("decoy %+v", x)
		}
	}
	if x := by["unrelated_deploy"]; x.Service != "search" || !x.At.Equal(k.FirstBad.Add(-40*time.Minute)) || !strings.Contains(x.Text, "v3.2.1") {
		t.Fatalf("deploy %+v", x)
	}
	if x := by["harmless_blip"]; x.Service != "inventory" || !x.At.Equal(k.FirstBad.Add(-90*time.Minute)) || x.Until.Sub(x.At) != 3*time.Minute {
		t.Fatalf("blip %+v", x)
	}
	if x := by["late_config_change"]; x.Service != "checkout" || !x.At.Equal(k.FirstBad.Add(5*time.Minute)) {
		t.Fatalf("config %+v", x)
	}
	if x := by["steady_warn"]; x.Service != "auth" {
		t.Fatalf("warn %+v", x)
	}
	// what is in the data matches what the key says
	var blip, warnBefore, warnAfter, cfg, deploy int
	for _, l := range d.Logs {
		switch {
		case l.Service == "inventory" && l.Body == by["harmless_blip"].Text:
			blip++
			if l.Time.Before(by["harmless_blip"].At) || l.Time.After(by["harmless_blip"].Until) {
				t.Fatalf("a blip line outside its window: %v", l.Time)
			}
		case l.Service == "auth" && l.Body == by["steady_warn"].Text:
			if l.Time.Before(k.FirstBad) {
				warnBefore++
			} else {
				warnAfter++
			}
		case l.Service == "checkout" && l.Body == by["late_config_change"].Text:
			cfg++
			if !l.Time.Equal(k.FirstBad.Add(5 * time.Minute)) {
				t.Fatalf("config change at %v", l.Time)
			}
		case l.Service == "search" && strings.HasPrefix(l.Body, "deployed search v3.2.1"):
			deploy++
		}
	}
	if blip < 5 || deploy != 1 || cfg != 1 || warnBefore < 20 || warnAfter < 5 {
		t.Fatalf("blip %d deploy %d config %d warn %d/%d", blip, deploy, cfg, warnBefore, warnAfter)
	}
	// the steady warn never changes: its rate before and after the incident is the same (one line per three minutes)
	perMin := func(n int, span time.Duration) float64 { return float64(n) / span.Minutes() }
	if b, a := perMin(warnBefore, k.FirstBad.Sub(d.From)), perMin(warnAfter, d.To.Sub(k.FirstBad)); b < a*0.7 || b > a*1.3 {
		t.Fatalf("warn rate before %.3f after %.3f", b, a)
	}
	// no decoy fakes an error on search, and the incident still starts at the same minute
	if r := errRatio(d.Spans, "search", k.FirstBad.Add(-40*time.Minute), d.To); r > 0.05 {
		t.Fatalf("search error ratio %.3f", r)
	}
}
