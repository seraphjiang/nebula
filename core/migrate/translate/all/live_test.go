package all

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate/translate"
)

// Live validation against the local dev data stack (docs/DEVDATA.md). Skipped unless NEBULA_DEVDATA=1. Read only:
// PPL, SQL, _count, instant queries and readonly=1 ClickHouse statements. Loopback only.

const (
	osURL   = "http://127.0.0.1:19200"
	promURL = "http://127.0.0.1:19090"
	chURL   = "http://127.0.0.1:18123"
)

func needLive(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 with the dev stack running (docs/DEVDATA.md)")
	}
}

func post(t *testing.T, u, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return do(t, req)
}

func do(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	cl := &http.Client{Timeout: 30 * time.Second}
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", req.URL, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b
}

type oqResult struct {
	Schema []struct{ Name, Type string } `json:"schema"`
	Rows   [][]any                       `json:"datarows"`
	Total  int                           `json:"total"`
}

func runPPL(t *testing.T, q string) oqResult {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"query": q})
	code, body := post(t, osURL+"/_plugins/_ppl", string(b))
	if code != 200 {
		t.Fatalf("PPL failed (%d) for %q: %.300s", code, q, body)
	}
	var r oqResult
	json.Unmarshal(body, &r)
	return r
}

func runOSSQL(t *testing.T, q string) oqResult {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"query": q})
	code, body := post(t, osURL+"/_plugins/_sql", string(b))
	if code != 200 {
		t.Fatalf("SQL failed (%d) for %q: %.300s", code, q, body)
	}
	var r oqResult
	json.Unmarshal(body, &r)
	return r
}

func tr(t *testing.T, from, to, text string, h translate.Hints) translate.TranslateResult {
	t.Helper()
	r, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: from, ToLanguage: to, Text: text, Hints: h})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var logsHints = translate.Hints{Index: "otel-logs-demo", FieldMap: map[string]string{"level": "severity_text", "app": "service", "msg": "body"}}

func TestLiveSPLToPPL(t *testing.T) {
	needLive(t)
	cases := []struct {
		spl     string
		minRows int
	}{
		{`index=otel-logs-demo level=ERROR`, 1},
		{`index=otel-logs-demo level=ERROR earliest=-30d | stats count by app`, 1},
		{`index=otel-logs-demo (level=ERROR OR level=WARN) NOT app=auth | stats count, dc(host) by app | sort -count`, 1},
		{`index=otel-logs-demo | stats count, avg(severity_number) as avg_sev, max(severity_number) by level | sort - count | head 3`, 1},
		{`index=otel-logs-demo earliest=-90d | timechart span=1h count by level`, 1},
		{`index=otel-logs-demo | top limit=3 app`, 1},
		{`index=otel-logs-demo | rare level`, 1},
		{`index=otel-logs-demo | eval sev=severity_number*2, tag=if(severity_number>10,"hi","lo") | where sev > 4 | table app sev tag | head 5`, 1},
		{`index=otel-logs-demo | dedup app | fields app host | rename app as svc`, 1},
		{`index=otel-logs-demo | rex field=body "(?<verb>[A-Z]+)" | head 3`, 1},
		{`index=otel-logs-demo host=*-1 | stats count by host`, 0},
		{`index=otel-logs-demo service IN ("auth","payment") OR level="WARN" | head 2`, 0},
		{`index=otel-logs-demo | bin _time span=6h | stats count by _time`, 1},
		{`index=otel-logs-demo | stats p95(severity_number) as p95, median(severity_number) by app`, 1},
	}
	for _, c := range cases {
		r := tr(t, "spl", "ppl", c.spl, logsHints)
		if r.Partial || r.Text == "" {
			t.Errorf("%s: partial: %+v", c.spl, r.Unsupported)
			continue
		}
		got := runPPL(t, r.Text)
		if len(got.Rows) < c.minRows {
			t.Errorf("%s -> %s: %d rows, want at least %d", c.spl, r.Text, len(got.Rows), c.minRows)
		}
	}
}

