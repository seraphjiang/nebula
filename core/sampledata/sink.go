package sampledata

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
)

// Signal is one OpenTelemetry signal.
type Signal string

const (
	Logs    Signal = "logs"
	Traces  Signal = "traces"
	Metrics Signal = "metrics"
)

// AllSignals lists the signals in install order.
var AllSignals = []Signal{Logs, Traces, Metrics}

// Valid reports whether s is a known signal.
func (s Signal) Valid() bool { return s == Logs || s == Traces || s == Metrics }

// Target is one thing a sink creates in the datastore: an index, a table, or a set of series. Name is what is
// created (and what removal deletes); the sink validates it is under the sample prefix or marker.
type Target struct {
	Signal Signal `json:"signal"`
	Kind   string `json:"kind"`           // index, table, series
	Name   string `json:"name"`           // index name, database.table, or a series selector
	Part   string `json:"part,omitempty"` // sink specific part, for example the metric table kind
}

// State of a target in the store.
type State string

const (
	Absent  State = "absent"
	Ours    State = "ours"    // carries the nebula-sample marker
	Foreign State = "foreign" // exists without the marker: never touched
)

// ErrCollision is wrapped by every refusal to touch something that is not sample data.
var ErrCollision = errors.New("target exists and is not sample data")

// ErrUnsupported means the store cannot do what is asked (for example removal of Prometheus series without the
// admin API); the message says what the operator can do instead.
var ErrUnsupported = errors.New("not supported by this datastore")

// Batch is a slice of generated data. A sink writes the part its target needs and ignores the rest.
type Batch struct {
	Logs    []Log
	Spans   []Span
	Metrics []Metric
	// LogOffset and MetricOffset are the positions of the first log and metric of this batch in the whole
	// dataset, so sinks can derive stable ids across batches.
	LogOffset, MetricOffset int
}

// OptionDef describes one sink option (namespace, database, prefix) for the plan and the UI.
type OptionDef struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Default     string `json:"default"`
	Pattern     string `json:"pattern"` // the value must match this regular expression
	Description string `json:"description"`
}

// Sink writes sample data into one kind of datastore. It is the seam for more targets: a sink registers itself
// for a datasource type with Register and the install logic never changes. A sink is created per job with the
// connection of the one datasource the admin selected and must never touch anything else.
//
// NOTE (unification): the migration engine defines a similar sink (core/migrate Sink, OTel record batches). This
// interface works on the generator's model; a thin adapter converts between them.
type Sink interface {
	// Kind is the datasource type this sink serves ("opensearch", "clickhouse", "prometheus").
	Kind() string
	// Signals says which signals the sink can store.
	Signals() []Signal
	// Options describes the options Targets understands.
	Options() []OptionDef
	// Targets names what an install of the signals would create. Pure: no network. It validates the options.
	Targets(signals []Signal, opts map[string]string) ([]Target, error)
	// Inspect reports the state of a target, and may fail when the store is unreachable or access is denied.
	Inspect(ctx context.Context, t Target) (State, error)
	// Prepare creates the target with the sample marker, or resets it when it is already ours. It fails with
	// ErrCollision when the name is taken by something that is not sample data.
	Prepare(ctx context.Context, t Target) error
	// Write stores the part of b that belongs to t. Idempotent.
	Write(ctx context.Context, t Target, b Batch) error
	// Count returns the rows (series for series targets) the store holds for t.
	Count(ctx context.Context, t Target) (int64, error)
	// Remove deletes exactly t, and only when it is ours.
	Remove(ctx context.Context, t Target) error
}

// Factory builds a sink from a connection.
type Factory func(c Conn) (Sink, error)

var (
	regMu     sync.RWMutex
	factories = map[string]Factory{}
)

// Register adds a sink for a datasource type. It panics on a duplicate (programming error).
func Register(kind string, f Factory) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := factories[kind]; dup {
		panic("sampledata: sink " + kind + " registered twice")
	}
	factories[kind] = f
}

// Kinds lists the datasource types that have a sink.
func Kinds() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(factories))
	for k := range factories {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// NewSink builds the sink for a datasource type.
func NewSink(kind string, c Conn) (Sink, error) {
	regMu.RLock()
	f, ok := factories[kind]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("no sample data sink for datasource type %q (available: %v)", kind, Kinds())
	}
	return f(c)
}

// ResolveOptions applies defaults and checks every option against its pattern. Unknown options are an error.
func ResolveOptions(defs []OptionDef, in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	known := map[string]OptionDef{}
	for _, d := range defs {
		known[d.Name] = d
		out[d.Name] = d.Default
	}
	for k, v := range in {
		d, ok := known[k]
		if !ok {
			return nil, fmt.Errorf("unknown option %q", k)
		}
		if v != "" {
			out[k] = v
		}
		_ = d
	}
	for _, d := range defs {
		if !regexpMatch(d.Pattern, out[d.Name]) {
			return nil, fmt.Errorf("option %s=%q must match %s", d.Name, out[d.Name], d.Pattern)
		}
	}
	return out, nil
}
