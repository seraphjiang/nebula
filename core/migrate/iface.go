package migrate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Extension point ids published by the nebula.migrate extension (version 1).
const (
	PointSource            = "migration.source"
	PointSink              = "migration.sink"
	PointTranslator        = "migration.translator"
	PointDashboardImporter = "migration.dashboard-importer"
	APIVersion             = 1
)

// ErrStop can be returned from an emit callback to end a Read early without an error (used by sampling).
var ErrStop = errors.New("migrate: stop reading")

// Selection says what to move.
type Selection struct {
	Names   []string       `json:"names,omitempty"`   // indices, tables, metrics or glob patterns (* and ?)
	Exclude []string       `json:"exclude,omitempty"` // globs removed from Names
	From    time.Time      `json:"from,omitzero"`
	To      time.Time      `json:"to,omitzero"`
	Filter  string         `json:"filter,omitempty"`  // native filter of the source (SQL where clause, Lucene query, SPL search terms, PromQL matchers)
	Options map[string]any `json:"options,omitempty"` // source specific options (mapping overrides)
}

// Params is what a factory receives when a job instantiates a source or a sink.
type Params struct {
	// Config is the non secret configuration, already validated against the type's ConfigSchema.
	Config map[string]any
	// Secret returns a credential by the name declared in the type's CredentialSchema. Credentials are resolved from
	// secretRef (env, file) by the caller and are never part of Config, logs or errors. A missing secret returns
	// "", false.
	Secret func(name string) (string, bool)
	// HTTP is the connector grade client: outbound requests go through the operator controlled network guard
	// (SSRF), redirects are never followed, proxy environment variables are ignored. Implementations must use it
	// for every outbound request and must not create their own transport.
	HTTP *http.Client
	// Selection is the job's selection (sources use it; sinks ignore it).
	Selection Selection
}

// Source reads records of one store, normalised to the OTel model. Implementations must be safe to call from
// several goroutines for different streams and windows.
type Source interface {
	// Discover lists the streams that match the selection, with volume estimates, without moving data (plan).
	Discover(ctx context.Context) ([]Stream, error)
	// Read emits every record of the stream whose time is inside the window, in batches, in any order. It returns
	// the emit error; ErrStop from emit ends the read with a nil error.
	Read(ctx context.Context, st Stream, w Window, emit func(Batch) error) error
	// Count returns the number of source records of the stream inside the window (verify).
	Count(ctx context.Context, st Stream, w Window) (int64, error)
	Close() error
}

// CountQuery asks a sink how many records it holds.
type CountQuery struct {
	Signal Signal
	Name   string // metrics only: the metric name; empty means all
	Window Window
}

// Sink writes OTel records to a target store. Writes must be idempotent by record ID.
type Sink interface {
	// Prepare creates the target indices or tables when the job allows it, and checks access.
	Prepare(ctx context.Context) error
	// Write stores a batch. Retry with backoff and partial failure handling are the sink's job; it returns an error
	// only when records are definitively not stored.
	Write(ctx context.Context, b Batch) error
	// Count returns the number of records of a signal in a window (verify).
	Count(ctx context.Context, q CountQuery) (int64, error)
	// Fetch returns the stored records with these IDs (verify samples). Missing IDs are absent from the result.
	Fetch(ctx context.Context, sig Signal, ids []string) (Batch, error)
	Close() error
}

// SourceFactory and SinkFactory build an instance for one job.
type (
	SourceFactory func(ctx context.Context, p Params) (Source, error)
	SinkFactory   func(ctx context.Context, p Params) (Sink, error)
)

// Report status values.
const (
	StatusExact       = "exact"       // converted without loss
	StatusApproximate = "approximate" // converted, behaviour may differ (see Message)
	StatusUnsupported = "unsupported" // not converted
)

