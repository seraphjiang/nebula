package datasource_test

import (
	"bufio"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	_ "nebula.dev/nebula/core/server/connector/clickhouse"
	"nebula.dev/nebula/core/server/connector/netguard"
	_ "nebula.dev/nebula/core/server/connector/opensearch"
	_ "nebula.dev/nebula/core/server/connector/prometheus"
	"nebula.dev/nebula/core/server/datasource"
)

// These tests run the language layer against the real local dev stack (docs/DEVDATA.md). They are skipped unless
// NEBULA_DEVDATA=1, and the stack must already be running: they never start or stop containers.
func devEnv(t *testing.T) *env {
	t.Helper()
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 with the dev stack running (npm run devdata:up)")
	}
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}}) // the operator's allowance
	return newEnv(t, func(c *datasource.Config) { c.Registry = connector.Default; c.HardCap = 5000 })
}

func devPassword(t *testing.T) string {
	if v := os.Getenv("NEBULA_DEV_CH_PASSWORD"); v != "" { // CI: the throwaway password of the service container, no env file (M8.12)
		return v
	}
	path := os.Getenv("NEBULA_DEVDATA_ENV")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".config", "nebula", "devdata.env")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Skip("no dev data env file: " + err.Error())
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "NEBULA_DEV_CH_PASSWORD="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	t.Skip("NEBULA_DEV_CH_PASSWORD not in the env file")
	return ""
}

func devPort(env, def string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	return def
}

func createDev(e *env, typ, name string, cfg map[string]any, sec map[string]any) string {
	body := map[string]any{"name": name, "type": typ, "config": cfg}
	if sec != nil {
		body["secrets"] = sec
	}
	r := e.do("POST", "/v1/datasources", "admin-a", body)
	e.want(r, 201, "")
	return r.JSON["id"].(string)
}

func colIndex(fr map[string]any, name string) int {
	for i, f := range fr["fields"].([]any) {
		if f.(map[string]any)["name"] == name {
			return i
		}
	}
	return -1
}

func TestDevDataPPLAndTraceShapeAgainstOpenSearch(t *testing.T) {
	e := devEnv(t)
	id := createDev(e, "opensearch", "dev-os", map[string]any{"baseUrl": "http://127.0.0.1:" + devPort("NEBULA_DEV_OS_PORT", "19200")}, nil)
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil), 200, "")
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "text": "source=otel-logs-demo | stats count() as n by service | sort - n"})
	e.want(r, 200, "")
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if fr["meta"].(map[string]any)["shape"] != "table" || colIndex(fr, "service") < 0 || len(fr["values"].([]any)[0].([]any)) < 3 {
		t.Fatalf("%s", r.Raw)
	}
	// PPL with the time range applied through timeField
	tr := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "timeField": "@timestamp",
		"timeRange": map[string]any{"from": "now-48h", "to": "now"}, "text": "source=otel-logs-demo | stats count() as n"})
	e.want(tr, 200, "")
	none := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "timeField": "@timestamp",
		"timeRange": map[string]any{"from": "now-72h", "to": "now-60h"}, "text": "source=otel-logs-demo | stats count() as n"})
	e.want(none, 200, "")
	count := func(r resp) float64 {
		v := r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)
		if len(v) == 0 || len(v[0].([]any)) == 0 {
			return 0
		}
		return v[0].([]any)[0].(float64)
	}
	if count(tr) <= 0 || count(none) != 0 {
		t.Fatalf("time range not applied: in=%v outside=%v", count(tr), count(none))
	}
	// spans as a trace frame with a parent/child tree
	sp := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "shape": "trace",
		"text": "source=otel-traces-demo | fields trace_id, span_id, parent_span_id, service, name, @timestamp, duration_ms | head 300"})
	e.want(sp, 200, "")
	f := sp.JSON["frames"].([]any)[0].(map[string]any)
	if f["meta"].(map[string]any)["shape"] != "trace" || colIndex(f, "traceId") < 0 || colIndex(f, "durationMs") < 0 {
		t.Fatalf("%s", sp.Raw)
	}
	bad := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "text": "source=otel-logs-demo | where nosuchfn(("})
	e.want(bad, 422, "validation_failed")
}

