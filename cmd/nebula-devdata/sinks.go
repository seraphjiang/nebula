package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"nebula.dev/nebula/core/sampledata"
)

type endpoints struct {
	OS, Prom, CH       string
	CHUser, CHPassword string
}

var httpc = &http.Client{Timeout: 60 * time.Second}

func do(ctx context.Context, method, u string, body []byte, hdr map[string]string, user, pass string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b, nil
}

func must(code int, b []byte, err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if code/100 != 2 {
		s := string(b)
		if len(s) > 300 {
			s = s[:300]
		}
		return fmt.Errorf("%s: HTTP %d: %s", what, code, s)
	}
	return nil
}

const (
	osLogs   = "otel-logs-demo"
	osSpans  = "otel-traces-demo"
	chLogs   = "otel_logs"
	chTraces = "otel_traces"
)

// nameSet is where a dataset lands: OpenSearch index names, the ClickHouse database ("" = the connection default,
// otel) and the Prometheus job label.
type nameSet struct {
	OSLogs, OSSpans, CHDB, PromJob string
	// PromRun, when set, becomes the label drill_run on every series. A re-seed writes new series (a delete hides the old ones from queries, but the
	// head block still holds them, so the same label set at the same timestamp with another value is rejected as a duplicate sample).
	PromRun string
}

var demoNames = nameSet{OSLogs: osLogs, OSSpans: osSpans, PromJob: "demo"}

// validIndex accepts only a plain index name that ends in -demo or -drill: never empty, never a wildcard or a
// system (leading _ or .) name, so a DELETE can only ever hit a namespaced index.
func validIndex(name string) bool {
	if name == "" || strings.ContainsAny(name, "*?,/ ") || name[0] == '_' || name[0] == '.' || name[0] == '-' {
		return false
	}
	return strings.HasSuffix(name, "-demo") || strings.HasSuffix(name, "-drill")
}

// validate refuses a name set that could reach outside the demo or drill namespaces.
func (n nameSet) validate() error {
	if !validIndex(n.OSLogs) || !validIndex(n.OSSpans) {
		return fmt.Errorf("refusing index names %q, %q: they must be plain names ending in -demo or -drill", n.OSLogs, n.OSSpans)
	}
	if n.PromJob == "" {
		return fmt.Errorf("refusing an empty Prometheus job label")
	}
	if n.CHDB != "" && n.CHDB != "drill" {
		return fmt.Errorf("refusing ClickHouse database %q: only the default (demo) or drill", n.CHDB)
	}
	drillIdx := strings.HasSuffix(n.OSLogs, "-drill") || strings.HasSuffix(n.OSSpans, "-drill")
	if drillIdx != (n.CHDB == "drill") || drillIdx != (n.PromJob == "drill") {
		return fmt.Errorf("refusing a mixed name set %+v", n)
	}
	return nil
}

// qualify prefixes a ClickHouse table with the database when the name set has one.
func (n nameSet) qualify(t string) string {
	if n.CHDB == "" {
		return t
	}
	return n.CHDB + "." + t
}

func (e endpoints) seedOpenSearch(ctx context.Context, d *sampledata.Dataset, n nameSet) error {
	if err := n.validate(); err != nil {
		return err
	}
	idxLogs, idxSpans := n.OSLogs, n.OSSpans
	js := map[string]string{"Content-Type": "application/json"}
	for _, idx := range []string{idxLogs, idxSpans} {
		do(ctx, "DELETE", e.OS+"/"+idx, nil, nil, "", "")
	}
	logMap, spanMap := sampledata.OSLogMapping(""), sampledata.OSSpanMapping("")
	for idx, m := range map[string]string{idxLogs: logMap, idxSpans: spanMap} {
		c, b, err := do(ctx, "PUT", e.OS+"/"+idx, []byte(m), js, "", "")
		if err := must(c, b, err, "create index "+idx); err != nil {
			return err
		}
	}
	bulk := func(idx string, n int, doc func(i int) (string, any)) error {
		for off := 0; off < n; off += 2000 {
			var buf bytes.Buffer
			for i := off; i < n && i < off+2000; i++ {
				id, v := doc(i)
				fmt.Fprintf(&buf, `{"index":{"_index":%q,"_id":%q}}`+"\n", idx, id)
				j, _ := json.Marshal(v)
				buf.Write(j)
				buf.WriteByte('\n')
			}
			c, b, err := do(ctx, "POST", e.OS+"/_bulk?refresh=true", buf.Bytes(), map[string]string{"Content-Type": "application/x-ndjson"}, "", "")
			if err := must(c, b, err, "bulk "+idx); err != nil {
				return err
			}
			if bytes.Contains(b, []byte(`"errors":true`)) {
				return fmt.Errorf("bulk %s reported item errors: %.300s", idx, b)
			}
		}
		return nil
	}
	if err := bulk(idxLogs, len(d.Logs), func(i int) (string, any) {
		return fmt.Sprintf("log-%06d", i), sampledata.OSLogDoc(d.Logs[i], false)
	}); err != nil {
		return err
	}
	return bulk(idxSpans, len(d.Spans), func(i int) (string, any) {
		return d.Spans[i].SpanID, sampledata.OSSpanDoc(d.Spans[i], false)
	})
}