func TestLiveSPLToSQL(t *testing.T) {
	needLive(t)
	h := logsHints
	h.Table = "otel-logs-demo"
	for _, q := range []string{
		`index=otel-logs-demo level=ERROR | stats count by app | sort -count | head 3`,
		`index=otel-logs-demo | stats count, avg(severity_number) as a by level`,
		`index=otel-logs-demo | eval x=severity_number*2 | where x > 4 | stats count by app`,
		`index=otel-logs-demo | top limit=3 app`,
		`index=otel-logs-demo | timechart span=1h count`,
		`index=otel-logs-demo error | head 3`,
	} {
		r := tr(t, "spl", "sql", q, h)
		if r.Partial || r.Text == "" {
			t.Errorf("%s: partial: %+v", q, r.Unsupported)
			continue
		}
		func() {
			defer func() {
				if x := recover(); x != nil {
					t.Errorf("%s -> %s: %v", q, r.Text, x)
				}
			}()
			got := runOSSQL(t, r.Text)
			if len(got.Rows) == 0 && !strings.Contains(q, "error") {
				t.Errorf("%s -> %s: no rows", q, r.Text)
			}
		}()
	}
}

func TestLiveLuceneAndDSL(t *testing.T) {
	needLive(t)
	h := translate.Hints{Index: "otel-logs-demo"}
	count := func(dsl string) int {
		code, b := post(t, osURL+"/otel-logs-demo/_count", dsl)
		if code != 200 {
			t.Fatalf("_count %d: %.200s", code, b)
		}
		var r struct{ Count int }
		json.Unmarshal(b, &r)
		return r.Count
	}
	pplCount := func(ppl string) int {
		r := runPPL(t, ppl+" | stats count() as c")
		if len(r.Rows) == 0 {
			return 0
		}
		return int(r.Rows[0][0].(float64))
	}
	lq := []string{`severity_text:ERROR`, `severity_text:(ERROR OR WARN) AND service:payment`, `NOT severity_text:INFO`, `severity_number:[10 TO 20]`, `service:pay*`, `_exists_:trace_id`}
	for _, q := range lq {
		want := count(fmt.Sprintf(`{"query":{"query_string":{"query":%q}}}`, q))
		r := tr(t, "lucene", "ppl", q, h)
		if r.Partial {
			t.Errorf("%s: %+v", q, r.Unsupported)
			continue
		}
		if got := pplCount(r.Text); got != want {
			t.Errorf("lucene %q: PPL counts %d, _count says %d (%s)", q, got, want, r.Text)
		}
	}
	dq := []string{
		`{"query":{"bool":{"filter":[{"term":{"severity_text":"ERROR"}},{"range":{"severity_number":{"gte":1}}}]}}}`,
		`{"query":{"bool":{"must":[{"terms":{"service":["auth","payment"]}}],"must_not":[{"term":{"severity_text":"DEBUG"}}]}}}`,
		`{"query":{"bool":{"should":[{"term":{"severity_text":"ERROR"}},{"term":{"severity_text":"WARN"}}]}}}`,
		`{"query":{"prefix":{"service":"pay"}}}`,
		`{"query":{"exists":{"field":"trace_id"}}}`,
	}
	for _, q := range dq {
		var body map[string]any
		json.Unmarshal([]byte(q), &body)
		want := count(q)
		r := tr(t, "dsl", "ppl", q, h)
		if r.Partial {
			t.Errorf("%s: %+v", q, r.Unsupported)
			continue
		}
		text := strings.TrimSuffix(r.Text, " | head 10") // the translation adds the default hit limit; compare unbounded
		if got := pplCount(text); got != want {
			t.Errorf("dsl %s: PPL counts %d, _count says %d (%s)", q, got, want, r.Text)
		}
	}
	// aggregation translates to a runnable stats
	r := tr(t, "dsl", "ppl", `{"size":0,"aggs":{"by_svc":{"terms":{"field":"service","size":5},"aggs":{"a":{"avg":{"field":"severity_number"}}}}}}`, h)
	if res := runPPL(t, r.Text); len(res.Rows) == 0 || len(res.Rows) > 5 {
		t.Errorf("terms agg rows %d (%s)", len(res.Rows), r.Text)
	}
}