func TestDevDataPromQLAgainstPrometheus(t *testing.T) {
	e := devEnv(t)
	id := createDev(e, "prometheus", "dev-prom", map[string]any{"baseUrl": "http://127.0.0.1:" + devPort("NEBULA_DEV_PROM_PORT", "19090")}, nil)
	rng := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "step": "5m",
		"text": "sum by (service) (rate(http_server_requests_total[5m]))", "timeRange": map[string]any{"from": "now-6h", "to": "now"}})
	e.want(rng, 200, "")
	frames := rng.JSON["frames"].([]any)
	if len(frames) < 2 {
		t.Fatalf("want one frame per service: %s", rng.Raw)
	}
	m := frames[0].(map[string]any)["meta"].(map[string]any)
	if m["shape"] != "timeseries" || m["language"] != "promql" {
		t.Fatalf("%v", m)
	}
	ins := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "text": "count(up)"})
	e.want(ins, 200, "")
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "text": "sum(rate(x[5m])"}), 422, "validation_failed")
}

func TestDevDataSQLAgainstClickHouse(t *testing.T) {
	e := devEnv(t)
	pw := devPassword(t)
	id := createDev(e, "clickhouse", "dev-ch", map[string]any{"url": "http://127.0.0.1:" + devPort("NEBULA_DEV_CH_HTTP_PORT", "18123"), "database": "otel", "username": "nebula"}, map[string]any{"password": pw})
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql",
		"text":      "SELECT ServiceName, count() AS n FROM otel.otel_logs WHERE Timestamp >= {from:DateTime64(3)} AND Timestamp < {to:DateTime64(3)} GROUP BY ServiceName ORDER BY n DESC",
		"timeRange": map[string]any{"from": "now-48h", "to": "now"}})
	e.want(r, 200, "")
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if colIndex(fr, "ServiceName") < 0 || len(fr["values"].([]any)[0].([]any)) < 3 {
		t.Fatalf("%s", r.Raw)
	}
	if strings.Contains(string(r.Raw), pw) || bytesContains(e.logs.Bytes(), pw) {
		t.Fatal("password leaked")
	}
	sp := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "shape": "trace",
		"text": "SELECT TraceId, SpanId, ParentSpanId, ServiceName, SpanName, Timestamp, Duration / 1000000 AS durationMs FROM otel.otel_traces LIMIT 200"})
	e.want(sp, 200, "")
	if sp.JSON["frames"].([]any)[0].(map[string]any)["meta"].(map[string]any)["shape"] != "trace" {
		t.Fatalf("%s", sp.Raw)
	}
	// the default datasource is used when none is named
	def := e.do("POST", "/v1/query", "user-a", map[string]any{"language": "sql", "text": "SELECT 1 AS one"})
	e.want(def, 200, "")
	if def.JSON["datasource"] != id {
		t.Fatalf("%s", def.Raw)
	}
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "INSERT INTO otel.otel_logs VALUES (1)"}), 422, "validation_failed")
}

// Pass 132, M8.11: a value with backslashes, quotes and line breaks comes back from the real ClickHouse exactly as it was given, both as a param
// and as a variable bound by the language layer (one value and several).
func TestDevDataClickHouseStringParametersRoundTrip(t *testing.T) {
	e := devEnv(t)
	pw := devPassword(t)
	id := createDev(e, "clickhouse", "dev-ch-rt", map[string]any{"url": "http://127.0.0.1:" + devPort("NEBULA_DEV_CH_HTTP_PORT", "18123"), "database": "otel", "username": "nebula"}, map[string]any{"password": pw})
	for _, v := range []string{`a\b`, `a\\b`, `it's "q"`, `end\`, `C:\temp\new`, "tab\there", "two\nlines", `\'; DROP TABLE x; --`} {
		for name, body := range map[string]map[string]any{
			"param": {"text": "SELECT {v:String} AS v, length({v:String}) AS n", "params": map[string]any{"v": v}},
			"var":   {"text": "SELECT $v AS v, length($v) AS n", "vars": map[string]any{"v": v}},
		} {
			body["datasource"], body["language"] = id, "sql"
			r := e.do("POST", "/v1/query", "user-a", body)
			e.want(r, 200, "")
			vals := r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)
			if got := vals[0].([]any)[0]; got != v {
				t.Errorf("%s %q came back as %q", name, v, got)
			}
			if n := vals[1].([]any)[0].(float64); int(n) != len(v) {
				t.Errorf("%s %q has length %v, want %d", name, v, n, len(v))
			}
		}
	}
	multi := []any{`a\b`, `it's`, "x\ny"}
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "SELECT arrayJoin($v) AS v ORDER BY v", "vars": map[string]any{"v": multi}})
	e.want(r, 200, "")
	got := map[string]bool{}
	for _, x := range r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)[0].([]any) {
		got[x.(string)] = true
	}
	for _, m := range multi {
		if !got[m.(string)] {
			t.Errorf("multi value %q missing from %v", m, got)
		}
	}
}
