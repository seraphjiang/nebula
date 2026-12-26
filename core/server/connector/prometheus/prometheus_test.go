package prometheus

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// Fixtures copied from real Prometheus 2.5x responses.
const matrixFixture = `{"status":"success","data":{"resultType":"matrix","result":[
{"metric":{"__name__":"up","instance":"localhost:9090","job":"prometheus"},"values":[[1735689600,"1"],[1735689615,"1"],[1735689630.5,"NaN"]]},
{"metric":{"__name__":"up","instance":"localhost:9100","job":"node"},"values":[[1735689600,"0"],[1735689615,"+Inf"]]}]}}`

const vectorFixture = `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"api"},"value":[1735689600.123,"1"]}]},"warnings":["PromQL info: metric might not be a counter"]}`

type fakeProm struct {
	mu   sync.Mutex
	last *http.Request
	form map[string][]string
	h    http.HandlerFunc
}

func (f *fakeProm) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.last, f.form = r, r.Form
	f.mu.Unlock()
	f.h(w, r)
}

func setup(t *testing.T, h http.HandlerFunc, cfg map[string]any, secrets map[string]string) (*Connector, connector.Instance, *fakeProm) {
	t.Helper()
	f := &fakeProm{h: h}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg["baseUrl"] = srv.URL
	raw, _ := json.Marshal(cfg)
	return New(Options{AllowLoopback: true, Now: func() time.Time { return time.Unix(1735689600+3600, 0) }}),
		connector.Instance{ID: "ds1", Config: raw, Secrets: secrets}, f
}

func writeJSON(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(s))
	}
}

func q(s string) connector.Request { return connector.Request{Query: json.RawMessage(s)} }

