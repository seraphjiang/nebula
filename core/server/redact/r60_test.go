package redact_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/redact"
)

// R60-06: credential shapes the first floor missed.
func TestFloorShapesR60(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	secrets := map[string]string{
		"stripe":     "key sk_" + "live_0123456789abcdefABCD done",
		"stripe rk":  "rk_" + "test_0123456789abcdefABCD",
		"gitlab":     "token glpat" + "-0123456789abcdefghij0123",
		"npm":        "//registry/:_authToken=npm" + "_0123456789abcdefghijABCDEFGHIJ0123456789",
		"google":     "AIza" + "Sy0123456789abcdefghijklmnopqrstuvw",
		"azure":      "DefaultEndpointsProtocol=https;AccountName=x;AccountKey=0123456789abcdef0123456789abcdef==;EndpointSuffix=core",
		"encryption": "encryption_key=0123456789abcdef",
		"signing":    "signing_key: 0123456789abcdef",
		"hmac":       "hmac_key=0123456789abcdef",
		"flag":       "run --password hunter2xyz --verbose",
		"flag2":      "cmd --token=abc --api-key abcdef123456 done",
		"escaped":    `password="pa\"ss-word-123" tail`,
		"jsonesc":    `{"password":"pa\"ss-word-123"}`,
		"urlpw":      "postgres://user:p@ssw0rd!@host/db",
	}
	leak := map[string]string{
		"stripe": "0123456789abcdefABCD", "stripe rk": "0123456789abcdefABCD", "gitlab": "0123456789abcdefghij0123", "npm": "0123456789abcdefghijABCDEFGHIJ0123456789",
		"google": "0123456789abcdefghijklmnopqrstuvw", "azure": "0123456789abcdef0123456789abcdef", "encryption": "0123456789abcdef", "signing": "0123456789abcdef",
		"hmac": "0123456789abcdef", "flag": "hunter2xyz", "flag2": "abcdef123456", "escaped": "ss-word-123", "jsonesc": "ss-word-123", "urlpw": "ssw0rd",
	}
	for name, in := range secrets {
		for _, sink := range []redact.Sink{redact.SinkLog, redact.SinkAudit, redact.SinkAgentEgress} {
			out, rep := e.Text(sink, in)
			if strings.Contains(out, leak[name]) || rep.Total() == 0 {
				t.Errorf("%s through %s: %q -> %q", name, sink, in, out)
			}
		}
		if m := e.Message(redact.SinkLog, in); strings.Contains(m, leak[name]) {
			t.Errorf("%s as a log message: %q", name, m)
		}
	}
	// text that must stay readable
	for _, s := range []string{"run --verbose --retries 3", "set --passthrough on", "skeleton_key is a movie", "the pin was moved"} {
		if out, _ := e.Text(redact.SinkLog, s); out != s {
			t.Errorf("false positive %q -> %q", s, out)
		}
	}
}

// R60-07: field names.
func TestSecretFieldNamesAreMaskedByTheHandler(t *testing.T) {
	var buf bytes.Buffer
	l := slog.New(redact.NewHandler(slog.NewJSONHandler(&buf, nil), redact.NewEngine(redact.Options{}), nil))
	l.Info("x", "signing_key", "AAAA1111", "encryptionKey", "BBBB2222", "pass", "CCCC3333", "db_pass", "DDDD4444", "pin", 4821, "passwordHash", "$2a$10$EEEE5555", "tokenHash", "FFFF6666", "tokenId", "kept1234", "passwordSet", true)
	out := buf.String()
	for _, v := range []string{"AAAA1111", "BBBB2222", "CCCC3333", "DDDD4444", "4821", "EEEE5555", "FFFF6666"} {
		if strings.Contains(out, v) {
			t.Errorf("%s written: %s", v, out)
		}
	}
	if !strings.Contains(out, "kept1234") || !strings.Contains(out, `"passwordSet":true`) {
		t.Errorf("measure and id fields were masked: %s", out)
	}
}

// R60-08: a card number as a JSON number.
func TestCardAsJSONNumber(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	for _, sink := range []redact.Sink{redact.SinkLog, redact.SinkAudit} {
		for _, in := range []string{`{"n":4111111111111111}`, `{"a":{"n":[5555555555554444]}}`, `{"n": 378282246310005}`} {
			out, _ := e.Text(sink, in)
			if strings.Contains(out, "4111111111111111") || strings.Contains(out, "5555555555554444") || strings.Contains(out, "378282246310005") {
				t.Errorf("%s: %q -> %q", sink, in, out)
			}
		}
		// a real Go number and a json.Number too, and an ordinary large number stays
		v, _ := e.Apply(context.Background(), sink, map[string]any{"a": float64(4111111111111111), "b": json.Number("4111111111111111"), "c": int64(4111111111111111), "d": float64(1234567890123), "e": json.Number("1234567890123")})
		m := v.(map[string]any)
		for _, k := range []string{"a", "b", "c"} {
			if s, _ := m[k].(string); !strings.HasPrefix(s, "[redacted:") {
				t.Errorf("%s %s = %v", sink, k, m[k])
			}
		}
		if m["d"] != float64(1234567890123) || m["e"] != json.Number("1234567890123") {
			t.Errorf("%s ordinary numbers changed: %v", sink, m)
		}
	}
}

