package datadog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

const apiK, appK = "APIKEY-secret-1", "APPKEY-secret-2"

var t0 = time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)

func fake(t *testing.T, h http.HandlerFunc) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("DD-API-KEY") != apiK || r.Header.Get("DD-APPLICATION-KEY") != appK {
			w.WriteHeader(403)
			w.Write([]byte(`{"errors":["Forbidden"]}`))
			return
		}
		h(w, r)
	}))
	old, oldS := baseURL, sleeper
	baseURL = func(host string) string { return srv.URL }
	var slept []time.Duration
	sleeper = func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return ctx.Err() }
	t.Cleanup(func() { srv.Close(); baseURL, sleeper = old, oldS })
	return srv
}

func inst(cfg string) connector.Instance {
	if cfg == "" {
		cfg = `{"site":"datadoghq.eu"}`
	}
	return connector.Instance{Config: json.RawMessage(cfg), Secrets: map[string]string{"apiKey": apiK, "appKey": appK}}
}

func run(q string, max int) ([]connector.Frame, error) {
	return (&Connector{}).Query(context.Background(), inst(""), connector.Request{Query: json.RawMessage(q), From: t0, To: t0.Add(time.Hour), MaxRows: max})
}

func TestSiteAllowlistAndHost(t *testing.T) {
	good := map[string]string{"datadoghq.com": "https://api.datadoghq.com", "datadoghq.eu": "https://api.datadoghq.eu", "us5.datadoghq.com": "https://api.us5.datadoghq.com", "ddog-gov.com": "https://api.ddog-gov.com"}
	for site, want := range good {
		s, err := newSession(json.RawMessage(`{"site":"`+site+`"}`), map[string]string{"apiKey": "a", "appKey": "b"})
		if err != nil || s.base != want {
			t.Errorf("%s: %v %v", site, s, err)
		}
	}
	if s, err := newSession(nil, map[string]string{"apiKey": "a", "appKey": "b"}); err != nil || s.base != "https://api.datadoghq.com" {
		t.Error("default site")
	}
	for _, bad := range []string{`{"site":"evil.com"}`, `{"site":"datadoghq.com.evil.com"}`, `{"site":"127.0.0.1:8210"}`,
		`{"site":"datadoghq.com@evil.com"}`, `{"site":"http://localhost"}`, `{"site":""}`, `{"site":"DATADOGHQ.COM"}`,
		`{"site":"datadoghq.com","host":"x"}`, `{"site":"datadoghq.com","timeoutSeconds":9999}`} {
		if _, err := newSession(json.RawMessage(bad), map[string]string{"apiKey": "a", "appKey": "b"}); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if _, err := newSession(nil, map[string]string{"apiKey": "a"}); err == nil {
		t.Error("missing appKey accepted")
	}
}

const v1Fixture = `{"status":"ok","res_type":"time_series","series":[
{"metric":"system.cpu.user","display_name":"system.cpu.user","expression":"avg:system.cpu.user{*} by {host}","scope":"host:web-1","tag_set":["host:web-1","env:prod","bare"],
 "unit":[{"short_name":"%","name":"percent"},null],"pointlist":[[1714564800000.0,12.5],[1714564860000.0,null],[1714564920000.0,14.0]]},
{"metric":"system.cpu.user","display_name":"system.cpu.user","expression":"avg:system.cpu.user{*} by {host}","scope":"host:web-2","tag_set":["host:web-2"],"pointlist":[[1714564800000.0,3.0]]}]}`

func TestMetricsV1(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/query" || q.Get("from") != "1714564800" || q.Get("to") != "1714568400" || q.Get("query") == "" {
			t.Errorf("bad request %s", r.URL)
		}
		w.Write([]byte(v1Fixture))
	})
	fr, err := run(`{"kind":"metrics","query":"avg:system.cpu.user{*} by {host}"}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 2 {
		t.Fatal(len(fr))
	}
	l := fr[0].Fields[1].Labels
	if l["host"] != "web-1" || l["env"] != "prod" || l["bare"] != "" || l["__name__"] != "system.cpu.user" || fr[0].Fields[1].Unit != "%" {
		t.Fatalf("%v", fr[0].Fields[1])
	}
	if fr[0].Values[0][0] != "2024-05-01T12:00:00Z" || fr[0].Values[1][1] != nil || fr[0].Values[1][2] != 14.0 {
		t.Fatalf("%v", fr[0].Values)
	}
	fr, _ = run(`{"kind":"metrics","query":"x"}`, 2) // cap is global across series
	if len(fr[0].Values[0])+len(fr[1].Values[0]) != 2 || !fr[1].Meta.Truncated {
		t.Fatalf("cap: %v %v", fr[0].Values, fr[1].Values)
	}
}

func TestMetricsV1QueryErrorAndHTTPErrors(t *testing.T) {
	var code int32 = 400
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(atomic.LoadInt32(&code)))
		w.Write([]byte(`{"errors":["Error parsing query: unable to parse avg:"]}`))
	})
	want := map[int]struct {
		code string
		http int
	}{400: {"validation_failed", 422}, 403: {"upstream_unauthorized", 502}, 404: {"upstream_not_found", 404}, 500: {"upstream_error", 502}, 503: {"upstream_error", 502}}
	for st, w := range want {
		atomic.StoreInt32(&code, int32(st))
		_, err := run(`{"kind":"metrics","query":"avg:"}`, 0)
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != w.code || ae.Status != w.http {
			t.Errorf("%d: %v", st, err)
		}
		if st == 400 && !strings.Contains(ae.Message, "unable to parse") {
			t.Error("detail missing")
		}
		if strings.Contains(err.Error(), apiK) || strings.Contains(err.Error(), appK) {
			t.Error("key leaked")
		}
	}
}

func TestMetricsV2(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Data struct {
				Type       string
				Attributes struct {
					From, To int64
					Queries  []map[string]string
					Formulas []map[string]string
				}
			}
		}
		json.NewDecoder(r.Body).Decode(&in)
		a := in.Data.Attributes
		if r.Method != "POST" || r.URL.Path != "/api/v2/query/timeseries" || in.Data.Type != "timeseries_request" || a.From != t0.UnixMilli() ||
			a.Queries[0]["data_source"] != "metrics" || a.Formulas[0]["formula"] != "a / b" {
			t.Errorf("bad body %+v", in)
		}
		w.Write([]byte(`{"data":{"type":"timeseries_response","attributes":{
"series":[{"group_tags":["service:api"],"query_index":0,"unit":[{"short_name":"req"}]},{"group_tags":["service:web"],"query_index":0,"unit":null}],
"times":[1714564800000,1714564860000],"values":[[1.5,2.5],[3,null]]}}}`))
	})
	fr, err := run(`{"kind":"metricsV2","queries":[{"name":"a","query":"sum:x{*}"},{"name":"b","query":"sum:y{*}"}],"formulas":["a / b"]}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 2 || fr[0].Fields[1].Labels["service"] != "api" || fr[0].Fields[1].Unit != "req" || fr[1].Values[1][1] != nil || fr[0].Values[1][1] != 2.5 {
		t.Fatalf("%+v", fr)
	}
	if !strings.HasPrefix(fr[0].Name, "a / b") {
		t.Fatal(fr[0].Name)
	}
	for _, q := range []string{`{"kind":"metricsV2","queries":[]}`, `{"kind":"metricsV2","queries":[{"name":"","query":"x"}]}`} {
		if _, err := run(q, 0); err == nil {
			t.Error(q)
		}
	}
}