func TestRangeQueryFrames(t *testing.T) {
	c, in, f := setup(t, writeJSON(matrixFixture), map[string]any{}, nil)
	from := time.Unix(1735689600, 0)
	req := q(`{"type":"range","expr":"up","step":"15s"}`)
	req.From, req.To = from, from.Add(time.Minute)
	frames, err := c.Query(context.Background(), in, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 2 {
		t.Fatalf("frames=%d", len(frames))
	}
	fr := frames[0]
	if fr.Fields[1].Labels["job"] != "prometheus" || fr.Fields[1].Labels["instance"] != "localhost:9090" {
		t.Fatalf("labels: %+v", fr.Fields[1].Labels)
	}
	if fr.Name != `up{instance="localhost:9090",job="prometheus"}` {
		t.Fatalf("name %q", fr.Name)
	}
	if fr.Values[0][0] != "2025-01-01T00:00:00Z" || fr.Values[1][0] != 1.0 {
		t.Fatalf("values %+v", fr.Values)
	}
	if fr.Values[0][2] != "2025-01-01T00:00:30.5Z" || fr.Values[1][2] != nil {
		t.Fatalf("NaN must become null: %+v", fr.Values)
	}
	if frames[1].Values[1][1] != nil {
		t.Fatal("+Inf must become null")
	}
	if _, err := json.Marshal(frames); err != nil {
		t.Fatalf("frames must marshal: %v", err)
	}
	if f.form["step"][0] != "15" || f.form["start"][0] != "1735689600.000" || f.form["end"][0] != "1735689660.000" {
		t.Fatalf("form %v", f.form)
	}
	if f.last.URL.Path != "/api/v1/query_range" || f.last.Method != "POST" {
		t.Fatalf("%s %s", f.last.Method, f.last.URL.Path)
	}
}

func TestInstantQueryAndWarnings(t *testing.T) {
	c, in, f := setup(t, writeJSON(vectorFixture), map[string]any{}, nil)
	req := q(`{"type":"instant","expr":"up"}`)
	req.To = time.Unix(1735689600, 0)
	frames, err := c.Query(context.Background(), in, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != 1 || len(frames[0].Values[0]) != 1 || f.form["time"][0] != "1735689600.000" {
		t.Fatalf("%+v %v", frames, f.form)
	}
	if len(frames[0].Meta.Warnings) != 1 || frames[0].Meta.ExecutedQuery != "up" {
		t.Fatalf("meta %+v", frames[0].Meta)
	}
}

func TestScalarAndEmpty(t *testing.T) {
	c, in, _ := setup(t, writeJSON(`{"status":"success","data":{"resultType":"scalar","result":[1735689600,"42"]}}`), map[string]any{}, nil)
	fr, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"scalar(vector(42))"}`))
	if err != nil || fr[0].Values[1][0] != 42.0 {
		t.Fatalf("%v %+v", err, fr)
	}
	c, in, _ = setup(t, writeJSON(`{"status":"success","data":{"resultType":"matrix","result":[]}}`), map[string]any{}, nil)
	fr, err = c.Query(context.Background(), in, q(`{"type":"range","expr":"nothing"}`))
	if err != nil || len(fr) != 1 || len(fr[0].Values[0]) != 0 {
		t.Fatalf("empty result must be one empty frame: %v %+v", err, fr)
	}
}

func TestStepHandling(t *testing.T) {
	span := 24 * time.Hour
	if d, w, err := chooseStep(nil, span, 11000); err != nil || d != span/250 || w != "" {
		t.Fatalf("auto %v %q %v", d, w, err)
	}
	// 1s over 24h = 86400 points > 11000: raised
	d, w, err := chooseStep("1s", span, 11000)
	if err != nil || d < 7856*time.Millisecond || d > 7857*time.Millisecond || !strings.Contains(w, "raised") {
		t.Fatalf("raise %v %q %v", d, w, err)
	}
	if d, _, _ := chooseStep(float64(60), span, 11000); d != time.Minute {
		t.Fatalf("numeric %v", d)
	}
	if d, _, _ := chooseStep("30", span, 11000); d != 30*time.Second {
		t.Fatalf("numeric string %v", d)
	}
	for _, bad := range []any{"abc", "-5s", float64(0)} {
		if _, _, err := chooseStep(bad, span, 11000); !errors.Is(err, cx.ErrBadRequest) {
			t.Fatalf("%v should be bad request: %v", bad, err)
		}
	}
	// MaxRows lowers the point budget
	if d, _, _ := chooseStep("1s", time.Hour, 100); d < 36*time.Second {
		t.Fatalf("maxRows cap not applied to step: %v", d)
	}
}

func TestStepRaisedEndToEnd(t *testing.T) {
	c, in, f := setup(t, writeJSON(`{"status":"success","data":{"resultType":"matrix","result":[]}}`), map[string]any{}, nil)
	req := q(`{"type":"range","expr":"up","step":"1s"}`)
	req.From, req.To = time.Unix(0, 0), time.Unix(86400, 0)
	fr, err := c.Query(context.Background(), in, req)
	if err != nil {
		t.Fatal(err)
	}
	if f.form["step"][0] == "1" || len(fr[0].Meta.Warnings) == 0 {
		t.Fatalf("step %v warnings %v", f.form["step"], fr[0].Meta.Warnings)
	}
}

func TestCaps(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"status":"success","data":{"resultType":"matrix","result":[`)
	for i := 0; i < 5; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		sb.WriteString(`{"metric":{"__name__":"m","i":"` + string(rune('a'+i)) + `"},"values":[[1,"1"],[2,"2"],[3,"3"],[4,"4"]]}`)
	}
	sb.WriteString(`]}}`)
	c, in, _ := setup(t, writeJSON(sb.String()), map[string]any{"maxSeries": 3}, nil)
	req := q(`{"type":"range","expr":"m"}`)
	req.MaxRows = 2
	fr, err := c.Query(context.Background(), in, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 3 || len(fr[0].Values[0]) != 2 || !fr[0].Meta.Truncated || fr[0].Meta.RowLimit != 2 {
		t.Fatalf("series=%d points=%d meta=%+v", len(fr), len(fr[0].Values[0]), fr[0].Meta)
	}
}

