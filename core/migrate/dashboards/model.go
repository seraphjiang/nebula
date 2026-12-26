// Package dashboards holds what the dashboard importers (grafana, osd, splunk sub packages) share: the Nebula
// dashboard document they produce (the format of extensions/dashboards, see extensions/_shared/src/models.ts),
// the conversion session that translates queries through the translator seam and fills the report, and layout
// helpers. An importer lives in its own package and implements migrate.DashboardImporter.
//
// The document follows the dashboards extension exactly and extends it only additively:
//
//	panel.vizHint      the source visualization when Nebula has no equal (bar, pie, gauge, heatmap, logs, bar-gauge)
//	panel.description  the source panel description
//	panel.options      unit, min, max, stack and similar settings of the source (not interpreted by Nebula yet)
//	panel.migration    {source, originalType, language, original, status, notes, extraQueries}
//	dashboard.variables      template variables of the source ({name,label,type,query,options,default,multi})
//	dashboard.datasources    the named datasource placeholders that must be bound ({name, kind, placeholder})
//	dashboard.migration      {source, sourceId, skipped: [{title, type, reason, query}]}
//
// A datasource reference is the string "placeholder:<name>": bind it to a real datasource id before the
// dashboard is opened. Panels with a query that cannot be translated are not emitted; they are listed in
// dashboard.migration.skipped with the reason and the original query.
package dashboards

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"nebula.dev/nebula/core/migrate"
)

const (
	ExportKind    = "nebula.dashboard"
	SchemaVersion = 1
	Cols          = 12
	Placeholder   = "placeholder:"
)

// Range is the time range of a dashboard or panel ("now-6h", "now", or RFC 3339).
type Range struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type Panel struct {
	ID           string         `json:"id"`
	Title        string         `json:"title"`
	DatasourceID string         `json:"datasourceId"`
	Query        map[string]any `json:"query"`
	Viz          string         `json:"viz"` // timeseries | table | stat
	X            int            `json:"x"`
	Y            int            `json:"y"`
	W            int            `json:"w"`
	H            int            `json:"h"`
	TimeRange    *Range         `json:"timeRange,omitempty"`
	MaxRows      int            `json:"maxRows,omitempty"`

	VizHint     string          `json:"vizHint,omitempty"`
	Description string          `json:"description,omitempty"`
	Options     map[string]any  `json:"options,omitempty"`
	Migration   *PanelMigration `json:"migration,omitempty"`
}

type PanelMigration struct {
	Source       string           `json:"source"`
	OriginalType string           `json:"originalType,omitempty"`
	Language     string           `json:"language,omitempty"`
	Original     string           `json:"original,omitempty"`
	Status       string           `json:"status"` // converted | converted-with-warnings
	Notes        []string         `json:"notes,omitempty"`
	ExtraQueries []map[string]any `json:"extraQueries,omitempty"`
}

type Variable struct {
	Name    string   `json:"name"`
	Label   string   `json:"label,omitempty"`
	Type    string   `json:"type"`
	Query   string   `json:"query,omitempty"`
	Options []string `json:"options,omitempty"`
	Default string   `json:"default,omitempty"`
	Multi   bool     `json:"multi,omitempty"`
}

type DatasourceRef struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`   // nebula datasource type: opensearch | prometheus | clickhouse
	Source      string `json:"source"` // type name in the source system
	Placeholder string `json:"placeholder"`
}

type Skipped struct {
	Title  string `json:"title"`
	Type   string `json:"type,omitempty"`
	Reason string `json:"reason"`
	Query  string `json:"query,omitempty"`
}

type DashMigration struct {
	Source   string    `json:"source"`
	SourceID string    `json:"sourceId,omitempty"`
	Skipped  []Skipped `json:"skipped,omitempty"`
}

type Dashboard struct {
	ID          string          `json:"id"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	TimeRange   Range           `json:"timeRange"`
	Panels      []Panel         `json:"panels"`
	UpdatedAt   string          `json:"updatedAt"`
	Variables   []Variable      `json:"variables,omitempty"`
	Datasources []DatasourceRef `json:"datasources,omitempty"`
	Migration   *DashMigration  `json:"migration,omitempty"`
}

