package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/redact"
)

const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func logTo(e *env) *bytes.Buffer {
	var buf bytes.Buffer
	e.srv.log = slog.New(redact.NewHandler(slog.NewJSONHandler(&buf, nil), redact.Default(), corr.LogAttrs))
	return &buf
}

// X43.2: a valid client correlation id and traceparent continue; the response carries them back, the error body names the
// correlation id, and every log line of the request carries the ids.
func TestCorrelationContinuesAndShowsInErrorsAndLogs(t *testing.T) {
	e := newEnv(t, "")
	buf := logTo(e)
	id := corr.NewCorrelation()
	r := e.do("GET", "/v1/datasources", "", nil, corr.HeaderCorrelation, id, corr.HeaderTraceparent, tp) // 401: no credentials
	if r.Status != 401 {
		t.Fatalf("status %d", r.Status)
	}
	if r.Header.Get(corr.HeaderCorrelation) != id || r.JSON["correlationId"] != id || r.JSON["requestId"] != r.Header.Get("X-Request-Id") {
		t.Errorf("ids: header %q body %v", r.Header.Get(corr.HeaderCorrelation), r.JSON)
	}
	resp := r.Header.Get(corr.HeaderTraceresp)
	tid, _, _, ok := corr.ParseTraceparent(resp)
	if !ok || tid != "4bf92f3577b34da6a3ce929d0e0e4736" || strings.Contains(resp, "00f067aa0ba902b7") {
		t.Errorf("traceresponse %q (trace id continues, the span id is the server's own)", resp)
	}
	var line map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &line); err != nil {
		t.Fatalf("log: %v: %s", err, buf.String())
	}
	if line["correlationId"] != id || line["traceId"] != tid || line["spanId"] == "" || line["requestId"] != r.Header.Get("X-Request-Id") {
		t.Errorf("log line lacks ids: %v", line)
	}
}

func TestHostileCorrelationHeadersAreReplacedNeverReflected(t *testing.T) {
	e := newEnv(t, "")
	buf := logTo(e)
	evil := "c_<script>alert(1)</script>"
	r := e.do("GET", "/v1/datasources", "", nil, corr.HeaderCorrelation, evil, corr.HeaderTraceparent, "00-ZZZZ-evil-01")
	got := r.Header.Get(corr.HeaderCorrelation)
	if _, ok := corr.ParseCorrelation(got); !ok || got == evil {
		t.Errorf("not replaced: %q", got)
	}
	if _, _, _, ok := corr.ParseTraceparent(r.Header.Get(corr.HeaderTraceresp)); !ok {
		t.Errorf("traceresponse %q", r.Header.Get(corr.HeaderTraceresp))
	}
	for _, where := range []string{string(r.Raw), buf.String(), r.Header.Get(corr.HeaderCorrelation)} {
		if strings.Contains(where, "script") || strings.Contains(where, "evil") {
			t.Errorf("client value reflected: %s", where)
		}
	}
}

func TestEveryRequestGetsDistinctSpanAndSameCorrelationPerAction(t *testing.T) {
	e := newEnv(t, "")
	id := corr.NewCorrelation()
	a := e.do("GET", "/healthz", "", nil, corr.HeaderCorrelation, id)
	b := e.do("GET", "/healthz", "", nil, corr.HeaderCorrelation, id)
	if a.Header.Get(corr.HeaderCorrelation) != id || b.Header.Get(corr.HeaderCorrelation) != id {
		t.Error("correlation not kept")
	}
	if a.Header.Get("X-Request-Id") == b.Header.Get("X-Request-Id") || a.Header.Get(corr.HeaderTraceresp) == b.Header.Get(corr.HeaderTraceresp) {
		t.Error("request or span ids repeated")
	}
	// a request without ids gets a fresh valid pair
	c := e.do("GET", "/healthz", "", nil)
	if _, ok := corr.ParseCorrelation(c.Header.Get(corr.HeaderCorrelation)); !ok {
		t.Errorf("minted id %q", c.Header.Get(corr.HeaderCorrelation))
	}
}

// log injection: a path with an encoded newline and an escape sequence is one JSON line, the control characters are escaped
func TestLogInjectionThroughThePath(t *testing.T) {
	e := newEnv(t, "")
	buf := logTo(e)
	e.do("GET", "/healthz%0A%7B%22level%22:%22ERROR%22,%22msg%22:%22forged%22%7D%1B%5B31m", "", nil)
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("one request, %d log lines: %q", len(lines), buf.String())
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil || m["level"] != "INFO" || m["msg"] != "request" || strings.Contains(lines[0], "\x1b") {
		t.Errorf("%v %s", err, lines[0])
	}
}

// the tenant is never taken from a header: the correlation machinery reads no tenant, and a spoofed one changes nothing
func TestTenantIsNotTakenFromAHeader(t *testing.T) {
	e := newEnv(t, "")
	a := e.do("GET", "/v1/boot", "admin-a", nil)
	b := e.do("GET", "/v1/boot", "admin-a", nil, "X-Nebula-Tenant", "B", "X-Tenant-Id", "B", "X-Nebula-Correlation", "B")
	ta, _ := json.Marshal(a.JSON["tenant"])
	tb, _ := json.Marshal(b.JSON["tenant"])
	if a.Status != 200 || string(ta) != string(tb) {
		t.Errorf("tenant changed: %s vs %s (%d)", ta, tb, a.Status)
	}
}

func TestCorrelationOnAuditDetailAndContext(t *testing.T) {
	ctx := corr.Detached(context.Background())
	if corr.CorrelationID(ctx) == "" || RequestID(ctx) != "" {
		t.Error("detached context")
	}
}
