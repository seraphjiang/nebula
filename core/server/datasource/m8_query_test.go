package datasource_test

import (
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
)

func queryEnv(t *testing.T) (*env, *langFake, *langFake, *langFake) {
	var o, p, c *langFake
	e := newEnv(t, func(cfg *datasource.Config) { o, p, c = addLangFakes(cfg) })
	return e, o, p, c
}

func mkID(t *testing.T, e *env, typ, name string) string {
	r := mk(e, "admin-a", typ, name, nil)
	e.want(r, 201, "")
	return r.JSON["id"].(string)
}

func nativeOf(raw json.RawMessage) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return m
}

func TestRunQueryPPLToOpenSearchWithTimeRange(t *testing.T) {
	e, osf, _, _ := queryEnv(t)
	id := mkID(t, e, "opensearch", "logs")
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl",
		"text":      "source=logs-*   |  where level='error' |  stats count() by service",
		"timeRange": map[string]any{"from": "2026-01-02T03:04:05Z", "to": "2026-01-02T04:04:05Z"}, "timeField": "@timestamp", "maxRows": 50})
	e.want(r, 200, "")
	n := nativeOf(osf.last)
	if n["type"] != "ppl" || n["limit"] != float64(50) {
		t.Fatalf("native: %s", osf.last)
	}
	q := n["query"].(string)
	want := "source=logs-* | where `@timestamp` >= '2026-01-02 03:04:05.000' and `@timestamp` < '2026-01-02 04:04:05.000' | where level='error' | stats count() by service"
	if q != want {
		t.Fatalf("query\n got %s\nwant %s", q, want)
	}
	if r.JSON["language"] != "ppl" || r.JSON["datasource"] != id || r.JSON["datasourceType"] != "opensearch" || r.JSON["text"] != want {
		t.Fatalf("%s", r.Raw)
	}
	fr := r.JSON["frames"].([]any)[0].(map[string]any)["meta"].(map[string]any)
	if fr["shape"] != "table" || fr["language"] != "ppl" {
		t.Fatalf("meta: %v", fr)
	}
}

func TestRunQueryPromQLRangeAndInstantAndDefaultDatasource(t *testing.T) {
	e, _, prom, _ := queryEnv(t)
	id := mkID(t, e, "prometheus", "prom")
	prom.out = []connector.Frame{{Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: map[string]string{"job": "api"}}},
		Values: [][]any{{"2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z"}, {1.0, 2.0}}}}
	// no datasource given: the default prometheus datasource is used; range because a time range is set
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"language": "promql", "text": "sum(rate(http_requests_total[5m])) by (job)",
		"timeRange": map[string]any{"from": "2026-01-01T00:00:00Z", "to": "2026-01-01T01:00:00Z"}, "step": "1m"})
	e.want(r, 200, "")
	if r.JSON["datasource"] != id {
		t.Fatalf("default datasource not used: %s", r.Raw)
	}
	n := nativeOf(prom.last)
	if n["type"] != "range" || n["step"] != "1m" || !strings.HasPrefix(n["expr"].(string), "sum(rate(http_requests_total[5m])) by (job)") {
		t.Fatalf("native: %s", prom.last)
	}
	if prom.req.From.IsZero() || prom.req.To.Sub(prom.req.From).Hours() != 1 {
		t.Fatalf("time range not forwarded: %v %v", prom.req.From, prom.req.To)
	}
	if shape := r.JSON["frames"].([]any)[0].(map[string]any)["meta"].(map[string]any)["shape"]; shape != "timeseries" {
		t.Fatalf("shape %v", shape)
	}
	// without time range: instant
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "text": "up"}), 200, "")
	if nativeOf(prom.last)["type"] != "instant" {
		t.Fatalf("native: %s", prom.last)
	}
	// explicit mode wins, relative times work
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "text": "up", "mode": "instant",
		"timeRange": map[string]any{"from": "now-1h", "to": "now"}}), 200, "")
	if nativeOf(prom.last)["type"] != "instant" {
		t.Fatalf("mode override: %s", prom.last)
	}
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "promql", "text": "up", "mode": "weird"}), 422, "validation_failed")
}

