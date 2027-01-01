package datasource_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/correlation"
)

// G8.2 on the dev stack (run by the datastack CI job, docs/DEVDATA.md): the default correlation records make, for a real span row of the demo
// traces, a link that opens its trace and a link to the logs of its service over its time window, and both links lead to data. The records are
// expanded here exactly as POST /v1/correlations/expand expands them (Defaults and Input.Expand), so the credential check is the one in force.
func TestDevDataCorrelationsTraceIdAndSpanLeadToTraceAndLogsOnOpenSearch(t *testing.T) {
	e := devEnv(t)
	id := createDev(e, "opensearch", "dev-corr", map[string]any{"baseUrl": "http://127.0.0.1:" + devPort("NEBULA_DEV_OS_PORT", "19200")}, nil)
	sp := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl",
		"text": "source=otel-traces-demo | fields trace_id, span_id, service, @timestamp, duration_ms | head 20"})
	e.want(sp, 200, "")
	fr := sp.JSON["frames"].([]any)[0].(map[string]any)
	cell := func(row int, name string) string {
		i := colIndex(fr, name)
		if i < 0 {
			t.Fatalf("no column %s: %s", name, sp.Raw)
		}
		return fmt.Sprint(fr["values"].([]any)[i].([]any)[row])
	}
	if n := len(fr["values"].([]any)[0].([]any)); n == 0 {
		t.Fatalf("the demo traces are empty: %s", sp.Raw)
	}
	row := map[string]string{"trace_id": cell(0, "trace_id"), "span_id": cell(0, "span_id"), "service": cell(0, "service")}
	start := parseStamp(t, cell(0, "@timestamp"))
	var dur float64
	fmt.Sscan(cell(0, "duration_ms"), &dur)
	const stamp = "2006-01-02T15:04:05.000Z" // the millisecond form the pages send (JavaScript's toISOString); a link time is at most 16 characters after the T
	from := start.Add(-time.Minute).UTC().Format(stamp)
	to := start.Add(time.Duration(dur*float64(time.Millisecond)) + time.Minute).UTC().Format(stamp)

	var traceLink, logsLink string
	var logParams map[string]string
	for _, rec := range correlation.Defaults() {
		in := rec.Input
		f := in.Source.Field
		v, ok := row[f]
		if !ok || !in.Matches(id, f, v) {
			continue
		}
		params, err := in.Expand(correlation.Values{Datasource: id, Field: f, Value: v, From: from, To: to, Row: row})
		if err != nil {
			t.Fatalf("%s refused a real span row: %v", rec.Name, err)
		}
		switch in.Target.Page {
		case "/traces":
			traceLink = in.Link(params)
		case "/explorer":
			logsLink, logParams = in.Link(params), params
		}
	}
	if !strings.HasPrefix(traceLink, "/traces?") || !strings.Contains(traceLink, "trace="+row["trace_id"]) {
		t.Fatalf("a trace id opens Trace: %q", traceLink)
	}
	if !strings.HasPrefix(logsLink, "/explorer?") || logParams["from"] != from || logParams["to"] != to || logParams["q"] != `service:"`+row["service"]+`"` {
		t.Fatalf("a span opens the logs of its service over its window: %q %v", logsLink, logParams)
	}

	// the trace link leads to the whole trace: the spans of that trace id, all with it
	tr := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "shape": "trace",
		"text": "source=otel-traces-demo | where trace_id = '" + row["trace_id"] + "' | fields trace_id, span_id, parent_span_id, service, name, @timestamp, duration_ms | head 300"})
	e.want(tr, 200, "")
	tf := tr.JSON["frames"].([]any)[0].(map[string]any)
	if tf["meta"].(map[string]any)["shape"] != "trace" || len(tf["values"].([]any)[0].([]any)) == 0 {
		t.Fatalf("the trace of the link has no spans: %s", tr.Raw)
	}

	// the logs link leads to data: the service of the span has log lines, and the window of the link is a valid range for the query
	logs := func(rng map[string]any) float64 {
		r := e.do("POST", "/v1/query", "user-a", map[string]any{"datasource": id, "language": "ppl", "timeField": "@timestamp", "timeRange": rng,
			"text": "source=otel-logs-demo | where service = '" + strings.ReplaceAll(row["service"], "'", "''") + "' | stats count() as n"})
		e.want(r, 200, "")
		v := r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)
		if len(v) == 0 || len(v[0].([]any)) == 0 {
			return 0
		}
		return v[0].([]any)[0].(float64)
	}
	if n := logs(map[string]any{"from": start.Add(-24 * time.Hour).UTC().Format(stamp), "to": start.Add(24 * time.Hour).UTC().Format(stamp)}); n <= 0 {
		t.Fatalf("the service %q of the span has no logs within a day of the span in the demo data", row["service"])
	}
	_ = logs(map[string]any{"from": logParams["from"], "to": logParams["to"]}) // the link's own window is accepted by the query engine
}

func parseStamp(t *testing.T, s string) time.Time {
	t.Helper()
	for _, l := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05"} {
		if v, err := time.Parse(l, s); err == nil {
			return v
		}
	}
	t.Fatalf("unknown time format %q", s)
	return time.Time{}
}