func logPage(n int, start int, after string) string {
	var items []string
	for i := 0; i < n; i++ {
		items = append(items, `{"id":"id`+itoa(int64(start+i))+`","type":"log","attributes":{"timestamp":"2024-05-01T12:00:00Z","status":"error","host":"h","service":"api","message":"boom","tags":["env:prod","team:core"],"attributes":{"http":{"status_code":500}}}}`)
	}
	meta := `{}`
	if after != "" {
		meta = `{"page":{"after":"` + after + `"}}`
	}
	return `{"data":[` + strings.Join(items, ",") + `],"meta":` + meta + `}`
}

func TestLogsPaginationAndCaps(t *testing.T) {
	var calls int32
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Filter map[string]any
			Sort   string
			Page   struct {
				Limit  int
				Cursor string
			}
		}
		json.NewDecoder(r.Body).Decode(&in)
		n := int(atomic.AddInt32(&calls, 1))
		if in.Filter["query"] != "service:api status:error" || in.Sort != "-timestamp" || in.Filter["from"] != "2024-05-01T12:00:00Z" {
			t.Errorf("bad body %+v", in)
		}
		if (n == 1) != (in.Page.Cursor == "") {
			t.Errorf("cursor misuse call %d: %q", n, in.Page.Cursor)
		}
		if in.Page.Limit > 1000 {
			t.Errorf("page limit %d", in.Page.Limit)
		}
		w.Write([]byte(logPage(in.Page.Limit, n*1000, "cur"+itoa(int64(n)))))
	})
	q := `{"kind":"logs","query":"service:api status:error","maxPages":3}`
	fr, err := run(q, 100000)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(fr[0].Values[0]) != 3000 || !fr[0].Meta.Truncated {
		t.Fatalf("calls=%d rows=%d trunc=%v", calls, len(fr[0].Values[0]), fr[0].Meta.Truncated)
	}
	atomic.StoreInt32(&calls, 0)
	fr, err = run(`{"kind":"logs","query":"service:api status:error"}`, 1500)
	if err != nil || len(fr[0].Values[0]) != 1500 || calls != 2 || !fr[0].Meta.Truncated {
		t.Fatalf("calls=%d rows=%d err=%v", calls, len(fr[0].Values[0]), err)
	}
	tags := fr[0].Values[5][0].(map[string]string)
	if tags["env"] != "prod" || fr[0].Values[4][0] != "boom" {
		t.Fatal("columns")
	}
}

