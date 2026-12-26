package sampledata

import (
	"fmt"
	"time"
)

// This file maps the generated model to the stores' wire shapes. The dev seeder and the sinks share it, so the
// demo data looks the same wherever it is written.

// MarkerField is the boolean field every sample document carries when the writer asks for the marker.
const MarkerField = "nebula_sample"

const kw = `{"type":"keyword"}`

// OSLogMapping and the following mappings are the index bodies. meta, when not empty, is a JSON object stored under
// _meta (the sample marker).
func OSLogMapping(meta string) string {
	return osMapping(meta, `"@timestamp":{"type":"date"},"service":`+kw+`,"severity_text":`+kw+`,"severity_number":{"type":"integer"},"body":{"type":"text"},"trace_id":`+kw+`,"span_id":`+kw+`,"host":`+kw+`,"attributes":{"properties":{"http_route":`+kw+`,"http_status":{"type":"integer"}}}`)
}

func OSSpanMapping(meta string) string {
	return osMapping(meta, `"@timestamp":{"type":"date"},"end_time":{"type":"date"},"trace_id":`+kw+`,"span_id":`+kw+`,"parent_span_id":`+kw+`,"name":`+kw+`,"service":`+kw+`,"kind":`+kw+`,"status_code":`+kw+`,"duration_ms":{"type":"double"},"attributes":{"properties":{"http_method":`+kw+`,"http_route":`+kw+`,"http_status":{"type":"integer"}}}`)
}

func OSMetricMapping(meta string) string {
	return osMapping(meta, `"@timestamp":{"type":"date"},"metric_name":`+kw+`,"metric_type":`+kw+`,"service":`+kw+`,"value":{"type":"double"},"count":{"type":"long"},"sum":{"type":"double"},"explicit_bounds":{"type":"double"},"bucket_counts":{"type":"long"},"attributes":{"type":"object"}`)
}

func osMapping(meta, props string) string {
	m := ""
	if meta != "" {
		m = `"_meta":` + meta + `,`
	}
	return `{"mappings":{` + m + `"properties":{` + props + `,"` + MarkerField + `":{"type":"boolean"}}}}`
}

// OSLogDoc returns the OpenSearch document of a log record.
func OSLogDoc(l Log, marker bool) map[string]any {
	doc := map[string]any{"@timestamp": l.Time.Format(time.RFC3339Nano), "service": l.Service, "severity_text": l.Level, "severity_number": l.Num, "body": l.Body, "host": l.Host}
	if l.TraceID != "" {
		doc["trace_id"], doc["span_id"] = l.TraceID, l.SpanID
		doc["attributes"] = map[string]any{"http_route": l.Route, "http_status": l.HTTPStatus}
	}
	if marker {
		doc[MarkerField] = true
	}
	return doc
}

// OSSpanDoc returns the OpenSearch document of a span.
func OSSpanDoc(s Span, marker bool) map[string]any {
	doc := map[string]any{"@timestamp": s.Start.Format(time.RFC3339Nano), "end_time": s.Start.Add(s.Dur).Format(time.RFC3339Nano), "trace_id": s.TraceID, "span_id": s.SpanID,
		"parent_span_id": s.ParentID, "name": s.Name, "service": s.Service, "kind": s.Kind, "status_code": StatusCode(s), "duration_ms": float64(s.Dur) / float64(time.Millisecond),
		"attributes": map[string]any{"http_method": s.Method, "http_route": s.Route, "http_status": s.HTTPStatus}}
	if marker {
		doc[MarkerField] = true
	}
	return doc
}

// StatusCode is the OTel status of a span.
func StatusCode(s Span) string {
	if s.Error {
		return "ERROR"
	}
	return "OK"
}

// MetricStep is the sample spacing used for stores that keep one row per point: every second grid step, so one
// sample per minute.
const MetricStep = 2

// OSMetricDocs returns one document per point (every MetricStep-th) with a stable id.
func OSMetricDocs(m Metric, idx int, marker bool, emit func(id string, doc map[string]any) error) error {
	for i, t := range m.TS {
		if i%MetricStep != 0 {
			continue
		}
		doc := map[string]any{"@timestamp": time.UnixMilli(t).UTC().Format(time.RFC3339Nano), "metric_name": m.Name, "metric_type": otelType(m.Kind), "service": m.Labels["service"], "attributes": m.Labels}
		switch m.Kind {
		case "histogram":
			doc["count"], doc["sum"], doc["explicit_bounds"], doc["bucket_counts"] = uint64(m.Count[i]), m.Sum[i], m.Bounds, perBucket(m.Buckets[i])
		default:
			doc["value"] = m.Vals[i]
		}
		if marker {
			doc[MarkerField] = true
		}
		if err := emit(fmt.Sprintf("m%05d-%05d", idx, i), doc); err != nil {
			return err
		}
	}
	return nil
}

func otelType(kind string) string {
	if kind == "counter" {
		return "sum"
	}
	return kind
}

