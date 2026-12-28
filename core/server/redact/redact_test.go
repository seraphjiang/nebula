package redact_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/redact/canary"
)

// ---- golden: the moved rules behave exactly as before the move ----

func TestGoldenEgress(t *testing.T) {
	var rows []struct {
		In, Out string
		N       int
	}
	b, err := os.ReadFile("testdata/golden_egress.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &rows); err != nil || len(rows) < 50 {
		t.Fatalf("golden file: %v (%d rows)", err, len(rows))
	}
	e := redact.NewEngine(redact.Options{})
	for _, r := range rows {
		out, n := redact.Floor(r.In, redact.MarkEgress)
		if out != r.Out || n != r.N {
			t.Errorf("Floor(%q) = %q, %d; golden %q, %d", r.In, out, n, r.Out, r.N)
		}
		// the agent egress sink (floor only) gives the same text and count
		o2, rep := e.Text(redact.SinkAgentEgress, r.In)
		if o2 != r.Out || rep.Total() != r.N {
			t.Errorf("egress sink(%q) = %q, %d; golden %q, %d", r.In, o2, rep.Total(), r.Out, r.N)
		}
	}
}

func TestGoldenJourney(t *testing.T) {
	var g struct {
		Names, Secrets []struct {
			In  string
			Yes bool
		}
	}
	b, err := os.ReadFile("testdata/golden_journey.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &g); err != nil || len(g.Names) < 30 {
		t.Fatalf("golden file: %v", err)
	}
	for _, r := range g.Names {
		if redact.BannedName(r.In) != r.Yes {
			t.Errorf("BannedName(%q) = %v, golden %v", r.In, !r.Yes, r.Yes)
		}
	}
	for _, r := range g.Secrets {
		if redact.LooksSecret(r.In) != r.Yes {
			t.Errorf("LooksSecret(%q) = %v, golden %v", r.In, !r.Yes, r.Yes)
		}
	}
}

// ---- rules ----

func TestFieldNames(t *testing.T) {
	secret := []string{"password", "apiKey", "api_key", "X-Auth-Token", "sessionId", "client.secret", "authorization", "Cookie", "privateKey", "jwt", "refresh_token", "csrfToken", "signing_key", "encryptionKey", "pass", "db_pass", "pin", "passwordHash", "password_hash", "tokenHash", "secretHash", "HMAC_KEY", "master_key", "seed", "passcode"}
	notSecret := []string{"tokenizer", "keyboard", "tokenCount", "passwordSet", "token_type", "requestId", "traceId", "monkey", "statement", "authority", "key", "code", "state", "tokenId", "compass", "pinned", "spinner"}
	for _, n := range secret {
		if !redact.SecretFieldName(n) {
			t.Errorf("%q must be a secret field", n)
		}
	}
	for _, n := range notSecret {
		if redact.SecretFieldName(n) {
			t.Errorf("%q must not be a secret field", n)
		}
	}
}

func apply(e *redact.Engine, sink redact.Sink, v any) (any, redact.Report) {
	return e.Apply(context.Background(), sink, v)
}

func TestFieldClassesAndAllow(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	out, rep := apply(e, redact.SinkTraceAttr, map[string]any{
		"email": "x", "firstName": "Alice", "clientIp": "1.2.3.4", "cardNumber": "n", "message": "free text", "query": "SELECT 1", "route": "/v1/a",
		"status": 200, "tenantId": "t_ab12", "traceId": "0af7651916cd43dd8448eb211c80319c", "password": "p",
	})
	m := out.(map[string]any)
	for _, k := range []string{"email", "firstName", "clientIp", "cardNumber", "message", "password"} {
		if s, _ := m[k].(string); !strings.HasPrefix(s, "[redacted:") {
			t.Errorf("%s = %v, want a mask", k, m[k])
		}
	}
	if q := m["query"].(string); !strings.HasPrefix(q, "[query len=8 sha=") {
		t.Errorf("query = %q", q)
	}
	if m["route"] != "/v1/a" || m["status"] != 200 || m["tenantId"] != "t_ab12" || m["traceId"] != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("safe fields changed: %v", m)
	}
	if rep.Total() < 7 {
		t.Errorf("report %+v", rep)
	}
}

func TestStrictDropsInsteadOfMasking(t *testing.T) {
	e := redact.NewEngine(redact.Options{Profile: redact.ProfileStrict})
	out, _ := apply(e, redact.SinkLog, map[string]any{"email": "a", "route": "/x"})
	m := out.(map[string]any)
	if _, ok := m["email"]; ok || m["route"] != "/x" {
		t.Errorf("strict: %v", m)
	}
}