func TestLogsLastPageNotTruncated(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(logPage(2, 0, ""))) })
	fr, err := run(`{"kind":"logs"}`, 0)
	if err != nil || len(fr[0].Values[0]) != 2 || fr[0].Meta.Truncated {
		t.Fatalf("%v %+v", err, fr)
	}
	if _, err := run(`{"kind":"logs","sort":"bogus"}`, 0); err == nil {
		t.Error("sort accepted")
	}
}

func TestRateLimitRetryThenSuccess(t *testing.T) {
	var n int32
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) <= 2 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(429)
			w.Write([]byte(`{"errors":["rate limited"]}`))
			return
		}
		w.Write([]byte(v1Fixture))
	})
	var slept []time.Duration
	sleeper = func(ctx context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	if _, err := run(`{"kind":"metrics","query":"x"}`, 0); err != nil {
		t.Fatal(err)
	}
	if n != 3 || len(slept) != 2 || slept[0] != 2*time.Second {
		t.Fatalf("n=%d slept=%v", n, slept)
	}
}

func TestRateLimitGivesUp(t *testing.T) {
	var n int32
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.Header().Set("X-RateLimit-Reset", "45")
		w.WriteHeader(429)
	})
	_, err := run(`{"kind":"metrics","query":"x"}`, 0)
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 429 || ae.Code != "upstream_rate_limited" || !strings.Contains(ae.Hint, "45") || n != 1 {
		t.Fatalf("n=%d %v", n, err)
	}
	// persistent short 429s: bounded attempts
	n = 0
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(429)
	})
	sleeper = func(ctx context.Context, d time.Duration) error { return nil }
	_, err = run(`{"kind":"metrics","query":"x"}`, 0)
	if !errors.As(err, &ae) || ae.Status != 429 || n != maxRetries+1 {
		t.Fatalf("n=%d %v", n, err)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	h := http.Header{}
	if retryAfter(h) != time.Second {
		t.Fatal("default")
	}
	h.Set("Retry-After", "7")
	if retryAfter(h) != 7*time.Second {
		t.Fatal("secs")
	}
	now = func() time.Time { return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC) }
	defer func() { now = time.Now }()
	h.Set("Retry-After", "Mon, 01 Jan 2024 00:00:09 GMT")
	if retryAfter(h) != 9*time.Second {
		t.Fatalf("date %v", retryAfter(h))
	}
}

func TestCancellationDuringRateLimitWait(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Retry-After", "5"); w.WriteHeader(429) })
	sleeper = sleepCtx
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := (&Connector{}).Query(ctx, inst(""), connector.Request{Query: json.RawMessage(`{"kind":"metrics","query":"x"}`), From: t0, To: t0.Add(time.Hour)})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("%v", err)
	}
}

func TestOwnTimeoutMapped(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) { time.Sleep(1500 * time.Millisecond) })
	_, err := (&Connector{}).Query(context.Background(), inst(`{"timeoutSeconds":1}`), connector.Request{Query: json.RawMessage(`{"kind":"metrics","query":"x"}`), From: t0, To: t0.Add(time.Hour)})
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 504 {
		t.Fatalf("%v", err)
	}
}

func TestTestMethodAndRedirect(t *testing.T) {
	var paths []string
	fake(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/api/v1/validate" {
			w.Write([]byte(`{"valid":true}`))
			return
		}
		w.Write([]byte(`{"status":"ok","series":[]}`))
	})
	if err := (&Connector{}).Test(context.Background(), inst("")); err != nil || len(paths) != 2 {
		t.Fatalf("%v %v", err, paths)
	}
	// bad app key: validate passes, query fails
	bad := inst("")
	bad.Secrets["appKey"] = "wrong"
	var ae *apierr.Error
	if err := (&Connector{}).Test(context.Background(), bad); !errors.As(err, &ae) || ae.Code != "upstream_unauthorized" {
		t.Fatal(err)
	}

	var hit int32
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { atomic.AddInt32(&hit, 1) }))
	defer evil.Close()
	fake(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, evil.URL, 307) })
	if err := (&Connector{}).Test(context.Background(), inst("")); err == nil || hit != 0 {
		t.Fatalf("redirect followed hit=%d err=%v", hit, err)
	}
}

func TestQueryValidation(t *testing.T) {
	fake(t, func(w http.ResponseWriter, r *http.Request) { t.Error("must not call upstream") })
	for _, q := range []string{`{"kind":"nope"}`, `{"kind":"metrics","query":""}`, `{"kind":"metrics","query":"x","extra":1}`, `not json`} {
		if _, err := run(q, 0); err == nil {
			t.Error(q)
		}
	}
	_, err := (&Connector{}).Query(context.Background(), inst(""), connector.Request{Query: json.RawMessage(`{"kind":"logs"}`)})
	if err == nil {
		t.Error("missing range accepted")
	}
}

func TestRegistered(t *testing.T) {
	c, ok := connector.Default.Get("datadog")
	if !ok {
		t.Fatal("not registered")
	}
	for _, s := range []json.RawMessage{c.ConfigSchema(), c.SecretsSchema(), c.QuerySchema()} {
		if !json.Valid(s) {
			t.Fatal("invalid schema")
		}
	}
}