func promQuery(t *testing.T, q string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, promURL+"/api/v1/query", strings.NewReader(url.Values{"query": {q}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	code, b := do(t, req)
	var r struct {
		Status string
		Data   struct {
			ResultType string
			Result     []any
		}
		Error string
	}
	json.Unmarshal(b, &r)
	if code != 200 || r.Status != "success" {
		t.Fatalf("Prometheus rejected %q (%d): %s", q, code, r.Error)
	}
	return len(r.Data.Result), r.Data.ResultType
}

func TestLivePromQL(t *testing.T) {
	needLive(t)
	for _, q := range []string{
		`sum by (service) (rate(http_server_requests_total[5m]))`,
		`histogram_quantile(0.95, sum by (le, service) (rate(http_server_request_duration_seconds_bucket[1h])))`,
		`topk(2, process_resident_memory_bytes)`,
		`up{job="demo"} offset 5m`,
		`max_over_time(process_cpu_usage[1h:5m])`,
		`label_replace(up, "svc", "$1", "job", "(.*)")`,
	} {
		r := tr(t, "promql", "promql", q, translate.Hints{})
		if r.Partial || r.Text != q {
			t.Errorf("passthrough changed %q -> %q (%+v)", q, r.Text, r.Unsupported)
			continue
		}
		n1, k1 := promQuery(t, q)
		n2, k2 := promQuery(t, r.Text)
		if n1 != n2 || k1 != k2 {
			t.Errorf("%s: original %d %s, translated %d %s", q, n1, k1, n2, k2)
		}
	}
	// label mapping: job (the source's name) -> service (this schema's name) gives a runnable query
	r := tr(t, "promql", "promql", `sum by (job) (rate(http_server_requests_total{job="demo"}[5m]))`, translate.Hints{FieldMap: map[string]string{"job": "service"}})
	if r.Text != `sum by (service) (rate(http_server_requests_total{service="demo"}[5m]))` {
		t.Errorf("mapped: %s", r.Text)
	}
	promQuery(t, r.Text)
	// the unsupported-function report is on the translator side; Prometheus agrees that it is unknown
	bad := tr(t, "promql", "promql", `nosuch_fn(up)`, translate.Hints{})
	if !bad.Partial {
		t.Error("unknown function not reported")
	}
}

func chQuery(t *testing.T, q string) [][]any {
	t.Helper()
	pw := os.Getenv("NEBULA_DEV_CH_PASSWORD")
	if pw == "" {
		if f := os.Getenv("NEBULA_DEVDATA_ENV"); f != "" {
			pw = envFile(f)
		} else if home, err := os.UserHomeDir(); err == nil {
			pw = envFile(home + "/.config/nebula/devdata.env")
		}
	}
	if pw == "" {
		t.Skip("ClickHouse password not available (NEBULA_DEV_CH_PASSWORD or the devdata env file)")
	}
	req, _ := http.NewRequest(http.MethodPost, chURL+"/?database=otel&readonly=1&default_format=JSONCompact", bytes.NewReader([]byte(q)))
	req.SetBasicAuth("nebula", pw)
	code, b := do(t, req)
	if code != 200 {
		t.Fatalf("ClickHouse rejected %q (%d): %.300s", q, code, b)
	}
	var r struct{ Data [][]any }
	json.Unmarshal(b, &r)
	return r.Data
}

func envFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "NEBULA_DEV_CH_PASSWORD="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func TestLiveClickHouse(t *testing.T) {
	needLive(t)
	h := translate.Hints{TableMap: map[string]string{"logs": "otel.otel_logs"}, FieldMap: map[string]string{"service": "ServiceName", "level": "SeverityText"}}
	orig := `SELECT ServiceName, count() AS n FROM otel.otel_logs WHERE SeverityText = 'ERROR' GROUP BY ServiceName ORDER BY n DESC, ServiceName`
	mapped := `SELECT service, count() AS n FROM logs WHERE level = 'ERROR' GROUP BY service ORDER BY n DESC, service FORMAT JSON`
	r := tr(t, "clickhouse", "sql", mapped, h)
	if r.Partial {
		t.Fatalf("%+v", r.Unsupported)
	}
	a, b := chQuery(t, orig), chQuery(t, r.Text)
	if len(a) == 0 || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("original %v\ntranslated %v\n(%s)", a, b, r.Text)
	}
	// SPL to ClickHouse SQL dialect
	spl := tr(t, "spl", "sql", `index=x level=ERROR earliest=-90d | stats count by service | sort -count`, translate.Hints{Table: "otel.otel_logs", Dialect: "clickhouse", TimeField: "Timestamp", FieldMap: map[string]string{"service": "ServiceName", "level": "SeverityText"}})
	if spl.Partial {
		t.Fatalf("%+v", spl.Unsupported)
	}
	if rows := chQuery(t, spl.Text); len(rows) == 0 {
		t.Errorf("no rows for %s", spl.Text)
	}
}