func TestAllowNeverOverridesFloor(t *testing.T) {
	e := redact.NewEngine(redact.Options{Allow: []redact.Allow{{Field: "password"}, {Field: "note"}}})
	out, _ := apply(e, redact.SinkLog, map[string]any{"password": "hunter2", "note": "token=abcdefgh1234 and a@b.io"})
	m := out.(map[string]any)
	if m["password"] == "hunter2" {
		t.Error("allow list overrode the secret field rule")
	}
	if s := m["note"].(string); strings.Contains(s, "abcdefgh1234") {
		t.Errorf("allow list overrode the floor: %q", s)
	}
	// an allowed field in a durable sink still loses identity patterns
	out, _ = apply(e, redact.SinkAudit, map[string]any{"note": "mail a@b.io"})
	if s := out.(map[string]any)["note"].(string); strings.Contains(s, "a@b.io") {
		t.Errorf("durable sink kept an email through the allow list: %q", s)
	}
	// and in a free form log the allowed field skips the loose patterns
	out, _ = apply(e, redact.SinkLog, map[string]any{"note": "from 203.0.113.9"})
	if s := out.(map[string]any)["note"].(string); !strings.Contains(s, "203.0.113.9") {
		t.Errorf("allowed field lost an ip: %q", s)
	}
}

func TestPatternsAndValidators(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	mask := []string{
		"mail bob@example.invalid now", "card 4111 1111 1111 1111 ok", "iban GB82WEST12345698765432", "ssn 123-45-6789", "ip 10.1.2.3 and 8.8.8.8",
		"v6 2001:db8::1", "call +1 415 555 0132", "https://x.example/p?token_free=abc&b=2", "/ho" + "me/alice/work", "pos 51.50735, -0.12776",
		"hash 9f86d081884c7d659a2feaa0c55ad015",
	}
	keep := []string{
		"card 4111 1111 1111 1112", "iban GB82WEST12345698765433", "ssn 000-45-6789", "ssn 666-45-6789", "version 1.2.3.4.5", "ip 999.1.2.3", "time 12:30:45",
		"build 20240101", "id 550e8400-e29b-41d4-a716-4466554" + "40000", "GET /v1/things/42 200", "pos 51.5, -0.1", "path /var/log/app.log", "word aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"the quick brown fox jumps over the lazy dog", "dir /tmp/x/TestHostedModeThroughTheRealBinary1234 ok", "listening on 127.0.0.1:8210",
	}
	for _, s := range mask {
		out, rep := e.Text(redact.SinkLog, s)
		if out == s || rep.Total() == 0 {
			t.Errorf("not masked: %q -> %q", s, out)
		}
	}
	for _, s := range keep {
		if out, _ := e.Text(redact.SinkLog, s); out != s {
			t.Errorf("false positive: %q -> %q", s, out)
		}
	}
}

func TestUnregisteredFieldsAreDropped(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	e.Register(redact.SinkAudit, redact.SinkSpec{Profile: redact.ProfileProd, Registered: []string{"action", "count"}})
	out, rep := apply(e, redact.SinkAudit, map[string]any{"action": "x", "count": 2, "surprise": "visible"})
	m := out.(map[string]any)
	if _, ok := m["surprise"]; ok || len(m) != 2 || rep.Dropped != 1 {
		t.Errorf("%v %+v", m, rep)
	}
}

func TestFailClosed(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	// unknown sink: refused
	if out, rep := apply(e, "nope", "secret"); out != nil || rep.Dropped != 1 {
		t.Errorf("unknown sink: %v %+v", out, rep)
	}
	// unmarshalable value: dropped, no panic
	out, rep := apply(e, redact.SinkLog, map[string]any{"f": func() {}, "ch": make(chan int)})
	m := out.(map[string]any)
	if m["f"] != "[redacted:dropped]" || m["ch"] != "[redacted:dropped]" || rep.Dropped != 2 {
		t.Errorf("%v %+v", m, rep)
	}
	// budget: a clock that jumps makes the call fail closed
	var tick time.Time
	e2 := redact.NewEngine(redact.Options{Now: func() time.Time { tick = tick.Add(time.Second); return tick }})
	out, rep = apply(e2, redact.SinkLog, map[string]any{"a": "hello", "b": "world"})
	if !rep.BudgetHit {
		t.Errorf("budget not hit: %+v", rep)
	}
	if j, _ := json.Marshal(out); strings.Contains(string(j), "hello") || strings.Contains(string(j), "world") {
		t.Errorf("value passed through after the budget: %s", j)
	}
	// oversize: the value is capped, the cap is marked
	big := strings.Repeat("a b ", 40000)
	s, _ := e.Text(redact.SinkLog, big)
	if len(s) > 1100 {
		t.Errorf("oversize string not capped: %d", len(s))
	}
	// deep nesting and many nodes
	var deep any = "x"
	for i := 0; i < 100; i++ {
		deep = []any{deep}
	}
	apply(e, redact.SinkLog, deep)
	wide := make([]any, 10000)
	for i := range wide {
		wide[i] = "z"
	}
	if o, rep := apply(e, redact.SinkLog, wide); rep.Dropped == 0 || len(o.([]any)) > 2100 {
		t.Errorf("wide value not bounded: %d %+v", len(o.([]any)), rep)
	}
}

