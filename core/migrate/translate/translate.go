// Package translate is the query translation boundary of the migration tool (M9.3). A Translator turns the text
// of a query written for a source system (SPL, Lucene/KQL, OpenSearch DSL, PromQL, ClickHouse SQL) into a query
// Nebula can run (PPL, SQL, PromQL), maps field names into OpenTelemetry semantic conventions through Hints, and
// reports everything it could not carry over. The rules are:
//
//   - never change semantics silently: an approximation is a Warning, a construct that has no equivalent is an
//     Unsupported entry (with its position in the source text) and the result is Partial;
//   - a translator never contacts a datasource; it is a pure function of the request;
//   - every language lives in its own sub package and registers itself with Register (built in reference
//     implementations now; the registry is the seam an extension contribution plugs into later).
package translate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// MaxReported bounds the warnings and unsupported constructs kept per translation.
const MaxReported = 100

// MaxTextBytes bounds the text of a query that is translated.
const MaxTextBytes = 64 * 1024

// Language ids understood by the built in translators.
const (
	SPL        = "spl"
	Lucene     = "lucene"
	KQL        = "kql"
	DSL        = "dsl"
	PromQL     = "promql"
	ClickHouse = "clickhouse"
	PPL        = "ppl"
	SQL        = "sql"
)

// Hints carry what the translator cannot know from the text alone.
type Hints struct {
	// Index (OpenSearch/Splunk index) or Table names the target the query reads. For SPL it replaces `index=`.
	Index string `json:"index,omitempty"`
	Table string `json:"table,omitempty"`
	// IndexMap maps a source index name to a target index (SPL `index=`); SourceTypeMap maps a Splunk sourcetype
	// to a target index when no index is given.
	IndexMap      map[string]string `json:"indexMap,omitempty"`
	SourceTypeMap map[string]string `json:"sourceTypeMap,omitempty"`
	// TableMap rewrites ClickHouse table names (`logs` -> `otel.otel_logs`).
	TableMap map[string]string `json:"tableMap,omitempty"`
	// FieldMap maps source field/label/column names to the target (OTel) names, case sensitive.
	FieldMap map[string]string `json:"fieldMap,omitempty"`
	// MetricMap rewrites PromQL metric names.
	MetricMap map[string]string `json:"metricMap,omitempty"`
	// TimeField is the target timestamp field (default `@timestamp`); BodyField the free text field that bare search
	// terms are matched against (default `body`).
	TimeField string `json:"timeField,omitempty"`
	BodyField string `json:"bodyField,omitempty"`
	// Dialect selects SQL flavour for ToLanguage sql: "opensearch" (default) or "clickhouse".
	Dialect string `json:"dialect,omitempty"`
	// PPLParens says the target PPL engine accepts parentheses in where conditions (OpenSearch 3.x). The default
	// (false) targets 2.x, which does not: conditions are then rewritten without grouping (disjunctive normal form).
	PPLParens bool `json:"pplParens,omitempty"`
	// DefaultOTel applies DefaultFieldMap(FromLanguage) underneath FieldMap.
	DefaultOTel bool `json:"defaultOtel,omitempty"`
}

// TranslateRequest is the input of Translate.
type TranslateRequest struct {
	FromLanguage string `json:"fromLanguage"`
	ToLanguage   string `json:"toLanguage"`
	Text         string `json:"text"`
	Hints        Hints  `json:"hints"`
}

