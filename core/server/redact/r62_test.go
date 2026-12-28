package redact

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// R62-01: member and map key names are classified as they read, so an invisible or format character inside the name does
// not split a word and hide the rule.

var invisibles = []string{"\u200b", "\u200c", "\u200d", "\u2060", "\ufeff", "\u00ad", "\u200e", "\u200f", "\u202e", "\u2066"}

func r62Docs() []struct{ doc, secret string } {
	var out []struct{ doc, secret string }
	add := func(doc, secret string) { out = append(out, struct{ doc, secret string }{doc, secret}) }
	add(`{"to\u200bken":"abc123xyz"}`, "abc123xyz")
	add(`{"se\u00adcret":"hunter2xyz"}`, "hunter2xyz")
	add(`{"pass\u200bword":"hunter2xyz"}`, "hunter2xyz")
	add(`{"first\u200bName":"Alice"}`, "Alice")
	for _, z := range invisibles {
		add(`{"to`+z+`ken":"abc123xyz"}`, "abc123xyz")
		add(`{"api`+z+`_key":"abc123xyz"}`, "abc123xyz")
		add(`{"first`+z+`Name":"Alice"}`, "Alice")
	}
	return out
}

var r62Sinks = []Sink{SinkLog, SinkJourney, SinkTraceAttr, SinkAudit}

func TestR62_01_InvisibleCharactersInMemberNames(t *testing.T) {
	e := NewEngine(Options{})
	for _, d := range r62Docs() {
		for _, sink := range r62Sinks {
			out, _ := e.Text(sink, d.doc)
			if strings.Contains(out, d.secret) {
				t.Errorf("%s text %s -> %s", sink, d.doc, out)
			}
			var v any
			if err := json.Unmarshal([]byte(d.doc), &v); err != nil {
				t.Fatal(err)
			}
			res, _ := e.Apply(context.Background(), sink, v)
			if b, _ := json.Marshal(res); strings.Contains(string(b), d.secret) {
				t.Errorf("%s map %s -> %s", sink, d.doc, b)
			}
			// the same document as a long string (over 512 bytes)
			long := strings.Replace(d.doc, "}", `,"pad":"`+strings.Repeat("x", 600)+`"}`, 1)
			if out, _ := e.Text(sink, long); strings.Contains(out, d.secret) {
				t.Errorf("%s long %s -> %s", sink, d.doc, out)
			}
		}
	}
}

func TestR62_01_MapKeyPassedToApply(t *testing.T) {
	e := NewEngine(Options{})
	for _, k := range []string{"to\u200bken", "se\u00adcret", "pass\u200bword", "first\u200bName", "to\u2060ken", "to\ufeffken", "to\u202eken"} {
		for _, sink := range r62Sinks {
			for _, v := range []any{map[string]any{k: "hunter2xyz"}, map[string]string{k: "hunter2xyz"}} {
				res, _ := e.Apply(context.Background(), sink, v)
				if b, _ := json.Marshal(res); strings.Contains(string(b), "hunter2xyz") {
					t.Errorf("%s key %q -> %s", sink, k, b)
				}
			}
		}
	}
	if !SecretFieldName("to\u200bken") {
		t.Error("SecretFieldName misses a name with a zero width character")
	}
}

func TestR62_01_DifferentialGatesOnAndOff(t *testing.T) {
	e := NewEngine(Options{Now: frozen})
	for _, d := range r62Docs() {
		for _, sink := range r62Sinks {
			a, _ := e.Text(sink, d.doc)
			var b string
			off(func() { b, _ = e.Text(sink, d.doc) })
			if a != b {
				t.Fatalf("%s %s:\n gated   %s\n ungated %s", sink, d.doc, a, b)
			}
		}
	}
}