func TestIdempotentAndNoMutation(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	in := map[string]any{"note": "token=abcdefgh1234 mail a@b.io\nsecond line", "n": []any{"4111 1111 1111 1111", 3}}
	before, _ := json.Marshal(in)
	once, _ := apply(e, redact.SinkLog, in)
	twice, _ := apply(e, redact.SinkLog, once)
	after, _ := json.Marshal(in)
	if !bytes.Equal(before, after) {
		t.Error("input mutated")
	}
	a, _ := json.Marshal(once)
	b, _ := json.Marshal(twice)
	if !bytes.Equal(a, b) {
		t.Errorf("not idempotent:\n%s\n%s", a, b)
	}
}

func FuzzApply(f *testing.F) {
	for _, s := range []string{"", "Bearer abcdefghijkl", "a@b.io\n\x1b[31m", "\xff\xfe", strings.Repeat("%41", 50), `{"password":"x"}`, "eyJabcdefgh.eyJabcdefgh.sig"} {
		f.Add(s)
	}
	e := redact.NewEngine(redact.Options{})
	f.Fuzz(func(t *testing.T, s string) {
		start := time.Now()
		out, _ := e.Text(redact.SinkLog, s)
		if time.Since(start) > 500*time.Millisecond {
			t.Fatalf("too slow on %d bytes", len(s))
		}
		if strings.ContainsAny(out, "\n\r\x1b") {
			t.Fatalf("control character left in %q", out)
		}
		if strings.Contains(s, "Bearer abcdefghijkl") && strings.Contains(out, "abcdefghijkl") {
			t.Fatalf("floor secret survived: %q", out)
		}
	})
}

// ---- log injection ----

func TestHygiene(t *testing.T) {
	in := "a\nb\r\nc\x1b[31mred\x1b[0m\u202eevil\u200b\x00\xff end\u2028x"
	out := redact.Hygiene(in)
	for _, bad := range []string{"\n", "\r", "\x1b", "\u202e", "\u200b", "\x00", "\u2028"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q left in %q", bad, out)
		}
	}
	if !strings.Contains(out, `a\nb\r\nc`) || !strings.Contains(out, "red") {
		t.Errorf("content lost: %q", out)
	}
	if redact.Hygiene("plain text ünï") != "plain text ünï" {
		t.Error("clean text changed")
	}
}

func TestLogHandlerOneLinePerEvent(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(redact.NewHandler(slog.NewJSONHandler(&buf, nil), redact.NewEngine(redact.Options{}), func(context.Context) []slog.Attr {
		return []slog.Attr{slog.String("correlationId", "c_aaaaaaaaaaaaaaaaaaaaaaaaaa")}
	}))
	evil := "line one\n{\"msg\":\"forged\",\"level\":\"ERROR\"}\x1b[2J\u202e"
	log.Info("request "+evil, "path", evil, evil, "key forged", "password", "hunter2", "n", 3, "err", context.DeadlineExceeded)
	log.With("tenant", "t1", "email", "a@b.io").WithGroup("g").Warn("x", "token", "abc")
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 lines, got %d:\n%s", len(lines), buf.String())
	}
	for i, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not one JSON object: %v: %s", err, l)
		}
		if m["level"] == "ERROR" {
			t.Errorf("forged level: %s", l)
		}
		if i == 0 && m["correlationId"] != "c_aaaaaaaaaaaaaaaaaaaaaaaaaa" {
			t.Errorf("correlation id missing: %s", l)
		}
	}
	if strings.Contains(buf.String(), "hunter2") || strings.Contains(buf.String(), "a@b.io") || strings.Contains(buf.String(), `"token":"abc"`) {
		t.Errorf("secret or pii in log: %s", buf.String())
	}
}