// R60-09: the allow list is by path, not by bare name at any depth, and not for values that are not digests.
func TestAllowListIsByPathAndDigestSized(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	tok := "Zm9vYmFyQmF6UXV4MTIzNDU2Nzg5MEFCQ0RFRkdISUo" // 43 characters of mixed case, no digest
	if len(tok) != 43 {
		t.Fatal(len(tok))
	}
	v, _ := e.Apply(context.Background(), redact.SinkAudit, map[string]any{"hash": tok, "x": tok, "detail": map[string]any{"hash": tok, "etag": tok}, "digest": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"})
	m := v.(map[string]any)
	if m["digest"] != "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08" {
		t.Errorf("a sha256 under digest was masked: %v", m["digest"])
	}
	if m["hash"] != tok {
		t.Errorf("top level hash of digest size was masked (allowed): %v", m["hash"])
	}
	if m["x"] == tok {
		t.Error("control: the same string under another name must be masked")
	}
	d := m["detail"].(map[string]any)
	if d["hash"] == tok || d["etag"] == tok {
		t.Errorf("a nested member named hash or etag skipped the entropy rule: %v", d)
	}
	// inside JSON text from data
	j, _ := json.Marshal(map[string]any{"hash": tok})
	v, _ = e.Apply(context.Background(), redact.SinkAudit, map[string]any{"note": string(j), "hash": string(j)})
	if out, _ := json.Marshal(v); strings.Contains(string(out), tok) {
		t.Errorf("JSON text with an allow listed member name passed: %s", out)
	}
	// longer than a plausible digest
	long := strings.Repeat(tok, 4)
	v, _ = e.Apply(context.Background(), redact.SinkAudit, map[string]any{"hash": long})
	if v.(map[string]any)["hash"] == long {
		t.Error("a 172 character value under hash passed")
	}
	// an explicit path entry works for that path only
	e2 := redact.NewEngine(redact.Options{Allow: []redact.Allow{{Field: "detail.checksum"}}})
	v, _ = e2.Apply(context.Background(), redact.SinkLog, map[string]any{"detail": map[string]any{"checksum": tok}, "checksum": tok})
	m = v.(map[string]any)
	if m["detail"].(map[string]any)["checksum"] != tok || m["checksum"] == tok {
		t.Errorf("path entry: %v", m)
	}
}

// R60-05: a large hostile value costs a small multiple of its cap, not of its size; the egress sink has its own cap.
func TestHostileInputsAreBounded(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	hostile := strings.Repeat("password=abcdefgh Bearer xxxxxxxxxxxx a@b.io 4111 1111 1111 1111 ", 1100)[:64<<10]
	run := func(v string) time.Duration {
		start := time.Now()
		for i := 0; i < 20; i++ {
			out, rep := e.Apply(context.Background(), redact.SinkLog, map[string]any{"detail": v})
			s := out.(map[string]any)["detail"].(string)
			if len(s) > 1100 || strings.Contains(s, "abcdefgh") || (len(v) > 4096 && rep.Dropped == 0) {
				t.Fatalf("value not bounded or leaking: %d bytes, %+v", len(s), rep)
			}
		}
		return time.Since(start) / 20
	}
	small, big64 := run(hostile[:3000]), run(hostile)
	// the cost follows the scan cap, not the size: 64 KiB costs about what 3 KB costs (it was 20 times more, 150 ms against 7 ms)
	if big64 > 6*small+5*time.Millisecond {
		t.Errorf("a 64 KiB hostile value costs %v, a 3 KB one %v", big64, small)
	}
	// a secret cut in half by the scan cap does not survive as its first half
	cut := strings.Repeat("x ", 1020) + "AKIA" + "IOSFODNN7EXAMPLE tail"
	if s, _ := e.Text(redact.SinkLog, cut); strings.Contains(s, "AKIAIOSF") {
		t.Errorf("half a key survived: %q", s[len(s)-40:])
	}
	// egress: its own per string cap (256 KiB) and a total cap, marked
	big := strings.Repeat("hello world ", 40000) // 480 KB
	out, rep := e.Text(redact.SinkAgentEgress, big)
	if len(out) > 300<<10 || !strings.HasSuffix(out, "[truncated]") || rep.Dropped == 0 {
		t.Errorf("egress string not capped: %d bytes, %+v", len(out), rep)
	}
	parts := make([]any, 12)
	for i := range parts {
		parts[i] = strings.Repeat("a b ", 50000) // 200 KB each, 2.4 MB in total
	}
	v, rep := e.Apply(context.Background(), redact.SinkAgentEgress, parts)
	drops := 0
	for _, p := range v.([]any) {
		if p == "[redacted:dropped]" {
			drops++
		}
	}
	if drops == 0 || rep.Dropped == 0 {
		t.Errorf("egress total cap not applied: %+v", rep)
	}
}

func TestLogLineCostAndAllocations(t *testing.T) {
	l := slog.New(redact.NewHandler(slog.NewJSONHandler(discard{}, nil), redact.NewEngine(redact.Options{}), nil))
	allocs := testing.AllocsPerRun(50, func() {
		l.Info("request", "requestId", "0123456789abcdef", "method", "GET", "path", "/v1/datasources/query", "status", 200, "ms", 12)
	})
	if allocs > 150 { // 875 before the prefilters (R60-05)
		t.Errorf("%v allocations for one request line", allocs)
	}
}