// Envelope is the export file format of one dashboard.
func (d Dashboard) Envelope() (json.RawMessage, error) {
	return json.MarshalIndent(map[string]any{"kind": ExportKind, "schemaVersion": SchemaVersion, "dashboard": d}, "", "  ")
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// StableID derives a storage safe id from a title and a source id: the same input always gives the same id.
func StableID(title, sourceID string) string {
	slug := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 24 {
		slug = strings.Trim(slug[:24], "-")
	}
	h := sha1.Sum([]byte(title + "\x00" + sourceID))
	suffix := hex.EncodeToString(h[:])[:6]
	if slug == "" {
		return suffix
	}
	return slug + "-" + suffix
}

// Session converts one dashboard: it translates queries through the engine's translator seam and records the
// outcome of every panel in the report.
type Session struct {
	Ctx    context.Context
	Req    migrate.ImportRequest
	Rep    *migrate.Report
	Source string // grafana | opensearch-dashboards | splunk
	Dash   *Dashboard

	nextPanel int
	dsSeen    map[string]bool
}

// NewSession starts a dashboard.
func NewSession(ctx context.Context, req migrate.ImportRequest, rep *migrate.Report, source, title, sourceID string) *Session {
	now := req.Options["now"]
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	s := &Session{Ctx: ctx, Req: req, Rep: rep, Source: source, dsSeen: map[string]bool{}}
	s.Dash = &Dashboard{ID: StableID(title, sourceID), Name: strings.TrimSpace(title), TimeRange: Range{From: "now-6h", To: "now"}, UpdatedAt: now,
		Panels: []Panel{}, Migration: &DashMigration{Source: source, SourceID: sourceID}}
	if s.Dash.Name == "" {
		s.Dash.Name = "Imported dashboard"
	}
	return s
}

func (s *Session) path(panel string) string {
	if panel == "" {
		return "dashboard:" + s.Dash.Name
	}
	return "dashboard:" + s.Dash.Name + "/panel:" + panel
}

// Hints builds the translator hints from the import options: "hint.<key>" options are passed through
// (hint.index, hint.timeField, hint.field.<source name>=<otel name>, hint.metric.<name>=...), and the OTel default
// field map is on unless hint.defaultOtel=false.
func (s *Session) Hints(extra map[string]string) map[string]string {
	h := map[string]string{"defaultOtel": "true"}
	for k, v := range s.Req.Options {
		if rest, ok := strings.CutPrefix(k, "hint."); ok {
			h[rest] = v
		}
	}
	for k, v := range extra {
		if _, set := h[k]; !set {
			h[k] = v
		}
	}
	return h
}

// Translated is the outcome of one query translation.
type Translated struct {
	Text  string
	Notes []string // approximations
	OK    bool     // false: not translated, Reason says why
	Why   string
}

// Translate runs a query through the registered translators.
func (s *Session) Translate(from, to, text string, hints map[string]string) Translated {
	if s.Req.Translate == nil {
		return Translated{Why: "no translator is available"}
	}
	r, err := s.Req.Translate(s.Ctx, migrate.TranslateRequest{Text: text, From: from, To: to, Hints: hints})
	if err != nil {
		return Translated{Why: err.Error()}
	}
	t := Translated{Text: r.Text, OK: true}
	var why []string
	for _, it := range r.Report.Items {
		switch it.Status {
		case migrate.StatusApproximate:
			t.Notes = append(t.Notes, it.Message)
		case migrate.StatusUnsupported:
			why = append(why, strings.TrimSpace(it.Path+" "+it.Message))
		}
	}
	if len(why) > 0 || strings.TrimSpace(r.Text) == "" {
		t.OK = false
		t.Why = strings.Join(why, "; ")
		if t.Why == "" {
			t.Why = "nothing was translated"
		}
	}
	return t
}

// Datasource registers a named placeholder and returns the panel reference.
func (s *Session) Datasource(name, kind, source string) string {
	if name == "" {
		name = kind
	}
	ref := Placeholder + SafeName(name)
	if !s.dsSeen[ref] {
		s.dsSeen[ref] = true
		s.Dash.Datasources = append(s.Dash.Datasources, DatasourceRef{Name: name, Kind: kind, Source: source, Placeholder: ref})
	}
	return ref
}

var safeRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// SafeName makes a name usable inside an id.
func SafeName(n string) string {
	n = strings.Trim(safeRe.ReplaceAllString(n, "-"), "-")
	if n == "" {
		return "default"
	}
	return n
}

// AddPanel appends a converted panel and records it in the report. notes are approximations (the panel is then
// reported "converted with warnings").
func (s *Session) AddPanel(p Panel, notes []string) {
	s.nextPanel++
	if p.ID == "" {
		p.ID = fmt.Sprintf("p%d", s.nextPanel)
	}
	if p.Migration == nil {
		p.Migration = &PanelMigration{Source: s.Source}
	}
	p.Migration.Notes = append(p.Migration.Notes, notes...)
	p.Migration.Status = "converted"
	if len(p.Migration.Notes) > 0 {
		p.Migration.Status = "converted-with-warnings"
	}
	p = Fit(p)
	s.Dash.Panels = append(s.Dash.Panels, p)
	if len(p.Migration.Notes) == 0 {
		s.Rep.Add(s.path(p.Title), migrate.StatusExact, "converted")
		return
	}
	s.Rep.Add(s.path(p.Title), migrate.StatusApproximate, strings.Join(p.Migration.Notes, "; "))
}

// Skip records a panel that was not converted.
func (s *Session) Skip(title, typ, reason, query string) {
	s.Dash.Migration.Skipped = append(s.Dash.Migration.Skipped, Skipped{Title: title, Type: typ, Reason: reason, Query: query})
	msg := "skipped: " + reason
	if query != "" {
		q := query
		if len(q) > 200 {
			q = q[:200] + "..."
		}
		msg += " (original query: " + q + ")"
	}
	s.Rep.Add(s.path(title), migrate.StatusUnsupported, msg)
}

// Finish adds the dashboard summary item and returns the document.
func (s *Session) Finish() json.RawMessage {
	conv, warn := 0, 0
	for _, p := range s.Dash.Panels {
		conv++
		if p.Migration != nil && p.Migration.Status == "converted-with-warnings" {
			warn++
		}
	}
	skipped := len(s.Dash.Migration.Skipped)
	status := migrate.StatusExact
	state := "converted"
	switch {
	case conv == 0 && skipped > 0:
		status, state = migrate.StatusUnsupported, "skipped"
	case skipped > 0 || warn > 0:
		status, state = migrate.StatusApproximate, "converted-with-warnings"
	}
	s.Rep.Add(s.path(""), status, fmt.Sprintf("%s: %d panels converted (%d with warnings), %d skipped", state, conv, warn, skipped))
	b, _ := s.Dash.Envelope()
	return b
}

// Summary is one dashboard line of a report.
type Summary struct {
	Dashboard string `json:"dashboard"`
	State     string `json:"state"` // converted | converted-with-warnings | skipped
	Message   string `json:"message"`
}

// Summarize extracts the per dashboard result lines from a report.
func Summarize(rep migrate.Report) []Summary {
	var out []Summary
	for _, it := range rep.Items {
		rest, ok := strings.CutPrefix(it.Path, "dashboard:")
		if !ok || strings.Contains(rest, "/panel:") || strings.HasSuffix(rest, "/variables") {
			continue
		}
		state := "converted"
		switch it.Status {
		case migrate.StatusApproximate:
			state = "converted-with-warnings"
		case migrate.StatusUnsupported:
			state = "skipped"
		}
		out = append(out, Summary{Dashboard: rest, State: state, Message: it.Message})
	}
	return out
}
