// Package clickhouse is the migration sink that writes OTel logs, traces and metrics into ClickHouse tables in the
// layout of the OpenTelemetry ClickHouse exporter (docs/MIGRATION.md, section 4.1). It imports only core/migrate.
package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/migrate"
)

// ID is the sink type id.
const ID = "clickhouse"

// retryBase is the first backoff delay (tests lower it).
var retryBase = 200 * time.Millisecond

const maxAttempts = 5

var ident = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Type is the registry entry.
func Type(owner string) migrate.SinkType {
	return migrate.SinkType{
		Descriptor: migrate.Descriptor{ID: ID, Label: "ClickHouse (OTel exporter schema)", Owner: owner,
			Signals: []migrate.Signal{migrate.Logs, migrate.Traces, migrate.Metrics},
			ConfigSchema: json.RawMessage(`{"type":"object","required":["url"],"additionalProperties":false,"properties":{
 "url":{"type":"string","description":"HTTP endpoint, for example http://host:8123"},
 "database":{"type":"string","default":"default"},
 "username":{"type":"string"},
 "createTables":{"type":"boolean","default":true},
 "tables":{"type":"object","additionalProperties":{"type":"string"},"description":"table names by key: logs, traces, gauge, sum, histogram"}}}`),
			CredentialSchema: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"password":{"type":"string"}}}`)},
		New: New,
	}
}

type sink struct {
	http     *http.Client
	base     string
	db       string
	user     string
	pass     string
	create   bool
	tables   map[string]string
	hasRID   map[string]bool
	mu       sync.Mutex
	detected bool
}

// New builds the sink.
func New(_ context.Context, p migrate.Params) (migrate.Sink, error) {
	s := &sink{http: p.HTTP, db: "default", create: true, hasRID: map[string]bool{},
		tables: map[string]string{"logs": "otel_logs", "traces": "otel_traces", "gauge": "otel_metrics_gauge", "sum": "otel_metrics_sum", "histogram": "otel_metrics_histogram"}}
	u, _ := p.Config["url"].(string)
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return nil, fmt.Errorf("config.url must be an http or https URL")
	}
	s.base = strings.TrimRight(u, "/")
	if d, ok := p.Config["database"].(string); ok && d != "" {
		s.db = d
	}
	s.user, _ = p.Config["username"].(string)
	s.pass, _ = p.Secret("password")
	if c, ok := p.Config["createTables"].(bool); ok {
		s.create = c
	}
	if m, ok := p.Config["tables"].(map[string]any); ok {
		for k, v := range m {
			if _, known := s.tables[k]; !known {
				return nil, fmt.Errorf("config.tables.%s is not one of logs, traces, gauge, sum, histogram", k)
			}
			s.tables[k], _ = v.(string)
		}
	}
	if !ident.MatchString(s.db) {
		return nil, fmt.Errorf("config.database %q is not a valid identifier", s.db)
	}
	for k, t := range s.tables {
		if !ident.MatchString(t) {
			return nil, fmt.Errorf("config.tables.%s %q is not a valid identifier", k, t)
		}
	}
	return s, nil
}

func (s *sink) Close() error { return nil }

type permanent struct{ error }

// do sends one statement, retrying transient failures (network, 429, 5xx) with exponential backoff and jitter.
func (s *sink) do(ctx context.Context, q string, body []byte, settings url.Values) ([]byte, error) {
	var last error
	for a := 0; a < maxAttempts; a++ {
		if a > 0 {
			d := retryBase << (a - 1)
			d += time.Duration(rand.Int64N(int64(d)/4 + 1))
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		out, err := s.once(ctx, q, body, settings)
		if err == nil {
			return out, nil
		}
		var pe permanent
		if errors.As(err, &pe) || ctx.Err() != nil {
			return nil, err
		}
		last = err
	}
	return nil, fmt.Errorf("giving up after %d attempts: %w", maxAttempts, last)
}

func (s *sink) once(ctx context.Context, q string, body []byte, settings url.Values) ([]byte, error) {
	v := url.Values{"database": {s.db}}
	for k, x := range settings {
		v[k] = x
	}
	var rd io.Reader
	if body != nil { // statement in the URL, data in the body
		v.Set("query", q)
		rd = bytes.NewReader(body)
	} else {
		rd = strings.NewReader(q)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+"/?"+v.Encode(), rd)
	if err != nil {
		return nil, permanent{err}
	}
	if s.user != "" {
		req.SetBasicAuth(s.user, s.pass)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("clickhouse request failed: %s", scrub(err.Error(), s.pass))
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode == http.StatusOK {
		return b, nil
	}
	msg := fmt.Sprintf("clickhouse answered %d: %s", resp.StatusCode, scrub(strings.TrimSpace(string(b[:min(len(b), 300)])), s.pass))
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return nil, errors.New(msg)
	}
	return nil, permanent{errors.New(msg)}
}

func scrub(s, secret string) string {
	if secret != "" {
		s = strings.ReplaceAll(s, secret, "***")
	}
	return s
}

func (s *sink) tbl(k string) string { return s.db + "." + s.tables[k] }

func ddl(db string, t map[string]string) []string {
	m := "Map(LowCardinality(String), String)"
	return []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %[1]s.%[2]s (Timestamp DateTime64(9, 'UTC'), TraceId String, SpanId String, SeverityText LowCardinality(String), SeverityNumber UInt8,
 ServiceName LowCardinality(String), Body String, ResourceAttributes %[3]s, ScopeName String, LogAttributes %[3]s, RecordId String)
 ENGINE = ReplacingMergeTree PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, Timestamp, RecordId)`, db, t["logs"], m),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %[1]s.%[2]s (Timestamp DateTime64(9, 'UTC'), TraceId String, SpanId String, ParentSpanId String, SpanName LowCardinality(String),
 SpanKind LowCardinality(String), ServiceName LowCardinality(String), ResourceAttributes %[3]s, SpanAttributes %[3]s, Duration UInt64, StatusCode LowCardinality(String), StatusMessage String, RecordId String)
 ENGINE = ReplacingMergeTree PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, SpanName, Timestamp, TraceId, SpanId, RecordId)`, db, t["traces"], m),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %[1]s.%[2]s (TimeUnix DateTime64(9, 'UTC'), StartTimeUnix DateTime64(9, 'UTC'), MetricName LowCardinality(String), MetricDescription String, MetricUnit String,
 ServiceName LowCardinality(String), ResourceAttributes %[3]s, Attributes %[3]s, Value Float64, RecordId String)
 ENGINE = ReplacingMergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix, RecordId)`, db, t["gauge"], m),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %[1]s.%[2]s (TimeUnix DateTime64(9, 'UTC'), StartTimeUnix DateTime64(9, 'UTC'), MetricName LowCardinality(String), MetricDescription String, MetricUnit String,
 ServiceName LowCardinality(String), ResourceAttributes %[3]s, Attributes %[3]s, Value Float64, IsMonotonic Bool, AggregationTemporality Int32, RecordId String)
 ENGINE = ReplacingMergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix, RecordId)`, db, t["sum"], m),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %[1]s.%[2]s (TimeUnix DateTime64(9, 'UTC'), StartTimeUnix DateTime64(9, 'UTC'), MetricName LowCardinality(String), MetricDescription String, MetricUnit String,
 ServiceName LowCardinality(String), ResourceAttributes %[3]s, Attributes %[3]s, Count UInt64, Sum Float64, BucketCounts Array(UInt64), ExplicitBounds Array(Float64), AggregationTemporality Int32, RecordId String)
 ENGINE = ReplacingMergeTree PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix, RecordId)`, db, t["histogram"], m),
	}
}

