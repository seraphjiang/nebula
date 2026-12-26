package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

type fakeAuth struct{}

func (fakeAuth) Authenticate(r *http.Request) (tenant.Principal, bool) {
	if r.Header.Get("Authorization") == "Bearer good" {
		return tenant.Principal{TenantID: "acme", UserID: "alice@example.com", Name: "Alice Secret"}, true
	}
	return tenant.Principal{}, false
}

type collector struct {
	mu   sync.Mutex
	raw  []string
	path []string
	ct   []string
	srv  *httptest.Server
}

func newCollector(status int) *collector {
	c := &collector{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.raw, c.path, c.ct = append(c.raw, string(b)), append(c.path, r.URL.Path), append(c.ct, r.Header.Get("Content-Type"))
		c.mu.Unlock()
		w.WriteHeader(status)
	}))
	return c
}

type otlp struct {
	ResourceSpans []struct {
		Resource struct {
			Attributes []map[string]any `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []struct {
			Spans []struct {
				TraceID, SpanID, ParentSpanID, Name string
				Kind                                int
				StartTimeUnixNano, EndTimeUnixNano  string
				Attributes                          []struct {
					Key   string
					Value map[string]string
				}
				Status struct{ Code int }
			}
		}
	}
}

func setup(t *testing.T, cfg Config) (*Exporter, *collector, http.Handler) {
	t.Helper()
	c := newCollector(200)
	t.Cleanup(c.srv.Close)
	cfg.Endpoint, cfg.FlushInterval = c.srv.URL, time.Hour
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok := false
		for _, a := range WrapAuth([]httpapi.Authenticator{fakeAuth{}}) {
			_, ok = a.Authenticate(r)
		}
		if !ok {
			w.WriteHeader(401)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/boom") {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	return e, c, e.Middleware(inner)
}

func do(h http.Handler, method, target, auth, tp string) int {
	r := httptest.NewRequest(method, target, nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	if tp != "" {
		r.Header.Set("Traceparent", tp)
	}
	r.RemoteAddr = "203.0.113.9:4444"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestSpansExportedToFakeCollector(t *testing.T) {
	e, c, h := setup(t, Config{ServiceName: "nebula", Version: "9.9"})
	do(h, "GET", "/api/v1/dashboards/0b9c1d2e-aaaa-bbbb-cccc-1234567890ab?token=SECRET&q=alice", "Bearer good", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	do(h, "GET", "/api/v1/boom", "Bearer good", "")
	do(h, "GET", "/api/v1/x", "", "")
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	if len(c.raw) != 1 || c.path[0] != "/v1/traces" || c.ct[0] != "application/json" {
		t.Fatalf("collector got %d posts path=%v ct=%v", len(c.raw), c.path, c.ct)
	}
	for _, leak := range []string{"SECRET", "alice", "Alice", "203.0.113", "0b9c1d2e", "Bearer", "good"} {
		if strings.Contains(c.raw[0], leak) {
			t.Fatalf("payload leaks %q: %s", leak, c.raw[0])
		}
	}
	var p otlp
	if err := json.Unmarshal([]byte(c.raw[0]), &p); err != nil {
		t.Fatal(err)
	}
	if got := p.ResourceSpans[0].Resource.Attributes[0]["key"]; got != "service.name" {
		t.Fatalf("resource attrs %v", p.ResourceSpans[0].Resource.Attributes)
	}
	spans := p.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 3 {
		t.Fatalf("want 3 spans, got %d", len(spans))
	}
	attr := func(i int, k string) string {
		for _, a := range spans[i].Attributes {
			if a.Key == k {
				for _, v := range a.Value {
					return v
				}
			}
		}
		return ""
	}
	s := spans[0]
	if s.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" || s.ParentSpanID != "00f067aa0ba902b7" || len(s.SpanID) != 16 || s.Kind != 2 {
		t.Fatalf("trace context not propagated: %+v", s)
	}
	if s.Name != "GET /api/v1/dashboards/:id" || attr(0, "nebula.op") != s.Name || attr(0, "nebula.tenant") != "acme" || attr(0, "http.response.status_code") != "200" {
		t.Fatalf("bad span: %+v", s)
	}
	if spans[1].Status.Code != 2 || attr(1, "http.response.status_code") != "500" {
		t.Fatalf("5xx should be error status: %+v", spans[1])
	}
	if attr(2, "nebula.tenant") != "" || attr(2, "http.response.status_code") != "401" || len(spans[2].TraceID) != 32 || spans[2].ParentSpanID != "" {
		t.Fatalf("unauthenticated span wrong: %+v", spans[2])
	}
	if s.StartTimeUnixNano == "" || s.EndTimeUnixNano < s.StartTimeUnixNano && len(s.EndTimeUnixNano) == len(s.StartTimeUnixNano) {
		t.Fatalf("bad timestamps")
	}
}

func TestOmitTenant(t *testing.T) {
	e, c, h := setup(t, Config{OmitTenant: true})
	do(h, "GET", "/api/v1/x", "Bearer good", "")
	_ = e.Close()
	if strings.Contains(c.raw[0], "acme") || strings.Contains(c.raw[0], "nebula.tenant") {
		t.Fatalf("tenant leaked: %s", c.raw[0])
	}
}

func TestCollectorDownDoesNotAffectRequests(t *testing.T) {
	c := newCollector(503)
	c.srv.Close() // connection refused
	e, err := New(Config{Endpoint: c.srv.URL, FlushInterval: time.Hour, MaxQueue: 2})
	if err != nil {
		t.Fatal(err)
	}
	h := e.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for i := 0; i < 5; i++ {
		if code := do(h, "GET", "/healthz", "", ""); code != 204 {
			t.Fatalf("request affected: %d", code)
		}
	}
	if e.Dropped() != 3 {
		t.Fatalf("dropped=%d want 3", e.Dropped())
	}
	if err := e.Flush(context.Background()); err == nil {
		t.Fatal("flush to a dead collector should report an error")
	}
	_ = e.Close()
}

func TestCollectorErrorStatusReported(t *testing.T) {
	c := newCollector(500)
	defer c.srv.Close()
	e, _ := New(Config{Endpoint: c.srv.URL, FlushInterval: time.Hour})
	do(e.Middleware(http.NotFoundHandler()), "GET", "/x", "", "")
	if err := e.Flush(context.Background()); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err=%v", err)
	}
	_ = e.Close()
}

func TestEndpointValidation(t *testing.T) {
	for _, bad := range []string{"", "collector:4318", "ftp://x", "http://user:pw@host:4318", "http://"} {
		if _, err := New(Config{Endpoint: bad}); err == nil {
			t.Errorf("endpoint %q should be rejected", bad)
		}
	}
}

func TestNormalizeRoute(t *testing.T) {
	cases := map[string]string{
		"/api/v1/dashboards":                           "/api/v1/dashboards",
		"/api/v1/dashboards/123":                       "/api/v1/dashboards/:id",
		"/api/v1/users/bob@example.com":                "/api/v1/users/:id",
		"/api/v1/x/0b9c1d2e-aaaa-bbbb-cccc-1234567890": "/api/v1/x/:id",
		"/healthz": "/healthz",
	}
	for in, want := range cases {
		if got := NormalizeRoute(in); got != want {
			t.Errorf("%q -> %q want %q", in, got, want)
		}
	}
}

func TestParseTraceparentRejectsGarbage(t *testing.T) {
	for _, s := range []string{"", "x", "01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "00-00000000000000000000000000000000-00f067aa0ba902b7-01", "00-zzf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"} {
		if _, _, ok := parseTraceparent(s); ok {
			t.Errorf("accepted %q", s)
		}
	}
}
