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

func (e endpoints) seedOpenSearch(ctx context.Context, d *Dataset) error {
	js := map[string]string{"Content-Type": "application/json"}
	for _, idx := range []string{osLogs, osSpans} {
		do(ctx, "DELETE", e.OS+"/"+idx, nil, nil, "", "")
	}
	kw := `{"type":"keyword"}`
	logMap := `{"mappings":{"properties":{"@timestamp":{"type":"date"},"service":` + kw + `,"severity_text":` + kw + `,"severity_number":{"type":"integer"},"body":{"type":"text"},"trace_id":` + kw + `,"span_id":` + kw + `,"host":` + kw + `,"attributes":{"properties":{"http_route":` + kw + `,"http_status":{"type":"integer"}}}}}}`
	spanMap := `{"mappings":{"properties":{"@timestamp":{"type":"date"},"end_time":{"type":"date"},"trace_id":` + kw + `,"span_id":` + kw + `,"parent_span_id":` + kw + `,"name":` + kw + `,"service":` + kw + `,"kind":` + kw + `,"status_code":` + kw + `,"duration_ms":{"type":"double"},"attributes":{"properties":{"http_method":` + kw + `,"http_route":` + kw + `,"http_status":{"type":"integer"}}}}}}`
	for idx, m := range map[string]string{osLogs: logMap, osSpans: spanMap} {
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
	if err := bulk(osLogs, len(d.Logs), func(i int) (string, any) {
		l := d.Logs[i]
		doc := map[string]any{"@timestamp": l.Time.Format(time.RFC3339Nano), "service": l.Service, "severity_text": l.Level, "severity_number": l.Num, "body": l.Body, "host": l.Host}
		if l.TraceID != "" {
			doc["trace_id"], doc["span_id"] = l.TraceID, l.SpanID
			doc["attributes"] = map[string]any{"http_route": l.Route, "http_status": l.HTTPStatus}
		}
		return fmt.Sprintf("log-%06d", i), doc
	}); err != nil {
		return err
	}
	return bulk(osSpans, len(d.Spans), func(i int) (string, any) {
		s := d.Spans[i]
		doc := map[string]any{"@timestamp": s.Start.Format(time.RFC3339Nano), "end_time": s.Start.Add(s.Dur).Format(time.RFC3339Nano), "trace_id": s.TraceID, "span_id": s.SpanID,
			"parent_span_id": s.ParentID, "name": s.Name, "service": s.Service, "kind": s.Kind, "status_code": statusCode(s), "duration_ms": float64(s.Dur) / float64(time.Millisecond),
			"attributes": map[string]any{"http_method": s.Method, "http_route": s.Route, "http_status": s.HTTPStatus}}
		return s.SpanID, doc
	})
}

func statusCode(s Span) string {
	if s.Error {
		return "ERROR"
	}
	return "OK"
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

var chDDL = []string{
	`CREATE TABLE IF NOT EXISTS otel_logs (
  Timestamp DateTime64(3, 'UTC'), TraceId String, SpanId String, SeverityText LowCardinality(String), SeverityNumber UInt8,
  ServiceName LowCardinality(String), Body String, ResourceAttributes Map(LowCardinality(String), String), LogAttributes Map(LowCardinality(String), String))
  ENGINE = MergeTree PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, SeverityText, Timestamp)`,
	`CREATE TABLE IF NOT EXISTS otel_traces (
  Timestamp DateTime64(9, 'UTC'), TraceId String, SpanId String, ParentSpanId String, SpanName LowCardinality(String), SpanKind LowCardinality(String),
  ServiceName LowCardinality(String), Duration UInt64, StatusCode LowCardinality(String), SpanAttributes Map(LowCardinality(String), String))
  ENGINE = MergeTree PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, SpanName, toUnixTimestamp(Timestamp), TraceId)`,
	`CREATE TABLE IF NOT EXISTS otel_metrics_gauge (
  TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String), Value Float64)
  ENGINE = MergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix)`,
	`CREATE TABLE IF NOT EXISTS otel_metrics_sum (
  TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String), Value Float64, IsMonotonic Bool)
  ENGINE = MergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix)`,
	`CREATE TABLE IF NOT EXISTS otel_metrics_histogram (
  TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String),
  Count UInt64, Sum Float64, BucketCounts Array(UInt64), ExplicitBounds Array(Float64))
  ENGINE = MergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix)`,
}

const chTS = "2006-01-02 15:04:05.000"

func (e endpoints) seedClickHouse(ctx context.Context, d *Dataset) error {
	for _, q := range chDDL {
		if err := e.ch(ctx, q, nil, nil); err != nil {
			return err
		}
	}
	for _, t := range []string{"otel_logs", "otel_traces", "otel_metrics_gauge", "otel_metrics_sum", "otel_metrics_histogram"} {
		if err := e.ch(ctx, "TRUNCATE TABLE "+t, nil, nil); err != nil {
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
			if err := e.ch(ctx, "INSERT INTO "+table+" FORMAT JSONEachRow", buf.Bytes(), nil); err != nil {
				return err
			}
		}
		return nil
	}
	var logs []map[string]any
	for _, l := range d.Logs {
		logs = append(logs, map[string]any{"Timestamp": l.Time.Format(chTS), "TraceId": l.TraceID, "SpanId": l.SpanID, "SeverityText": l.Level, "SeverityNumber": l.Num, "ServiceName": l.Service, "Body": l.Body,
			"ResourceAttributes": map[string]string{"host.name": l.Host, "service.name": l.Service},
			"LogAttributes":      map[string]string{"http.route": l.Route, "http.status_code": fmt.Sprint(l.HTTPStatus)}})
	}
	if err := insert(chLogs, logs); err != nil {
		return err
	}
	var spans []map[string]any
	for _, s := range d.Spans {
		spans = append(spans, map[string]any{"Timestamp": s.Start.Format("2006-01-02 15:04:05.000000000"), "TraceId": s.TraceID, "SpanId": s.SpanID, "ParentSpanId": s.ParentID, "SpanName": s.Name,
			"SpanKind": s.Kind, "ServiceName": s.Service, "Duration": uint64(s.Dur), "StatusCode": statusCode(s),
			"SpanAttributes": map[string]string{"http.method": s.Method, "http.route": s.Route, "http.status_code": fmt.Sprint(s.HTTPStatus)}})
	}
	if err := insert(chTraces, spans); err != nil {
		return err
	}
	var gauge, sum, hist []map[string]any
	for _, m := range d.Metrics {
		for i, t := range m.TS {
			if i%2 != 0 { // one sample per minute in ClickHouse
				continue
			}
			row := map[string]any{"TimeUnix": time.UnixMilli(t).UTC().Format(chTS), "MetricName": m.Name, "ServiceName": m.Labels["service"], "Attributes": m.Labels}
			switch m.Kind {
			case "gauge":
				row["Value"] = m.Vals[i]
				gauge = append(gauge, row)
			case "counter":
				row["Value"], row["IsMonotonic"] = m.Vals[i], true
				sum = append(sum, row)
			case "histogram":
				row["Count"], row["Sum"], row["ExplicitBounds"] = uint64(m.Count[i]), m.Sum[i], m.Bounds
				bc := make([]uint64, len(m.Buckets[i]))
				var prev float64
				for j, c := range m.Buckets[i] { // OTel bucket counts are per bucket, not cumulative
					bc[j] = uint64(c - prev)
					prev = c
				}
				row["BucketCounts"] = bc
				hist = append(hist, row)
			}
		}
	}
	for t, r := range map[string][]map[string]any{"otel_metrics_gauge": gauge, "otel_metrics_sum": sum, "otel_metrics_histogram": hist} {
		if err := insert(t, r); err != nil {
			return err
		}
	}
	return nil
}

func (e endpoints) seedPrometheus(ctx context.Context, d *Dataset) error {
	series := promSeriesOf(d.Metrics)
	for off := 0; off < len(series); off += 40 {
		raw := encodeWriteRequest(series[off:min(off+40, len(series))])
		c, b, err := do(ctx, "POST", e.Prom+"/api/v1/write", snappyLiteral(raw), map[string]string{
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