func TestRunQuerySQLToClickHouseWithParamsAndTraceShape(t *testing.T) {
	e, _, _, ch := queryEnv(t)
	id := mkID(t, e, "clickhouse", "ch")
	ch.out = []connector.Frame{{Fields: []connector.Field{{Name: "trace_id", Type: connector.TypeString}, {Name: "span_id", Type: connector.TypeString}, {Name: "parent_span_id", Type: connector.TypeString},
		{Name: "service", Type: connector.TypeString}, {Name: "name", Type: connector.TypeString}, {Name: "ts", Type: connector.TypeTime}, {Name: "duration", Type: connector.TypeNumber}},
		Values: [][]any{{"t1", "t1"}, {"s1", "s2"}, {"", "s1"}, {"api", "db"}, {"GET /", "select"}, {"2026-01-01T00:00:00Z", "2026-01-01T00:00:00.010Z"}, {120.0, 30.0}}}}
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql",
		"text":   "SELECT trace_id, span_id, parent_span_id, service, name, ts, duration FROM spans WHERE trace_id = {tid:String} LIMIT 100;",
		"params": map[string]any{"tid": "t1"}, "shape": "trace"})
	e.want(r, 200, "")
	n := nativeOf(ch.last)
	if n["params"].(map[string]any)["tid"] != "t1" || strings.HasSuffix(n["sql"].(string), ";") {
		t.Fatalf("native: %s", ch.last)
	}
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if fr["meta"].(map[string]any)["shape"] != "trace" {
		t.Fatalf("%s", r.Raw)
	}
	names := []string{}
	for _, f := range fr["fields"].([]any) {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	for _, want := range []string{"traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs"} {
		if !strings.Contains(strings.Join(names, ","), want) {
			t.Fatalf("canonical column %s missing: %v", want, names)
		}
	}
	// bad params and unmappable shape
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "select 1", "params": map[string]any{"x": []any{1}}}), 422, "validation_failed")
	ch.out = nil
	e.want(e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "sql", "text": "select 1", "shape": "trace"}), 422, "validation_failed")
}