// Position is a place in the source text: byte offset, 1 based line and column.
type Position struct {
	Offset int `json:"offset"`
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Warning is a place where the translation is an approximation or needs a person's attention.
type Warning struct {
	Message string   `json:"message"`
	Pos     Position `json:"pos"`
	Length  int      `json:"length,omitempty"`
}

// Construct is a source construct that has no equivalent in the target language and was not translated.
type Construct struct {
	Name   string   `json:"name"` // command, function or syntax element
	Text   string   `json:"text"` // the source text of the construct (shortened)
	Reason string   `json:"reason"`
	Pos    Position `json:"pos"`
	Length int      `json:"length,omitempty"`
}

// TranslateResult is the output of Translate. Text is always the best translation; when Partial is true it
// covers only the supported part (see Unsupported) and must not be trusted to return the same data.
type TranslateResult struct {
	Text        string      `json:"text"`
	Language    string      `json:"language"` // language of Text
	Warnings    []Warning   `json:"warnings,omitempty"`
	Unsupported []Construct `json:"unsupported,omitempty"`
	Partial     bool        `json:"partial"`
	// Confidence is 1 for an exact translation, lower for each warning, at most 0.3 when Partial.
	Confidence float64 `json:"confidence"`
}

// Translator converts queries between languages. It must be safe for concurrent use.
type Translator interface {
	// ID is a stable name such as "spl-ppl".
	ID() string
	From() []string // source language ids this translator reads
	To() []string   // target language ids it can write
	Translate(ctx context.Context, req TranslateRequest) (TranslateResult, error)
}

// Registry holds translators. Register is the seam: built in packages call it from init, an extension
// contributed translator calls it when it is activated.
type Registry struct {
	mu   sync.RWMutex
	list []Translator
}

// Default is the process wide registry the built in translators register with (import translate/all).
var Default = &Registry{}

// ErrNoTranslator is returned when no translator handles a language pair.
var ErrNoTranslator = errors.New("no translator for this language pair")

func (r *Registry) Register(t Translator) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, o := range r.list {
		if o.ID() == t.ID() {
			r.list[i] = t
			return
		}
	}
	r.list = append(r.list, t)
}

// Find returns the translator for a language pair.
func (r *Registry) Find(from, to string) (Translator, bool) {
	from, to = Canonical(from), Canonical(to)
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.list {
		if contains(t.From(), from) && contains(t.To(), to) {
			return t, true
		}
	}
	return nil, false
}

// Pairs lists the supported (from, to) pairs sorted, for help text and the coverage matrix.
func (r *Registry) Pairs() [][2]string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out [][2]string
	for _, t := range r.list {
		for _, f := range t.From() {
			for _, to := range t.To() {
				out = append(out, [2]string{f, to})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0]+out[i][1] < out[j][0]+out[j][1] })
	return out
}

// Translate finds the translator for the request and runs it.
func (r *Registry) Translate(ctx context.Context, req TranslateRequest) (TranslateResult, error) {
	if len(req.Text) > MaxTextBytes {
		return TranslateResult{}, fmt.Errorf("query text is %d bytes, the limit is %d", len(req.Text), MaxTextBytes)
	}
	t, ok := r.Find(req.FromLanguage, req.ToLanguage)
	if !ok {
		return TranslateResult{}, fmt.Errorf("%w: %s to %s", ErrNoTranslator, req.FromLanguage, req.ToLanguage)
	}
	req.FromLanguage, req.ToLanguage = Canonical(req.FromLanguage), Canonical(req.ToLanguage)
	res, err := t.Translate(ctx, req)
	if err != nil {
		return res, err
	}
	res.Finish()
	return res, nil
}