// perBucket converts the cumulative bucket counts of the generator to OTel per-bucket counts.
func perBucket(cum []float64) []uint64 {
	bc := make([]uint64, len(cum))
	var prev float64
	for j, c := range cum {
		bc[j] = uint64(c - prev)
		prev = c
	}
	return bc
}

// ClickHouse tables of the OTel exporter schema.
const (
	CHLogs      = "otel_logs"
	CHTraces    = "otel_traces"
	CHGauge     = "otel_metrics_gauge"
	CHSum       = "otel_metrics_sum"
	CHHistogram = "otel_metrics_histogram"
)

// CHTables lists the tables in creation order.
var CHTables = []string{CHLogs, CHTraces, CHGauge, CHSum, CHHistogram}

var chColumns = map[string]string{
	CHLogs: `Timestamp DateTime64(3, 'UTC'), TraceId String, SpanId String, SeverityText LowCardinality(String), SeverityNumber UInt8,
  ServiceName LowCardinality(String), Body String, ResourceAttributes Map(LowCardinality(String), String), LogAttributes Map(LowCardinality(String), String)`,
	CHTraces: `Timestamp DateTime64(9, 'UTC'), TraceId String, SpanId String, ParentSpanId String, SpanName LowCardinality(String), SpanKind LowCardinality(String),
  ServiceName LowCardinality(String), Duration UInt64, StatusCode LowCardinality(String), SpanAttributes Map(LowCardinality(String), String)`,
	CHGauge: `TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String), Value Float64`,
	CHSum:   `TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String), Value Float64, IsMonotonic Bool`,
	CHHistogram: `TimeUnix DateTime64(3, 'UTC'), MetricName LowCardinality(String), ServiceName LowCardinality(String), Attributes Map(LowCardinality(String), String),
  Count UInt64, Sum Float64, BucketCounts Array(UInt64), ExplicitBounds Array(Float64)`,
}

var chOrder = map[string]string{
	CHLogs:   "PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, SeverityText, Timestamp)",
	CHTraces: "PARTITION BY toDate(Timestamp) ORDER BY (ServiceName, SpanName, toUnixTimestamp(Timestamp), TraceId)",
}

// CHCreate returns the CREATE TABLE statement of a table. qualified is the (already validated) table name, with
// the database when it has one; comment, when not empty, is stored as the table comment (the sample marker).
func CHCreate(table, qualified, comment string) string {
	order := chOrder[table]
	if order == "" {
		order = "PARTITION BY toDate(TimeUnix) ORDER BY (MetricName, ServiceName, TimeUnix)"
	}
	c := ""
	if comment != "" {
		c = " COMMENT '" + comment + "'"
	}
	return "CREATE TABLE IF NOT EXISTS " + qualified + " (\n  " + chColumns[table] + ")\n  ENGINE = MergeTree " + order + c
}

const (
	CHTime   = "2006-01-02 15:04:05.000"
	CHTimeNs = "2006-01-02 15:04:05.000000000"
)

// CHLogRow, CHSpanRow and CHMetricRows build JSONEachRow rows.
func CHLogRow(l Log) map[string]any {
	return map[string]any{"Timestamp": l.Time.Format(CHTime), "TraceId": l.TraceID, "SpanId": l.SpanID, "SeverityText": l.Level, "SeverityNumber": l.Num, "ServiceName": l.Service, "Body": l.Body,
		"ResourceAttributes": map[string]string{"host.name": l.Host, "service.name": l.Service},
		"LogAttributes":      map[string]string{"http.route": l.Route, "http.status_code": fmt.Sprint(l.HTTPStatus)}}
}

func CHSpanRow(s Span) map[string]any {
	return map[string]any{"Timestamp": s.Start.Format(CHTimeNs), "TraceId": s.TraceID, "SpanId": s.SpanID, "ParentSpanId": s.ParentID, "SpanName": s.Name,
		"SpanKind": s.Kind, "ServiceName": s.Service, "Duration": uint64(s.Dur), "StatusCode": StatusCode(s),
		"SpanAttributes": map[string]string{"http.method": s.Method, "http.route": s.Route, "http.status_code": fmt.Sprint(s.HTTPStatus)}}
}

// CHMetricRows splits one metric into rows of the table that matches its kind and returns that table's name.
func CHMetricRows(m Metric) (table string, rows []map[string]any) {
	switch m.Kind {
	case "gauge":
		table = CHGauge
	case "counter":
		table = CHSum
	default:
		table = CHHistogram
	}
	for i, t := range m.TS {
		if i%MetricStep != 0 {
			continue
		}
		row := map[string]any{"TimeUnix": time.UnixMilli(t).UTC().Format(CHTime), "MetricName": m.Name, "ServiceName": m.Labels["service"], "Attributes": m.Labels}
		switch m.Kind {
		case "gauge":
			row["Value"] = m.Vals[i]
		case "counter":
			row["Value"], row["IsMonotonic"] = m.Vals[i], true
		default:
			row["Count"], row["Sum"], row["ExplicitBounds"], row["BucketCounts"] = uint64(m.Count[i]), m.Sum[i], m.Bounds, perBucket(m.Buckets[i])
		}
		rows = append(rows, row)
	}
	return
}