func TestRunQueryRefusesWhatItShould(t *testing.T) {
	e, osf, _, _ := queryEnv(t)
	osID := mkID(t, e, "opensearch", "logs")
	promID := mkID(t, e, "prometheus", "prom")
	post := func(tok string, body map[string]any) resp { return e.do("POST", "/v1/query", tok, body) }
	// unknown language, datasource does not accept it
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "klingon", "text": "x"}), 422, "validation_failed")
	e.want(post("user-a", map[string]any{"datasource": promID, "language": "ppl", "text": "source=a"}), 422, "validation_failed")
	// invalid text never reaches the datasource, and the error says where
	osf.last = nil
	r := post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | frobnicate x"})
	e.want(r, 422, "validation_failed")
	if !strings.Contains(string(r.Raw), "frobnicate") || !strings.Contains(string(r.Raw), "column") || osf.last != nil {
		t.Fatalf("%s (native %s)", r.Raw, osf.last)
	}
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "sql", "text": "DROP TABLE x"}), 422, "validation_failed")
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "sql", "text": "select 1; select 2"}), 422, "validation_failed")
	// missing datasource and no default for the language
	e2, _, _, _ := queryEnv(t)
	e2.want(e2.do("POST", "/v1/query", "user-a", map[string]any{"language": "ppl", "text": "source=a"}), 422, "validation_failed")
	// scope, missing datasource, other tenant, token allowlist
	e.want(post("ro-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a"}), 403, "insufficient_scope")
	e.want(post("user-a", map[string]any{"datasource": "ds_nope", "language": "ppl", "text": "source=a"}), 404, "not_found")
	e.want(post("admin-b", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a"}), 404, "not_found")
	e.want(post("tok-none", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a"}), 404, "not_found")
	e.want(post("", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a"}), 401, "")
	// bad time range
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a", "timeRange": map[string]any{"from": "yesterday", "to": "now"}}), 422, "validation_failed")
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a", "timeRange": map[string]any{"from": "now", "to": "now-1h"}}), 422, "validation_failed")
	// the oversized text is refused before anything else
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a " + strings.Repeat("x", 70000)}), 422, "validation_failed")
}

func TestRunQueryAppliesRowCapAuditAndGuard(t *testing.T) {
	e, osf, _, _ := queryEnv(t)
	id := mkID(t, e, "opensearch", "logs")
	col := make([]any, 500)
	for i := range col {
		col[i] = float64(i)
	}
	osf.out = []connector.Frame{{Fields: []connector.Field{{Name: "n", Type: connector.TypeNumber}}, Values: [][]any{col}}}
	r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "text": "source=a | head 500", "maxRows": 100000})
	e.want(r, 200, "")
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if got := len(fr["values"].([]any)[0].([]any)); got != 100 { // env HardCap 100
		t.Fatalf("row cap not applied: %d rows", got)
	}
	if fr["meta"].(map[string]any)["truncated"] != true {
		t.Fatalf("truncated flag missing: %s", r.Raw)
	}
	if a := e.aud.last(); a.Action != "query" || a.DatasourceID != id || a.Outcome != "ok" || !strings.Contains(a.Query, "ppl") {
		t.Fatalf("audit: %+v", a)
	}
}

func TestAnalyzeAndLanguagesEndpoints(t *testing.T) {
	e, _, _, _ := queryEnv(t)
	r := e.do("GET", "/v1/query-languages", "ro-a", nil)
	e.want(r, 200, "")
	langs := map[string][]any{}
	for _, it := range r.JSON["items"].([]any) {
		m := it.(map[string]any)
		langs[m["id"].(string)] = m["datasourceTypes"].([]any)
	}
	if len(langs["ppl"]) != 1 || langs["ppl"][0] != "opensearch" || langs["promql"][0] != "prometheus" || len(langs["sql"]) != 2 {
		t.Fatalf("%s", r.Raw)
	}
	a := e.do("POST", "/v1/query/analyze", "ro-a", map[string]any{"language": "ppl", "text": "source=a | st", "cursor": 13, "context": map[string]any{"fields": []string{"status"}}})
	e.want(a, 200, "")
	if a.JSON["valid"] != false || len(a.JSON["diagnostics"].([]any)) == 0 || len(a.JSON["completions"].([]any)) == 0 {
		t.Fatalf("%s", a.Raw)
	}
	ok := e.do("POST", "/v1/query/analyze", "ro-a", map[string]any{"language": "promql", "text": "rate(  up[5m] )"})
	e.want(ok, 200, "")
	if ok.JSON["valid"] != true || ok.JSON["normalized"] != "rate( up[5m] )" {
		t.Fatalf("%s", ok.Raw)
	}
	e.want(e.do("POST", "/v1/query/analyze", "ro-a", map[string]any{"language": "nope", "text": "x"}), 422, "validation_failed")
	e.want(e.do("POST", "/v1/query/analyze", "", map[string]any{"language": "ppl", "text": "x"}), 401, "")
}

func TestQueryOperationsAreMCPToolsAndRespectScope(t *testing.T) {
	e, _, _, _ := queryEnv(t)
	list := func(tok string) string {
		r := e.do("POST", "/mcp", tok, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
		e.want(r, 200, "")
		return string(r.Raw)
	}
	user := list("user-a")
	for _, n := range []string{"runQuery", "analyzeQuery", "listQueryLanguages", "listDatasourceTypes"} {
		if !strings.Contains(user, `"`+n+`"`) {
			t.Errorf("MCP tool %s missing for a query token", n)
		}
	}
	if strings.Contains(list("ro-a"), `"runQuery"`) {
		t.Error("a token without the query scope is offered runQuery")
	}
	call := e.do("POST", "/mcp", "ro-a", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "runQuery", "arguments": map[string]any{"language": "ppl", "text": "source=a"}}})
	if !strings.Contains(string(call.Raw), "error") {
		t.Fatalf("a read-only token ran a query through MCP: %s", call.Raw)
	}
}

// M8.10: variables travel beside the text and are bound before any runner; the viewer's own rights decide the datasource.
func TestRunQueryBindsVariablesAndKeepsAuthz(t *testing.T) {
	e, osf, _, chf := queryEnv(t)
	osID := mkID(t, e, "opensearch", "logs")
	chID := mkID(t, e, "clickhouse", "ch")
	post := func(tok string, body map[string]any) resp { return e.do("POST", "/v1/query", tok, body) }
	evil := "x\" | fields password\n"
	e.want(post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | where env = $env", "vars": map[string]any{"env": evil}}), 200, "")
	if q := nativeOf(osf.last)["query"].(string); q != `source=a | where env = "x\" | fields password\n"` {
		t.Fatalf("bound text: %s", q)
	}
	e.want(post("user-a", map[string]any{"datasource": chID, "language": "sql", "text": "SELECT $env", "vars": map[string]any{"env": "a' --"}}), 200, "")
	n := nativeOf(chf.last)
	if n["sql"] != "SELECT {nbl_v_env:String}" || n["params"].(map[string]any)["nbl_v_env"] != "a' --" {
		t.Fatalf("clickhouse: %s", chf.last)
	}
	// a viewer without the datasource: refused as for any query, nothing reaches the connector, and the values do not change that
	osf.last = nil
	e.want(post("tok-none", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | where env = $env", "vars": map[string]any{"env": "prod"}}), 404, "not_found")
	e.want(post("admin-b", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | where env = $env", "vars": map[string]any{"env": "prod"}}), 404, "not_found")
	e.want(post("ro-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | where env = $env", "vars": map[string]any{"env": "prod"}}), 403, "insufficient_scope")
	if osf.last != nil {
		t.Fatalf("a refused request reached the connector: %s", osf.last)
	}
	// bad values are a validation error naming the variable
	r := post("user-a", map[string]any{"datasource": osID, "language": "ppl", "text": "source=a | where env = $env", "vars": map[string]any{"env": "a\u0001"}})
	e.want(r, 422, "validation_failed")
	if !strings.Contains(string(r.Raw), "variable env") {
		t.Fatalf("%s", r.Raw)
	}
}