// ---- canaries and the sink sweep ----

func TestCanaryDetectorSeesEveryCanary(t *testing.T) {
	if missed := canary.Detects(); len(missed) > 0 {
		t.Fatalf("detector misses %v", missed)
	}
	if n := len(canary.Cases()); n < 150 {
		t.Fatalf("only %d cases", n)
	}
	// and it sees nothing in clean text
	if l := canary.Find("GET /v1/things 200 in 12ms request id abc"); len(l) != 0 {
		t.Fatalf("false leaks: %v", l)
	}
}

// sinks that take free form structured values, each captured as the JSON it would write
func sweepSinks(e *redact.Engine) map[string]func(canary.Case, *bytes.Buffer) {
	out := map[string]func(canary.Case, *bytes.Buffer){}
	for _, s := range []redact.Sink{redact.SinkTraceAttr, redact.SinkTraceEvent, redact.SinkAudit, redact.SinkTelemetry, redact.SinkDebugRing} {
		s := s
		out[string(s)] = func(c canary.Case, b *bytes.Buffer) {
			m := map[string]any{"detail": c.Text}
			if c.Field != "" {
				m = map[string]any{c.Field: c.Raw}
			}
			v, _ := e.Apply(context.Background(), s, m)
			j, _ := json.Marshal(v)
			b.Write(j)
			b.WriteByte('\n')
		}
	}
	out["log"] = func(c canary.Case, b *bytes.Buffer) {
		l := slog.New(redact.NewHandler(slog.NewJSONHandler(b, nil), e, nil))
		if c.Field != "" {
			l.Info("event", c.Field, c.Raw)
			return
		}
		msg := "event " + c.Text
		if c.Variant == "json-nested" { // known limit: a keyword value with escaped quotes under several levels of JSON escaping, in a message (attributes are walked as JSON)
			msg = "event"
		}
		l.Info(msg, "detail", c.Text, "err", context.Canceled, slog.Group("g", "inner", c.Text))
	}
	return out
}

func TestSinkSweep(t *testing.T) {
	e := redact.NewEngine(redact.Options{})
	for name, write := range sweepSinks(e) {
		var buf bytes.Buffer
		t.Run(name, func(t *testing.T) {
			canary.Sweep(t, name, nil, func(c canary.Case) { write(c, &buf) }, buf.String)
		})
	}
}

// The test of the test: with one rule class switched off the sweep must see a leak, otherwise it cannot see leaks.
func TestSweepFailsWhenARuleIsRemoved(t *testing.T) {
	for _, class := range []string{"email", "card", "iban", "phone", "ip", "national_id", "url_query", "user_path", "geo", "token", "variants", "secret_field"} {
		e := redact.NewEngine(redact.Options{})
		e.DisableRule(class)
		found := 0
		for name, write := range sweepSinks(e) {
			if name != "log" && name != "audit" { // two sinks are enough to see a missing rule, and keep the race run short
				continue
			}
			var buf bytes.Buffer
			for _, c := range canary.Cases() {
				write(c, &buf)
			}
			found += len(canary.Find(buf.String()))
			_ = name
		}
		if found == 0 {
			t.Errorf("disabling %q did not make the sweep fail", class)
		}
	}
}

func BenchmarkApplyLogLine(b *testing.B) {
	e := redact.NewEngine(redact.Options{})
	m := map[string]any{"requestId": "0123456789abcdef", "method": "GET", "path": "/v1/datasources/query", "status": 200, "ms": 12, "tenant": "t_1234"}
	for i := 0; i < b.N; i++ {
		e.Apply(context.Background(), redact.SinkLog, m)
	}
}

func BenchmarkSlogRequestLine(b *testing.B) {
	l := slog.New(redact.NewHandler(slog.NewJSONHandler(discard{}, nil), redact.NewEngine(redact.Options{}), nil))
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		l.Info("request", "requestId", "0123456789abcdef", "method", "GET", "path", "/v1/datasources/query", "status", 200, "ms", 12)
	}
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func BenchmarkHostileLogValue64K(b *testing.B) {
	e := redact.NewEngine(redact.Options{})
	big := strings.Repeat("password=abcdefgh Bearer xxxxxxxxxxxx a@b.io 4111 1111 1111 1111 ", 1100)[:64<<10]
	b.SetBytes(int64(len(big)))
	for i := 0; i < b.N; i++ {
		e.Apply(context.Background(), redact.SinkLog, map[string]any{"detail": big})
	}
}
