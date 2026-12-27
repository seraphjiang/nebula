// Package migrate is the Nebula migration engine and its extension points. It moves telemetry (logs, traces,
// metrics) from other observability stores into the OpenTelemetry data model.
//
// Per docs/decisions/0001-extension-owned-interfaces.md the interfaces here belong to the first-party
// `nebula.migrate` extension, not to core: they are published as the extension points migration.source,
// migration.sink, migration.translator and migration.dashboard-importer. This package therefore imports nothing from
// Nebula core internals, only the standard library, and every source, sink, translator and importer lives in its
// own package (sources/<name>, sinks/<name>) that imports only this one. Design: docs/MIGRATION.md.
//
// model.go is the canonical record model, iface.go the interfaces, registry.go the registry.
package migrate

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// Signal is one OpenTelemetry signal.
type Signal string

const (
	Logs    Signal = "logs"
	Traces  Signal = "traces"
	Metrics Signal = "metrics"
)

// Valid reports whether s is a known signal.
func (s Signal) Valid() bool { return s == Logs || s == Traces || s == Metrics }

// Metric types of MetricPoint.Type.
const (
	MetricGauge     = "gauge"
	MetricSum       = "sum"
	MetricHistogram = "histogram"
)

// LogRecord is an OpenTelemetry log record. Attribute values are carried as strings (typed attributes are out of
// scope for v1, see docs/MIGRATION.md).
type LogRecord struct {
	// ID is deterministic (see ID): the same source record always yields the same ID, so re-running a window
	// replaces rather than duplicates.
	ID             string            `json:"id"`
	Time           time.Time         `json:"time"`
	TraceID        string            `json:"traceId,omitempty"` // 32 lower case hex digits or empty
	SpanID         string            `json:"spanId,omitempty"`  // 16 lower case hex digits or empty
	SeverityText   string            `json:"severityText,omitempty"`
	SeverityNumber int               `json:"severityNumber,omitempty"` // 1..24, 0 unspecified
	Body           string            `json:"body"`
	ScopeName      string            `json:"scopeName,omitempty"`
	Resource       map[string]string `json:"resource,omitempty"` // service.name, host.name, ...
	Attributes     map[string]string `json:"attributes,omitempty"`
}

// Span is an OpenTelemetry span.
type Span struct {
	ID            string            `json:"id"`
	TraceID       string            `json:"traceId"`
	SpanID        string            `json:"spanId"`
	ParentSpanID  string            `json:"parentSpanId,omitempty"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind,omitempty"` // SERVER, CLIENT, PRODUCER, CONSUMER, INTERNAL
	Start         time.Time         `json:"start"`
	End           time.Time         `json:"end"`                  // zero: same as Start
	StatusCode    string            `json:"statusCode,omitempty"` // UNSET, OK, ERROR
	StatusMessage string            `json:"statusMessage,omitempty"`
	Resource      map[string]string `json:"resource,omitempty"`
	Attributes    map[string]string `json:"attributes,omitempty"`
}

// MetricPoint is one data point of the OpenTelemetry metrics data model. Type selects the fields used:
// gauge uses Value; sum uses Value, Monotonic and Temporality; histogram uses Count, Sum, Bounds, BucketCounts.
type MetricPoint struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Description  string            `json:"description,omitempty"`
	Unit         string            `json:"unit,omitempty"`
	Type         string            `json:"type"` // MetricGauge, MetricSum, MetricHistogram
	Time         time.Time         `json:"time"`
	StartTime    time.Time         `json:"startTime,omitempty"`
	Value        float64           `json:"value,omitempty"`
	Monotonic    bool              `json:"monotonic,omitempty"`
	Temporality  string            `json:"temporality,omitempty"` // "cumulative" (default) or "delta"
	Count        uint64            `json:"count,omitempty"`
	Sum          float64           `json:"sum,omitempty"`
	Bounds       []float64         `json:"bounds,omitempty"`
	BucketCounts []uint64          `json:"bucketCounts,omitempty"` // len(Bounds)+1 entries, per bucket (not cumulative)
	Resource     map[string]string `json:"resource,omitempty"`
	Attributes   map[string]string `json:"attributes,omitempty"`
}

// Batch is a group of records handed from a source to the engine and from the engine to a sink. A batch normally
// holds one signal.
type Batch struct {
	Logs   []LogRecord
	Spans  []Span
	Points []MetricPoint
}

// Len is the number of records in the batch.
func (b Batch) Len() int { return len(b.Logs) + len(b.Spans) + len(b.Points) }

// Window is a half open time interval [From, To).
type Window struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// Contains reports whether t is inside the window.
func (w Window) Contains(t time.Time) bool { return !t.Before(w.From) && t.Before(w.To) }

// Stream is something a source can read: an index, a table, a metric. Discover returns them; the engine reads each
// one window by window.
type Stream struct {
	ID     string            `json:"id"` // stable within the source, used in checkpoints
	Signal Signal            `json:"signal"`
	Name   string            `json:"name"`          // index, table, metric or Splunk index name
	Est    int64             `json:"est,omitempty"` // estimated record count in the selection, 0 or less: unknown
	Min    time.Time         `json:"min,omitempty"` // earliest record time if known
	Max    time.Time         `json:"max,omitempty"` // latest record time if known
	Meta   map[string]string `json:"meta,omitempty"`
}

// ID derives a deterministic record id from the parts that identify a source record (source type, stream, the
// source's own id or the fields that make a record unique). Parts are length prefixed so ("ab","c") differs from
// ("a","bc").
func ID(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(strconv.Itoa(len(p))))
		h.Write([]byte{':'})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}