func TestMetadataQueries(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/labels":
			writeJSON(`{"status":"success","data":["__name__","instance","job"]}`)(w, r)
		case "/api/v1/label/job/values":
			writeJSON(`{"status":"success","data":["node","prometheus"]}`)(w, r)
		case "/api/v1/series":
			writeJSON(`{"status":"success","data":[{"__name__":"up","job":"node","instance":"a"},{"__name__":"up","job":"prometheus"}]}`)(w, r)
		default:
			http.NotFound(w, r)
		}
	}
	c, in, f := setup(t, h, map[string]any{}, nil)
	ctx := context.Background()
	fr, err := c.Query(ctx, in, q(`{"type":"labels"}`))
	if err != nil || len(fr[0].Values[0]) != 3 || fr[0].Fields[0].Name != "label" {
		t.Fatalf("%v %+v", err, fr)
	}
	fr, err = c.Query(ctx, in, q(`{"type":"labelValues","label":"job","match":["up{job=~\"n.*\"}"]}`))
	if err != nil || fr[0].Values[0][1] != "prometheus" || f.last.Method != "GET" || f.form["match[]"][0] != `up{job=~"n.*"}` {
		t.Fatalf("%v %+v %v", err, fr, f.form)
	}
	fr, err = c.Query(ctx, in, q(`{"type":"series","match":["up"]}`))
	if err != nil || len(fr[0].Fields) != 3 || fr[0].Fields[0].Name != "__name__" || fr[0].Values[1][0] != "a" || fr[0].Values[1][1] != nil {
		t.Fatalf("%v %+v", err, fr)
	}
	fr, err = c.Query(ctx, in, func() connector.Request { r := q(`{"type":"series","match":["up"]}`); r.MaxRows = 1; return r }())
	if err != nil || !fr[0].Meta.Truncated || len(fr[0].Values[0]) != 1 {
		t.Fatalf("series cap: %v %+v", err, fr)
	}
}

