package all

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
	"nebula.dev/nebula/core/migrate/translate"
)

// Runs every panel query of dashboards that were imported from Grafana, OpenSearch Dashboards and Splunk exports
// against the local dev data stack (docs/DEVDATA.md). Skipped unless NEBULA_DEVDATA=1. Read only, loopback only.

func needLive(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 with the dev stack running")
	}
}

func http1(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b
}

func chPassword() string {
	if v := os.Getenv("NEBULA_DEV_CH_PASSWORD"); v != "" {
		return v
	}
	f := os.Getenv("NEBULA_DEVDATA_ENV")
	if f == "" {
		home, _ := os.UserHomeDir()
		f = home + "/.config/nebula/devdata.env"
	}
	b, _ := os.ReadFile(f)
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "NEBULA_DEV_CH_PASSWORD="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func runPanel(t *testing.T, dash, title string, q map[string]any) {
	t.Helper()
	switch {
	case q["type"] == "ppl":
		body, _ := json.Marshal(map[string]string{"query": q["query"].(string)})
		req, _ := http.NewRequest("POST", "http://127.0.0.1:19200/_plugins/_ppl", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if code, b := http1(t, req); code != 200 {
			t.Errorf("%s / %s: PPL %q: %d %.200s", dash, title, q["query"], code, b)
		}
	case q["expr"] != nil:
		req, _ := http.NewRequest("POST", "http://127.0.0.1:19090/api/v1/query", strings.NewReader(url.Values{"query": {q["expr"].(string)}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if code, b := http1(t, req); code != 200 {
			t.Errorf("%s / %s: PromQL %q: %d %.200s", dash, title, q["expr"], code, b)
		}
	case q["sql"] != nil:
		pw := chPassword()
		if pw == "" {
			t.Skip("no ClickHouse password")
		}
		sql := q["sql"].(string)
		v := url.Values{"database": {"otel"}, "readonly": {"1"}, "param_from": {"2000-01-01 00:00:00.000"}, "param_to": {"2100-01-01 00:00:00.000"}}
		req, _ := http.NewRequest("POST", "http://127.0.0.1:18123/?"+v.Encode(), strings.NewReader(sql))
		req.SetBasicAuth("nebula", pw)
		if code, b := http1(t, req); code != 200 {
			t.Errorf("%s / %s: SQL %q: %d %.200s", dash, title, sql, code, b)
		}
	default:
		t.Errorf("%s / %s: unknown query shape %v", dash, title, q)
	}
}

func TestLiveImportedPanelsRun(t *testing.T) {
	needLive(t)
	grafana := `{"uid":"live","title":"Live Grafana","panels":[
	 {"id":1,"type":"timeseries","title":"rate","datasource":{"type":"prometheus","uid":"p"},"gridPos":{"x":0,"y":0,"w":12,"h":8},"targets":[{"expr":"sum by (job) (rate(http_server_requests_total[$__rate_interval]))"}]},
	 {"id":2,"type":"stat","title":"hist","datasource":{"type":"prometheus","uid":"p"},"gridPos":{"x":12,"y":0,"w":12,"h":8},"targets":[{"instant":true,"expr":"histogram_quantile(0.95, sum by (le, service) (rate(http_server_request_duration_seconds_bucket[1h])))"}]},
	 {"id":3,"type":"table","title":"ch","datasource":{"type":"grafana-clickhouse-datasource","uid":"c"},"gridPos":{"x":0,"y":8,"w":12,"h":8},"targets":[{"rawSql":"SELECT service, count() AS n FROM logs WHERE $__timeFilter(Timestamp) GROUP BY service ORDER BY n DESC"}]},
	 {"id":4,"type":"logs","title":"os logs","datasource":{"type":"elasticsearch","uid":"o"},"gridPos":{"x":12,"y":8,"w":12,"h":8},"targets":[{"query":"severity_text:ERROR AND service:payment","metrics":[{"type":"logs"}]}]},
	 {"id":5,"type":"timeseries","title":"os agg","datasource":{"type":"elasticsearch","uid":"o"},"gridPos":{"x":0,"y":16,"w":12,"h":8},"targets":[{"query":"*","metrics":[{"type":"avg","field":"severity_number"}],"bucketAggs":[{"type":"terms","field":"service","settings":{"size":"5"}}]}]}]}`
	osd := `{"id":"ip","type":"index-pattern","attributes":{"title":"otel-logs-demo","timeFieldName":"@timestamp"},"references":[]}
{"id":"v1","type":"visualization","attributes":{"title":"by sev","visState":"{\"type\":\"line\",\"aggs\":[{\"id\":\"1\",\"enabled\":true,\"type\":\"count\",\"schema\":\"metric\",\"params\":{}},{\"id\":\"2\",\"enabled\":true,\"type\":\"date_histogram\",\"schema\":\"segment\",\"params\":{\"field\":\"@timestamp\",\"interval\":\"h\"}},{\"id\":\"3\",\"enabled\":true,\"type\":\"terms\",\"schema\":\"group\",\"params\":{\"field\":\"severity_text\",\"size\":5}}]}","kibanaSavedObjectMeta":{"searchSourceJSON":"{\"query\":{\"query\":\"service:payment or service:auth\",\"language\":\"kuery\"},\"filter\":[{\"meta\":{\"negate\":true},\"query\":{\"match_phrase\":{\"severity_text\":\"DEBUG\"}}}]}"}},"references":[{"name":"kibanaSavedObjectMeta.searchSourceJSON.index","type":"index-pattern","id":"ip"}]}
{"id":"s1","type":"search","attributes":{"title":"errs","columns":["@timestamp","service","body"],"sort":[["@timestamp","desc"]],"kibanaSavedObjectMeta":{"searchSourceJSON":"{\"query\":{\"query\":\"severity_text:ERROR\",\"language\":\"kuery\"}}"}},"references":[{"name":"kibanaSavedObjectMeta.searchSourceJSON.index","type":"index-pattern","id":"ip"}]}
{"id":"d","type":"dashboard","attributes":{"title":"Live OSD","panelsJSON":"[{\"gridData\":{\"x\":0,\"y\":0,\"w\":24,\"h\":15},\"panelRefName\":\"panel_0\"},{\"gridData\":{\"x\":24,\"y\":0,\"w\":24,\"h\":15},\"panelRefName\":\"panel_1\"}]"},"references":[{"name":"panel_0","type":"visualization","id":"v1"},{"name":"panel_1","type":"search","id":"s1"}]}
`
	splunk := `<dashboard><label>Live Splunk</label><row><panel><title>c</title><chart><search><query>index=otel-logs-demo level=ERROR earliest=-90d | timechart span=1h count by app</query></search><option name="charting.chart">line</option></chart></panel>
<panel><title>t</title><table><search><query>index=otel-logs-demo | stats count, avg(severity_number) as sev by service | sort -count</query></search></table></panel></row></dashboard>`
	cases := []struct {
		imp, name, content string
		opts               map[string]string
		sqlOnly, noSQL     bool
	}{
		{"grafana", "grafana-ch", grafana, map[string]string{"hint.index": "otel-logs-demo", "hint.table.logs": "otel.otel_logs", "hint.field.service": "ServiceName"}, true, false},
		{"grafana", "grafana", grafana, map[string]string{"hint.index": "otel-logs-demo"}, false, true},
		{"opensearch-dashboards", "osd", osd, map[string]string{"hint.index": "otel-logs-demo"}, false, false},
		{"splunk-dashboard", "splunk", splunk, map[string]string{"hint.index": "otel-logs-demo", "hint.field.level": "severity_text", "hint.field.app": "service"}, false, false},
	}
	for _, c := range cases {
		im, _ := migrate.Default.Importer(c.imp, nil)
		res, err := im.Import(context.Background(), migrate.ImportRequest{Content: []byte(c.content), Options: c.opts, Translate: translate.Default.Func()})
		if err != nil {
			t.Fatal(err)
		}
		for _, raw := range res.Dashboards {
			d := checkDocument(t, raw)
			if len(d.Migration.Skipped) > 0 {
				t.Errorf("%s: skipped %+v", c.name, d.Migration.Skipped)
			}
			if len(d.Panels) == 0 {
				t.Errorf("%s: no panels", c.name)
			}
			for _, p := range d.Panels {
				_, isSQL := p.Query["sql"]
				if (c.sqlOnly && !isSQL) || (c.noSQL && isSQL) {
					continue
				}
				runPanel(t, c.name, p.Title, p.Query)
			}
		}
		if s := dashboards.Summarize(res.Report); len(s) != 1 {
			t.Errorf("%s summary %+v", c.name, s)
		}
	}
}