func (e endpoints) ch(ctx context.Context, sql string, body []byte, params url.Values) error {
	q := url.Values{"database": {"otel"}}
	if body != nil {
		q.Set("query", sql)
		q.Set("date_time_input_format", "best_effort")
	}
	for k, v := range params {
		q[k] = v
	}
	u := e.CH + "/?" + q.Encode()
	if body == nil {
		body = []byte(sql)
	}
	c, b, err := do(ctx, "POST", u, body, nil, e.CHUser, e.CHPassword)
	return must(c, b, err, "clickhouse")
}

// chSetup returns the statements that create (and empty) the tables of a name set. Every statement names the
// set's own database, so a namespaced seed can never truncate the demo tables.
func chSetup(n nameSet) ([]string, error) {
	if err := n.validate(); err != nil {
		return nil, err
	}
	var out []string
	if n.CHDB != "" {
		out = append(out, "CREATE DATABASE IF NOT EXISTS "+n.CHDB)
	}
	for _, t := range sampledata.CHTables {
		out = append(out, sampledata.CHCreate(t, n.qualify(t), ""))
	}
	for _, t := range sampledata.CHTables {
		out = append(out, "TRUNCATE TABLE "+n.qualify(t))
	}
	return out, nil
}

const chTS = sampledata.CHTime

func (e endpoints) seedClickHouse(ctx context.Context, d *sampledata.Dataset, n nameSet) error {
	setup, err := chSetup(n)
	if err != nil {
		return err
	}
	for _, st := range setup {
		if err := e.ch(ctx, st, nil, nil); err != nil {
			return err
		}
	}
	insert := func(table string, rows []map[string]any) error {
		for off := 0; off < len(rows); off += 5000 {
			var buf bytes.Buffer
			enc := json.NewEncoder(&buf)
			for _, r := range rows[off:min(off+5000, len(rows))] {
				enc.Encode(r)
			}
			if err := e.ch(ctx, "INSERT INTO "+n.qualify(table)+" FORMAT JSONEachRow", buf.Bytes(), nil); err != nil {
				return err
			}
		}
		return nil
	}
	var logs, spans []map[string]any
	for _, l := range d.Logs {
		logs = append(logs, sampledata.CHLogRow(l))
	}
	if err := insert(chLogs, logs); err != nil {
		return err
	}
	for _, sp := range d.Spans {
		spans = append(spans, sampledata.CHSpanRow(sp))
	}
	if err := insert(chTraces, spans); err != nil {
		return err
	}
	byTable := map[string][]map[string]any{}
	for _, m := range d.Metrics {
		if m.Infra {
			continue
		}
		t, rows := sampledata.CHMetricRows(m)
		byTable[t] = append(byTable[t], rows...)
	}
	for t, r := range byTable {
		if err := insert(t, r); err != nil {
			return err
		}
	}
	return nil
}

func (e endpoints) seedPrometheus(ctx context.Context, d *sampledata.Dataset, n nameSet) error {
	if err := n.validate(); err != nil {
		return err
	}
	var extra [][2]string
	if n.PromRun != "" {
		extra = append(extra, [2]string{"drill_run", n.PromRun})
	}
	series := sampledata.PromSeriesOf(d.Metrics, n.PromJob, "", extra...)
	for off := 0; off < len(series); off += 40 {
		raw := sampledata.EncodeWriteRequest(series[off:min(off+40, len(series))])
		c, b, err := do(ctx, "POST", e.Prom+"/api/v1/write", sampledata.SnappyLiteral(raw), map[string]string{
			"Content-Type": "application/x-protobuf", "Content-Encoding": "snappy", "X-Prometheus-Remote-Write-Version": "0.1.0"}, "", "")
		if err := must(c, b, err, "prometheus remote write"); err != nil {
			return err
		}
	}
	return nil
}

// ---- status ----

func (e endpoints) osCount(ctx context.Context, idx string) (int64, error) {
	c, b, err := do(ctx, "GET", e.OS+"/"+idx+"/_count", nil, nil, "", "")
	if err := must(c, b, err, "count "+idx); err != nil {
		return 0, err
	}
	var r struct{ Count int64 }
	json.Unmarshal(b, &r)
	return r.Count, nil
}

func (e endpoints) promInstant(ctx context.Context, expr string) (string, error) {
	c, b, err := do(ctx, "GET", e.Prom+"/api/v1/query?query="+url.QueryEscape(expr), nil, nil, "", "")
	if err := must(c, b, err, "promql"); err != nil {
		return "", err
	}
	var r struct {
		Data struct{ Result []struct{ Value [2]any } }
	}
	json.Unmarshal(b, &r)
	if len(r.Data.Result) == 0 {
		return "", nil
	}
	return fmt.Sprint(r.Data.Result[0].Value[1]), nil
}

func (e endpoints) chScalar(ctx context.Context, sql string) (string, error) {
	q := url.Values{"database": {"otel"}}
	c, b, err := do(ctx, "POST", e.CH+"/?"+q.Encode(), []byte(sql), nil, e.CHUser, e.CHPassword)
	if err := must(c, b, err, "clickhouse"); err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