func TestQueryValidation(t *testing.T) {
	c, in, _ := setup(t, writeJSON(vectorFixture), map[string]any{}, nil)
	for _, bad := range []string{
		`{}`, `{"type":"instant"}`, `{"type":"nope"}`, `{"type":"series"}`, `{"type":"series","match":[]}`,
		`{"type":"labelValues"}`, `{"type":"labelValues","label":"a/b"}`, `{"type":"instant","expr":"up","extra":1}`,
		`{"type":"range","expr":"up","step":true}`, `{"type":"instant","expr":"up","time":"yesterday"}`,
	} {
		if _, err := c.Query(context.Background(), in, q(bad)); !errors.Is(err, cx.ErrBadRequest) {
			t.Errorf("%s: want bad request, got %v", bad, err)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	c := New(Options{AllowLoopback: true})
	for name, cfg := range map[string]string{
		"missing url":      `{}`,
		"unknown field":    `{"baseUrl":"http://x","bogus":1}`,
		"basic no user":    `{"baseUrl":"http://x","authType":"basic"}`,
		"ftp":              `{"baseUrl":"ftp://x"}`,
		"creds in url":     `{"baseUrl":"http://u:p@x"}`,
		"huge timeout":     `{"baseUrl":"http://x","timeoutSeconds":9999}`,
		"bad cidr":         `{"baseUrl":"http://x","allowedAddressRanges":["nope"]}`,
		"basic no secret":  `{"baseUrl":"http://x","authType":"basic","username":"u"}`,
		"bearer no secret": `{"baseUrl":"http://x","authType":"bearer"}`,
	} {
		if err := c.Test(context.Background(), connector.Instance{Config: json.RawMessage(cfg)}); !errors.Is(err, cx.ErrBadRequest) {
			t.Errorf("%s: want bad request, got %v", name, err)
		}
	}
	err := c.Test(context.Background(), connector.Instance{Config: json.RawMessage(`{"baseUrl":"http://x"}`), Secrets: map[string]string{"surprise": "1"}})
	if !errors.Is(err, cx.ErrBadRequest) {
		t.Errorf("unknown secret must be rejected: %v", err)
	}
	// mTLS half-configured
	err = c.Test(context.Background(), connector.Instance{Config: json.RawMessage(`{"baseUrl":"https://x"}`), Secrets: map[string]string{"tlsClientCert": "x"}})
	if !errors.Is(err, cx.ErrBadRequest) {
		t.Errorf("half mTLS: %v", err)
	}
}

func TestAuthHeaders(t *testing.T) {
	var got string
	h := func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		writeJSON(vectorFixture)(w, r)
	}
	c, in, _ := setup(t, h, map[string]any{"authType": "bearer"}, map[string]string{"bearerToken": "tok123"})
	if _, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"up"}`)); err != nil || got != "Bearer tok123" {
		t.Fatalf("%v %q", err, got)
	}
	c, in, _ = setup(t, h, map[string]any{"authType": "basic", "username": "alice"}, map[string]string{"password": "s3cret"})
	if err := c.Test(context.Background(), in); err != nil || got != "Basic YWxpY2U6czNjcmV0" {
		t.Fatalf("%v %q", err, got)
	}
}

func TestPathPrefix(t *testing.T) {
	var path string
	h := func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path; writeJSON(vectorFixture)(w, r) }
	f := &fakeProm{h: h}
	srv := httptest.NewServer(f)
	defer srv.Close()
	cfg, _ := json.Marshal(map[string]any{"baseUrl": srv.URL + "/prometheus/"})
	c := New(Options{AllowLoopback: true})
	if err := c.Test(context.Background(), connector.Instance{Config: cfg}); err != nil || path != "/prometheus/api/v1/query" {
		t.Fatalf("%v %q", err, path)
	}
}

func TestErrorMapping(t *testing.T) {
	status := func(code int, body string, hdr map[string]string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range hdr {
				w.Header().Set(k, v)
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		}
	}
	cases := []struct {
		name string
		h    http.HandlerFunc
		want error
		sub  string
	}{
		{"401", status(401, "Unauthorized\n", nil), cx.ErrUnauthorized, ""},
		{"403", status(403, "", nil), cx.ErrForbidden, ""},
		{"429", status(429, "slow down", map[string]string{"Retry-After": "7"}), cx.ErrRateLimited, ""},
		{"parse error", status(400, `{"status":"error","errorType":"bad_data","error":"1:4: parse error: unexpected end of input"}`, nil), cx.ErrBadRequest, "parse error"},
		{"timeout 422", status(422, `{"status":"error","errorType":"timeout","error":"query timed out in expression evaluation"}`, nil), cx.ErrBadRequest, "timed out"},
		{"503", status(503, `{"status":"error","errorType":"unavailable","error":"overloaded"}`, nil), cx.ErrUpstream, "overloaded"},
		{"504", status(504, "", nil), cx.ErrTimeout, ""},
		{"200 error status", status(200, `{"status":"error","errorType":"execution","error":"boom"}`, nil), cx.ErrBadRequest, "boom"},
		{"truncated json", status(200, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"a"`, nil), cx.ErrTruncated, ""},
		{"html", status(200, `<html>login</html>`, nil), cx.ErrUpstream, ""},
		{"redirect", status(302, "", map[string]string{"Location": "http://169.254.169.254/"}), cx.ErrUpstream, "redirect"},
	}
	for _, tc := range cases {
		c, in, _ := setup(t, tc.h, map[string]any{}, nil)
		_, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"up"}`))
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.sub) {
			t.Errorf("%s: got %v want %v", tc.name, err, tc.want)
		}
	}
	// Retry-After surfaced
	c, in, _ := setup(t, status(429, "", map[string]string{"Retry-After": "7"}), map[string]any{}, nil)
	_, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"up"}`))
	var ce *cx.Error
	if !errors.As(err, &ce) || ce.RetryAfter != 7*time.Second {
		t.Fatalf("retry-after: %v", err)
	}
}