// Canonical normalizes language aliases.
func Canonical(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	switch id {
	case "splunk", "splunk-spl":
		return SPL
	case "es", "elasticsearch", "opensearch-dsl", "querydsl":
		return DSL
	case "prometheus", "prom":
		return PromQL
	case "clickhouse-sql", "chsql", "ch":
		return ClickHouse
	}
	return id
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Finish computes Confidence and Partial from the collected warnings and unsupported constructs.
func (r *TranslateResult) Finish() {
	if len(r.Unsupported) > 0 {
		r.Partial = true
	}
	c := 1.0
	for range r.Warnings {
		c *= 0.9
	}
	if c < 0.4 {
		c = 0.4
	}
	if r.Partial {
		c = min(c, 0.3)
		if len(r.Unsupported) > 2 {
			c = 0.1
		}
	}
	r.Confidence = float64(int(c*100+0.5)) / 100
}

// Collector gathers warnings and unsupported constructs with positions computed from the source text.
type Collector struct {
	Src         string
	Warnings    []Warning
	Unsupported []Construct
	seen        map[string]bool
}

func NewCollector(src string) *Collector { return &Collector{Src: src, seen: map[string]bool{}} }

// Pos computes the line and column of a byte offset.
func (c *Collector) Pos(off int) Position { return PosOf(c.Src, off) }

// PosOf computes the 1 based line and column of byte offset off in text.
func PosOf(text string, off int) Position {
	off = max(0, min(off, len(text)))
	line, col := 1, 1
	for i := 0; i < off; i++ {
		if text[i] == '\n' {
			line++
			col = 1
		} else if text[i]&0xC0 != 0x80 {
			col++
		}
	}
	return Position{Offset: off, Line: line, Column: col}
}

// Warn records a warning once per (offset, message).
func (c *Collector) Warn(off, length int, format string, a ...any) {
	if len(c.Warnings) >= MaxReported {
		if len(c.Warnings) == MaxReported {
			c.Warnings = append(c.Warnings, Warning{Message: "further warnings are not listed", Pos: c.Pos(off)})
		}
		return
	}
	m := fmt.Sprintf(format, a...)
	k := fmt.Sprintf("w%d:%s", off, m)
	if c.seen[k] {
		return
	}
	c.seen[k] = true
	c.Warnings = append(c.Warnings, Warning{Message: m, Pos: c.Pos(off), Length: length})
}

// WarnOnce records a warning that is not tied to one place, once per message.
func (c *Collector) WarnOnce(format string, a ...any) {
	m := fmt.Sprintf(format, a...)
	if c.seen["o"+m] {
		return
	}
	c.seen["o"+m] = true
	c.Warnings = append(c.Warnings, Warning{Message: m, Pos: c.Pos(0)})
}

// Unsupp records an unsupported construct. The text shown is the source slice [off, off+length).
func (c *Collector) Unsupp(name string, off, length int, format string, a ...any) {
	if len(c.Unsupported) >= MaxReported {
		return
	}
	off = max(0, min(off, len(c.Src)))
	end := max(off, min(off+length, len(c.Src)))
	txt := strings.TrimSpace(c.Src[off:end])
	if len(txt) > 120 {
		txt = txt[:117] + "..."
	}
	c.Unsupported = append(c.Unsupported, Construct{Name: name, Text: txt, Reason: fmt.Sprintf(format, a...), Pos: c.Pos(off), Length: end - off})
}

// Result assembles a TranslateResult.
func (c *Collector) Result(text, lang string) TranslateResult {
	r := TranslateResult{Text: text, Language: lang, Warnings: c.Warnings, Unsupported: c.Unsupported}
	r.Finish()
	return r
}

// Mapper resolves field names through Hints.
type Mapper struct {
	m       map[string]string
	Time    string
	Body    string
	Dialect string
}

// NewMapper merges the default OTel map for the source language (when asked) with the explicit FieldMap.
func NewMapper(from string, h Hints) *Mapper {
	m := map[string]string{}
	if h.DefaultOTel {
		for k, v := range DefaultFieldMap(from) {
			m[k] = v
		}
	}
	for k, v := range h.FieldMap {
		m[k] = v
	}
	mp := &Mapper{m: m, Time: h.TimeField, Body: h.BodyField, Dialect: h.Dialect}
	if mp.Time == "" {
		mp.Time = "@timestamp"
	}
	if mp.Body == "" {
		mp.Body = "body"
	}
	if mp.Dialect == "" {
		mp.Dialect = "opensearch"
	}
	return mp
}

// Field returns the target name of a source field and whether it was changed.
func (m *Mapper) Field(name string) (string, bool) {
	if v, ok := m.m[name]; ok && v != "" {
		return v, v != name
	}
	return name, false
}

// Mapped reports the number of mappings in use.
func (m *Mapper) Mapped() int { return len(m.m) }

// DefaultFieldMap is a starting point for mapping source names onto OpenTelemetry semantic conventions as they
// are stored by the Nebula demo schema (see docs/DEVDATA.md); override with Hints.FieldMap.
func DefaultFieldMap(from string) map[string]string {
	switch Canonical(from) {
	case SPL:
		return map[string]string{"_raw": "body", "_time": "@timestamp", "host": "host", "log_level": "severity_text", "level": "severity_text",
			"severity": "severity_text", "message": "body", "trace_id": "trace_id", "span_id": "span_id", "service": "service", "app": "service"}
	case Lucene, KQL, DSL:
		return map[string]string{"message": "body", "log.level": "severity_text", "level": "severity_text", "trace.id": "trace_id",
			"span.id": "span_id", "service.name": "service", "host.name": "host", "@timestamp": "@timestamp"}
	case PromQL:
		return map[string]string{"job": "service", "instance": "host", "app": "service", "service_name": "service"}
	case ClickHouse:
		return map[string]string{}
	}
	return map[string]string{}
}