// ReportItem is one observation of a conversion.
type ReportItem struct {
	Path    string `json:"path,omitempty"` // where: panel title, query position, field
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// Report accumulates the outcome of a translation or import.
type Report struct {
	Items []ReportItem `json:"items,omitempty"`
}

// Add appends an item.
func (r *Report) Add(path, status, msg string) {
	r.Items = append(r.Items, ReportItem{Path: path, Status: status, Message: msg})
}

// Status is the worst item status: unsupported over approximate over exact (exact for an empty report).
func (r Report) Status() string {
	s := StatusExact
	for _, it := range r.Items {
		switch it.Status {
		case StatusUnsupported:
			return StatusUnsupported
		case StatusApproximate:
			s = StatusApproximate
		}
	}
	return s
}

// TranslateRequest asks to convert a query text between languages. Language ids: "spl", "lucene", "dsl", "kql",
// "ppl", "sql", "promql", "clickhouse-sql".
type TranslateRequest struct {
	Text string `json:"text"`
	From string `json:"from"`
	To   string `json:"to"`
	// Hints carry known names that help the translation: "index", "table", "datasource", "timeField", ...
	Hints map[string]string `json:"hints,omitempty"`
}

// TranslateResult is the converted text and what is known about its fidelity. When Report.Status() is
// StatusUnsupported, Text may be empty.
type TranslateResult struct {
	Text   string `json:"text"`
	Report Report `json:"report"`
}

// TranslatorInfo identifies a translator: it converts language From to language To.
type TranslatorInfo struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
	From  string `json:"from"`
	To    string `json:"to"`
}

// Translator converts queries between languages (M9.3 and third party extensions).
type Translator interface {
	Info() TranslatorInfo
	Translate(ctx context.Context, req TranslateRequest) (TranslateResult, error)
}

// ImporterInfo identifies a dashboard importer for one source format ("grafana", "opensearch-dashboards",
// "splunk-dashboard", ...).
type ImporterInfo struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Format string `json:"format"`
}

// ImportRequest is one import: Content is the exported file of the source format.
type ImportRequest struct {
	Content []byte            `json:"-"`
	Options map[string]string `json:"options,omitempty"`
	// Translate converts a query through the registered translators (the engine wires the registry here). It
	// returns an error when no translator exists for the language pair.
	Translate func(ctx context.Context, req TranslateRequest) (TranslateResult, error) `json:"-"`
	// Viz maps a source visualization alias (osd:pie, grafana:piechart) or a type id to a registered visualization type id
	// (X28.8). The server wires the registry's aliases here; nil means the built-in table of the wave 1 packs.
	Viz func(alias string) (id string, ok bool) `json:"-"`
}

// ImportResult holds Nebula dashboard documents (the shape of the dashboards extension) and the report.
type ImportResult struct {
	Dashboards []json.RawMessage `json:"dashboards"`
	Report     Report            `json:"report"`
}

// DashboardImporter converts a visualisation export to Nebula dashboards (M9.4 and third party extensions).
type DashboardImporter interface {
	Info() ImporterInfo
	Import(ctx context.Context, req ImportRequest) (ImportResult, error)
}

// Descriptor describes a source or sink type, like connector.Descriptor does for datasource types. It is the
// schema of a contribution to migration.source / migration.sink.
type Descriptor struct {
	ID               string          `json:"id"`
	Label            string          `json:"label"`
	Owner            string          `json:"owner"` // "builtin" or the providing extension id
	ConfigSchema     json.RawMessage `json:"configSchema"`
	CredentialSchema json.RawMessage `json:"credentialSchema,omitempty"`
	Signals          []Signal        `json:"signals"`
	// QueryLanguage is the native language of Selection.Filter (sources), for example "spl".
	QueryLanguage string `json:"queryLanguage,omitempty"`
}

// SourceType and SinkType are registry entries.
type (
	SourceType struct {
		Descriptor Descriptor
		New        SourceFactory
	}
	SinkType struct {
		Descriptor Descriptor
		New        SinkFactory
	}
)
