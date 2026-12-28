package redact_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/redact"
)

// Named cases of the pass 61 acceptance bar. Each one failed on a969d42.

func TestR61_01_LongSSpellingIsStillMasked(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	for _, in := range []string{"pa\u017fsword=hunter2xyz", "\u017fecret=hunter2xyz", "to\u212Aen=hunter2xyz"} {
		for _, sink := range []redact.Sink{redact.SinkLog, redact.SinkAudit, redact.SinkJourney, redact.SinkAgentEgress} {
			if out, _ := e.Text(sink, in); strings.Contains(out, "hunter2xyz") {
				t.Errorf("%s: %q -> %q", sink, in, out)
			}
		}
		if out := e.Message(redact.SinkLog, in); strings.Contains(out, "hunter2xyz") {
			t.Errorf("message: %q -> %q", in, out)
		}
	}
	if out, _ := redact.Floor("pa\u017fsword=hunter2xyz", "[x]"); strings.Contains(out, "hunter2xyz") {
		t.Errorf("Floor: %q", out)
	}
}

func TestR61_01_SingleDashFlagsAreMasked(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	for _, in := range []string{"run -password hunter2xyz now", "run -token hunter2xyz now", "run --password hunter2xyz now", "x -pass hunter2xyz"} {
		for _, sink := range []redact.Sink{redact.SinkLog, redact.SinkAgentEgress} {
			if out, _ := e.Text(sink, in); strings.Contains(out, "hunter2xyz") {
				t.Errorf("%s: %q -> %q", sink, in, out)
			}
		}
	}
	if out, _ := e.Text(redact.SinkLog, "run -v -retries 3 -passthrough on"); out != "run -v -retries 3 -passthrough on" {
		t.Errorf("false positive: %q", out)
	}
}

func TestR61_01_IPv6WithoutDecimalDigitsIsMasked(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	for _, in := range []string{"peer dead:beef:cafe::face connected", "a:b:c::d x", "fe80::dead:beef"} {
		out, _ := e.Text(redact.SinkLog, in)
		if out == in || strings.Contains(out, "dead") || strings.Contains(out, "a:b:c") {
			t.Errorf("%q -> %q", in, out)
		}
	}
	if out, _ := e.Text(redact.SinkLog, "peer ::1 connected, time 12:30:45"); out != "peer ::1 connected, time 12:30:45" {
		t.Errorf("loopback or a clock was masked: %q", out)
	}
}

func TestR61_02_FieldNameLongerThan64BytesIsClassified(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	name := strings.Repeat("a", 40) + "_password_" + strings.Repeat("b", 30) // 80 bytes
	for _, sink := range []redact.Sink{redact.SinkLog, redact.SinkAudit, redact.SinkTraceAttr, redact.SinkJourney} {
		v, _ := e.Apply(context.Background(), sink, map[string]any{name: "hunter2xyz", "other": "fine"})
		j, _ := json.Marshal(v)
		if strings.Contains(string(j), "hunter2xyz") || !strings.Contains(string(j), `"fine"`) {
			t.Errorf("%s: %s", sink, j)
		}
		if !strings.Contains(string(j), "[redacted:secret]") {
			t.Errorf("%s: the value is not masked as a secret: %s", sink, j)
		}
	}
	// names over 1 KiB: fail closed
	huge := strings.Repeat("x", 3000)
	v, _ := e.Apply(context.Background(), redact.SinkLog, map[string]any{huge: "hunter2xyz"})
	if j, _ := json.Marshal(v); strings.Contains(string(j), "hunter2xyz") {
		t.Errorf("value under a 3000 byte name: %s", j)
	}
}

func TestR61_03_JSONOver512BytesStillGetsMemberRules(t *testing.T) {
	doc := `{"firstName":"Alice","lastName":"Smithers","email":"alice@example.invalid","note":"` + strings.Repeat("x", 700) + `"}`
	if len(doc) < 700 {
		t.Fatal(len(doc))
	}
	e := redact.NewEngine(redact.Options{})
	for _, sink := range []redact.Sink{redact.SinkTraceAttr, redact.SinkTraceEvent, redact.SinkTelemetry, redact.SinkJourney, redact.SinkAudit, redact.SinkLog} {
		v, _ := e.Apply(context.Background(), sink, map[string]any{"detail": doc})
		s := v.(map[string]any)["detail"].(string)
		for _, leak := range []string{"Alice", "Smithers", "alice@example"} {
			if strings.Contains(s, leak) {
				t.Errorf("%s kept %q: %.120s", sink, leak, s)
			}
		}
		if !strings.Contains(s, "[redacted:pii.identity]") {
			t.Errorf("%s: no identity mask: %.120s", sink, s)
		}
	}
	// a secret member after a large value, also for the sinks with the smallest cap
	big := `{"blob":"` + strings.Repeat("y", 3000) + `","password":"hunter2xyz","token":"abc123def456"}`
	for _, sink := range []redact.Sink{redact.SinkTraceAttr, redact.SinkJourney, redact.SinkLog, redact.SinkAudit} {
		v, _ := e.Apply(context.Background(), sink, map[string]any{"detail": big})
		if s := v.(map[string]any)["detail"].(string); strings.Contains(s, "hunter2xyz") || strings.Contains(s, "abc123def456") {
			t.Errorf("%s: %.100s", sink, s)
		}
	}
	// the same document as a top level value and as a nested one
	v, _ := e.Apply(context.Background(), redact.SinkJourney, doc)
	if s, _ := v.(string); strings.Contains(s, "Alice") {
		t.Errorf("top level string: %.100s", s)
	}
}