func (s *sink) Prepare(ctx context.Context) error {
	if _, err := s.do(ctx, "SELECT 1", nil, nil); err != nil {
		return fmt.Errorf("cannot reach ClickHouse: %w", err)
	}
	if s.create {
		for _, q := range ddl(s.db, s.tables) {
			if _, err := s.do(ctx, q, nil, nil); err != nil {
				return fmt.Errorf("create table: %w", err)
			}
		}
	}
	return s.detect(ctx)
}

// detect finds which tables have the RecordId column (verify opens the sink without Prepare).
func (s *sink) detect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, t := range s.tables {
		out, err := s.do(ctx, fmt.Sprintf("SELECT count() FROM system.columns WHERE database = '%s' AND table = '%s' AND name = 'RecordId'", s.db, t), nil, nil)
		if err != nil {
			return err
		}
		s.hasRID[k] = strings.TrimSpace(string(out)) == "1"
	}
	s.detected = true
	return nil
}

func (s *sink) ensureDetected(ctx context.Context) error {
	s.mu.Lock()
	d := s.detected
	s.mu.Unlock()
	if d {
		return nil
	}
	return s.detect(ctx)
}

const tsFmt = "2006-01-02 15:04:05.000000000"

func ts(t time.Time) string { return t.UTC().Format(tsFmt) }

func svc(res map[string]string) string { return res["service.name"] }

func mapOrEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func (s *sink) insert(ctx context.Context, table string, rows []map[string]any) error {
	if len(rows) == 0 {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	_, err := s.do(ctx, "INSERT INTO "+s.db+"."+table+" FORMAT JSONEachRow", buf.Bytes(), url.Values{
		"input_format_skip_unknown_fields": {"1"}, "date_time_input_format": {"best_effort"}})
	if err != nil {
		return fmt.Errorf("insert into %s (%d rows): %w", table, len(rows), err)
	}
	return nil
}

func temporality(t string) int {
	if t == "delta" {
		return 1
	}
	return 2
}

func (s *sink) Write(ctx context.Context, b migrate.Batch) error {
	var rows []map[string]any
	for _, r := range b.Logs {
		rows = append(rows, map[string]any{"Timestamp": ts(r.Time), "TraceId": r.TraceID, "SpanId": r.SpanID, "SeverityText": r.SeverityText,
			"SeverityNumber": r.SeverityNumber, "ServiceName": svc(r.Resource), "Body": r.Body, "ResourceAttributes": mapOrEmpty(r.Resource),
			"ScopeName": r.ScopeName, "LogAttributes": mapOrEmpty(r.Attributes), "RecordId": r.ID})
	}
	if err := s.insert(ctx, s.tables["logs"], rows); err != nil {
		return err
	}
	rows = nil
	for _, r := range b.Spans {
		end := r.End
		if end.IsZero() {
			end = r.Start
		}
		rows = append(rows, map[string]any{"Timestamp": ts(r.Start), "TraceId": r.TraceID, "SpanId": r.SpanID, "ParentSpanId": r.ParentSpanID,
			"SpanName": r.Name, "SpanKind": r.Kind, "ServiceName": svc(r.Resource), "ResourceAttributes": mapOrEmpty(r.Resource),
			"SpanAttributes": mapOrEmpty(r.Attributes), "Duration": max(int64(0), end.Sub(r.Start).Nanoseconds()), "StatusCode": r.StatusCode,
			"StatusMessage": r.StatusMessage, "RecordId": r.ID})
	}
	if err := s.insert(ctx, s.tables["traces"], rows); err != nil {
		return err
	}
	by := map[string][]map[string]any{}
	for _, p := range b.Points {
		row := map[string]any{"TimeUnix": ts(p.Time), "StartTimeUnix": ts(orTime(p.StartTime, p.Time)), "MetricName": p.Name, "MetricDescription": p.Description,
			"MetricUnit": p.Unit, "ServiceName": svc(p.Resource), "ResourceAttributes": mapOrEmpty(p.Resource), "Attributes": mapOrEmpty(p.Attributes), "RecordId": p.ID}
		k := p.Type
		switch p.Type {
		case migrate.MetricHistogram:
			row["Count"], row["Sum"], row["AggregationTemporality"] = p.Count, p.Sum, temporality(p.Temporality)
			row["BucketCounts"], row["ExplicitBounds"] = nonNilU(p.BucketCounts), nonNilF(p.Bounds)
		case migrate.MetricSum:
			row["Value"], row["IsMonotonic"], row["AggregationTemporality"] = p.Value, p.Monotonic, temporality(p.Temporality)
		default:
			k = "gauge"
			row["Value"] = p.Value
		}
		by[k] = append(by[k], row)
	}
	for _, k := range []string{"gauge", "sum", "histogram"} {
		if err := s.insert(ctx, s.tables[k], by[k]); err != nil {
			return err
		}
	}
	return nil
}

func orTime(a, b time.Time) time.Time {
	if a.IsZero() {
		return b
	}
	return a
}

func nonNilU(v []uint64) []uint64 {
	if v == nil {
		return []uint64{}
	}
	return v
}

func nonNilF(v []float64) []float64 {
	if v == nil {
		return []float64{}
	}
	return v
}

func lit(s string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'" }

func timeLit(t time.Time) string {
	return "parseDateTime64BestEffort(" + lit(t.UTC().Format(time.RFC3339Nano)) + ", 9, 'UTC')"
}

func (s *sink) countExpr(k string) string {
	if s.hasRID[k] {
		return "uniqExact(RecordId)"
	}
	return "count()"
}

func (s *sink) Count(ctx context.Context, q migrate.CountQuery) (int64, error) {
	if err := s.ensureDetected(ctx); err != nil {
		return 0, err
	}
	one := func(k, col, extra string) (int64, error) {
		sql := fmt.Sprintf("SELECT %s FROM %s WHERE %s >= %s AND %s < %s%s", s.countExpr(k), s.tbl(k), col, timeLit(q.Window.From), col, timeLit(q.Window.To), extra)
		out, err := s.do(ctx, sql, nil, nil)
		if err != nil {
			return 0, err
		}
		return strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	}
	switch q.Signal {
	case migrate.Logs:
		return one("logs", "Timestamp", "")
	case migrate.Traces:
		return one("traces", "Timestamp", "")
	}
	extra := ""
	if q.Name != "" {
		extra = " AND MetricName = " + lit(q.Name)
	}
	var total int64
	for _, k := range []string{"gauge", "sum", "histogram"} {
		n, err := one(k, "TimeUnix", extra)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

func parseTS(v any) time.Time {
	s, _ := v.(string)
	t, err := time.ParseInLocation("2006-01-02 15:04:05.999999999", s, time.UTC)
	if err != nil {
		return time.Time{}
	}
	return t
}

func strMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		out[k], _ = x.(string)
	}
	return out
}

func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func str(v any) string { s, _ := v.(string); return s }

func (s *sink) Fetch(ctx context.Context, sig migrate.Signal, ids []string) (migrate.Batch, error) {
	var out migrate.Batch
	if len(ids) == 0 {
		return out, nil
	}
	if err := s.ensureDetected(ctx); err != nil {
		return out, err
	}
	var in []string
	for _, id := range ids {
		in = append(in, lit(id))
	}
	set := "(" + strings.Join(in, ",") + ")"
	sel := func(k string) ([]map[string]any, error) {
		if !s.hasRID[k] {
			return nil, fmt.Errorf("table %s has no RecordId column", s.tables[k])
		}
		b, err := s.do(ctx, fmt.Sprintf("SELECT * FROM %s WHERE RecordId IN %s FORMAT JSONEachRow", s.tbl(k), set), nil,
			url.Values{"output_format_json_quote_64bit_integers": {"0"}})
		if err != nil {
			return nil, err
		}
		var rows []map[string]any
		for _, line := range bytes.Split(b, []byte("\n")) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var m map[string]any
			if err := json.Unmarshal(line, &m); err != nil {
				return nil, err
			}
			rows = append(rows, m)
		}
		return rows, nil
	}
	switch sig {
	case migrate.Logs:
		rows, err := sel("logs")
		if err != nil {
			return out, err
		}
		for _, m := range rows {
			out.Logs = append(out.Logs, migrate.LogRecord{ID: str(m["RecordId"]), Time: parseTS(m["Timestamp"]), TraceID: str(m["TraceId"]), SpanID: str(m["SpanId"]),
				SeverityText: str(m["SeverityText"]), SeverityNumber: int(num(m["SeverityNumber"])), Body: str(m["Body"]), ScopeName: str(m["ScopeName"]),
				Resource: strMap(m["ResourceAttributes"]), Attributes: strMap(m["LogAttributes"])})
		}
	case migrate.Traces:
		rows, err := sel("traces")
		if err != nil {
			return out, err
		}
		for _, m := range rows {
			st := parseTS(m["Timestamp"])
			out.Spans = append(out.Spans, migrate.Span{ID: str(m["RecordId"]), TraceID: str(m["TraceId"]), SpanID: str(m["SpanId"]), ParentSpanID: str(m["ParentSpanId"]),
				Name: str(m["SpanName"]), Kind: str(m["SpanKind"]), Start: st, End: st.Add(time.Duration(num(m["Duration"]))), StatusCode: str(m["StatusCode"]),
				StatusMessage: str(m["StatusMessage"]), Resource: strMap(m["ResourceAttributes"]), Attributes: strMap(m["SpanAttributes"])})
		}
	default:
		for _, k := range []string{"gauge", "sum", "histogram"} {
			rows, err := sel(k)
			if err != nil {
				return out, err
			}
			for _, m := range rows {
				p := migrate.MetricPoint{ID: str(m["RecordId"]), Name: str(m["MetricName"]), Description: str(m["MetricDescription"]), Unit: str(m["MetricUnit"]), Type: k,
					Time: parseTS(m["TimeUnix"]), Resource: strMap(m["ResourceAttributes"]), Attributes: strMap(m["Attributes"])}
				switch k {
				case "sum":
					p.Value = num(m["Value"])
					p.Monotonic, _ = m["IsMonotonic"].(bool)
				case "histogram":
					p.Count, p.Sum = uint64(num(m["Count"])), num(m["Sum"])
					bc, _ := m["BucketCounts"].([]any)
					for _, x := range bc {
						p.BucketCounts = append(p.BucketCounts, uint64(num(x)))
					}
					eb, _ := m["ExplicitBounds"].([]any)
					for _, x := range eb {
						p.Bounds = append(p.Bounds, num(x))
					}
				default:
					p.Value = num(m["Value"])
				}
				out.Points = append(out.Points, p)
			}
		}
	}
	return out, nil
}
