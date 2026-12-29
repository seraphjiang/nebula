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