func TestTruncatedBodyMidStream(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = w.Write([]byte(`{"status":"success","da`))
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}
	c, in, _ := setup(t, h, map[string]any{}, nil)
	_, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"up"}`))
	if !errors.Is(err, cx.ErrTruncated) {
		t.Fatalf("got %v", err)
	}
}

func TestTimeout(t *testing.T) {
	release := make(chan struct{})
	h := func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}
	c, in, _ := setup(t, h, map[string]any{}, nil)
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Query(ctx, in, q(`{"type":"instant","expr":"up"}`))
	if !errors.Is(err, cx.ErrTimeout) || time.Since(start) > 3*time.Second {
		t.Fatalf("got %v after %v", err, time.Since(start))
	}
}

func TestResponseTooLarge(t *testing.T) {
	c, in, _ := setup(t, writeJSON(`{"status":"success","data":["`+strings.Repeat("x", 4000)+`"]}`), map[string]any{"maxResponseBytes": 1024}, nil)
	_, err := c.Query(context.Background(), in, q(`{"type":"labels"}`))
	if !errors.Is(err, cx.ErrTooLarge) {
		t.Fatalf("got %v", err)
	}
}

func TestSSRFProtection(t *testing.T) {
	srv := httptest.NewServer(writeJSON(vectorFixture))
	defer srv.Close()
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	prod := New(Options{}) // default policy: loopback blocked
	cfg := func(extra string) connector.Instance {
		return connector.Instance{Config: json.RawMessage(`{"baseUrl":"` + srv.URL + `"` + extra + `}`)}
	}
	if err := prod.Test(context.Background(), cfg("")); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("loopback must be blocked by default: %v", err)
	}
	if err := prod.Test(context.Background(), cfg(`,"allowedAddressRanges":["127.0.0.0/8"]`)); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("a datasource must not open loopback for itself: %v", err)
	}
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}})
	if err := prod.Test(context.Background(), cfg("")); err != nil {
		t.Fatalf("operator allowance must work: %v", err)
	}
	if err := prod.Test(context.Background(), cfg(`,"allowedAddressRanges":["10.0.0.0/8"]`)); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("a datasource range that excludes loopback narrows it away: %v", err)
	}
	netguard.SetPlatform(netguard.DefaultPolicy())
	// metadata can never be allowed, even with an explicit range and AllowLoopback
	for _, host := range []string{"169.254.169.254", "[::ffff:169.254.169.254]", "[fd00:ec2::254]", "0.0.0.0", "[::1]"} {
		in := connector.Instance{Config: json.RawMessage(`{"baseUrl":"http://` + host + `:` + itoa(port) + `","allowedAddressRanges":["169.254.0.0/16","fd00:ec2::/32"],"timeoutSeconds":2}`)}
		err := New(Options{AllowLoopback: false}).Test(context.Background(), in)
		if host == "0.0.0.0" || host == "[::1]" {
			if !errors.Is(err, cx.ErrBlocked) {
				t.Errorf("%s: %v", host, err)
			}
			continue
		}
		if !errors.Is(err, cx.ErrBlocked) || !strings.Contains(err.Error(), "metadata") {
			t.Errorf("%s: metadata must always be blocked: %v", host, err)
		}
	}
	// A redirect to the metadata IP is never followed (also covered by dial check).
	redir := httptest.NewServer(http.RedirectHandler("http://169.254.169.254/latest/meta-data/", 302))
	defer redir.Close()
	err := New(Options{AllowLoopback: true}).Test(context.Background(), connector.Instance{Config: json.RawMessage(`{"baseUrl":"` + redir.URL + `"}`)})
	if !errors.Is(err, cx.ErrUpstream) {
		t.Fatalf("redirect: %v", err)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestNoSecretsInErrors(t *testing.T) {
	c, in, _ := setup(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) },
		map[string]any{"authType": "bearer"}, map[string]string{"bearerToken": "SUPERSECRETTOKEN"})
	_, err := c.Query(context.Background(), in, q(`{"type":"instant","expr":"up"}`))
	if err == nil || strings.Contains(err.Error(), "SUPERSECRETTOKEN") {
		t.Fatalf("%v", err)
	}
}

func TestRegisteredAndSchemasValid(t *testing.T) {
	got, ok := connector.Default.Get("prometheus")
	if !ok || got.Title() != "Prometheus" {
		t.Fatal("not registered")
	}
	for name, raw := range map[string]json.RawMessage{"config": got.ConfigSchema(), "secrets": got.SecretsSchema(), "query": got.QuerySchema()} {
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil || m["additionalProperties"] != false {
			t.Errorf("%s schema must be strict JSON: %v", name, err)
		}
	}
	// compile all three
	c := New(Options{})
	for _, s := range []*cx.Schema{c.cfgS, c.secS, c.qryS} {
		if err := s.Validate("x", []byte(`{}`)); err != nil && strings.Contains(err.Error(), "internal") {
			t.Fatal(err)
		}
	}
}
