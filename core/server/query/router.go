package query

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

// TimeRange bounds a query. Each side is an RFC 3339 timestamp or a relative time: "now", "now-15m", "now-1d",
// "now-2h30m" (units ms s m h d w).
type TimeRange struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Request is one query for POST /v1/query. Datasource may be empty: the default datasource of a type that accepts
// the language is used.
type Request struct {
	Datasource string         `json:"datasource,omitempty"`
	Language   string         `json:"language"`
	Text       string         `json:"text"`
	TimeRange  *TimeRange     `json:"timeRange,omitempty"`
	Step       string         `json:"step,omitempty"` // promql range: "15s", "1m" or seconds; empty means derive from the range
	Mode       string         `json:"mode,omitempty"` // promql: "range" (default when timeRange is set) or "instant"
	Params     map[string]any `json:"params,omitempty"`
	// Vars are dashboard variable values for $name / ${name} in Text (a string, or an array of strings for a multi value
	// variable). They are bound per language, never spliced as syntax (vars.go).
	Vars    map[string]any `json:"vars,omitempty"`
	MaxRows int            `json:"maxRows,omitempty"`
	// TimeField makes the router apply TimeRange to a language that has no time parameter: for PPL it inserts a
	// where clause on this field after the source command. For SQL on ClickHouse use {from:DateTime64(3)} and
	// {to:DateTime64(3)} in the text instead.
	TimeField string `json:"timeField,omitempty"`
	// Shape asks for a result shape: "" (as the datasource returned, inferred), table, timeseries or trace.
	// trace reads span columns from a table result; TraceColumns maps canonical column names to result columns
	// when they are not the common ones.
	Shape        string            `json:"shape,omitempty"`
	TraceColumns map[string]string `json:"traceColumns,omitempty"`
}

// Result is the answer of POST /v1/query.
type Result struct {
	Frames         []connector.Frame `json:"frames"`
	Warnings       []string          `json:"warnings,omitempty"`
	Language       string            `json:"language"`
	Datasource     string            `json:"datasource"`
	DatasourceType string            `json:"datasourceType"`
	// Text is the normalized query text that was sent (after time range insertion).
	Text string `json:"text"`
}

// DatasourceInfo is what the router needs to know about a datasource.
type DatasourceInfo struct {
	ID        string
	Type      string
	Languages []string // query languages its type accepts
}

// Native is a query in the datasource type's own format, with the shared bounds.
type Native struct {
	Query    json.RawMessage
	From, To time.Time
	MaxRows  int
}

// NativeResult is what an Executor returns.
type NativeResult struct {
	Frames   []connector.Frame
	Warnings []string
}

// Executor is the datasource service as the router sees it. Run must apply the caller's scope, allowlist, row
// cap, timeout, cost guard and audit; datasource.Service does.
type Executor interface {
	Datasource(ctx context.Context, id string) (DatasourceInfo, error)
	// DefaultFor returns the default datasource of a type that accepts language ("" when none).
	DefaultFor(ctx context.Context, language string) (string, error)
	Run(ctx context.Context, id string, n Native) (*NativeResult, error)
}

// Prepared is the input of a Binding: the validated, normalized request.
type Prepared struct {
	Req      Request
	Text     string // normalized, time range already inserted where the language needs it
	From, To time.Time
	Mode     string
}

// Binding turns a prepared request into the native query document of one datasource type for one language.
// Registering a Binding is how a type (built in or from an extension) learns a language.
type Binding struct {
	Type, Language string
	Build          func(p Prepared) (json.RawMessage, error)
}

// Router runs queries by language.
type Router struct {
	Langs    *Registry
	Exec     Executor
	Now      func() time.Time
	bindings map[string]Binding
}

// NewRouter returns a router with the built-in bindings (opensearch ppl and sql, prometheus promql, clickhouse sql).
func NewRouter(exec Executor) *Router {
	r := &Router{Langs: Default, Exec: exec, Now: time.Now, bindings: map[string]Binding{}}
	for _, b := range builtinBindings {
		r.Bind(b)
	}
	return r
}

func (r *Router) Bind(b Binding) { r.bindings[b.Type+"/"+b.Language] = b }

func (r *Router) binding(typ, lang string) (Binding, bool) {
	b, ok := r.bindings[typ+"/"+lang]
	return b, ok
}

// genericBinding is used for a type contributed by an extension that declares the language but ships no Binding:
// the backend receives {"language","text","mode","step","params","timeField","shape"} and must accept it in its querySchema.
func genericBinding(typ, lang string) Binding {
	return Binding{Type: typ, Language: lang, Build: func(p Prepared) (json.RawMessage, error) {
		m := map[string]any{"language": lang, "text": p.Text}
		if p.Mode != "" {
			m["mode"] = p.Mode
		}
		if p.Req.Step != "" {
			m["step"] = p.Req.Step
		}
		if len(p.Req.Params) > 0 {
			m["params"] = p.Req.Params
		}
		if p.Req.TimeField != "" {
			m["timeField"] = p.Req.TimeField
		}
		return json.Marshal(m)
	}}
}

func validationErr(msg, hint, path string, ds []Diagnostic) *apierr.Error {
	var det []apierr.Detail
	for _, d := range ds {
		if d.Severity == "error" {
			det = append(det, apierr.Detail{Path: path, Issue: fmt.Sprintf("line %d, column %d: %s", d.Pos.Line, d.Pos.Column, d.Message)})
		}
	}
	if len(det) > 10 {
		det = det[:10]
	}
	return apierr.Validation(msg, hint, det...)
}

// Run validates, routes and runs one query.
func (r *Router) Run(ctx context.Context, req Request) (*Result, error) {
	lang, ok := r.Langs.Get(req.Language)
	if !ok {
		return nil, apierr.Validation("unknown query language "+strconv.Quote(req.Language), "Available languages: "+strings.Join(r.Langs.IDs(), ", ")+". GET /v1/query-languages lists them.",
			apierr.Detail{Path: "language", Issue: "not a registered language"})
	}
	if len(req.Vars) > 0 {
		var err error
		if req, err = r.BindRequest(ctx, req); err != nil {
			return nil, err
		}
	}
	diags := lang.Validate(req.Text)
	if HasErrors(diags) {
		return nil, validationErr("the query text is not valid "+lang.Label(), "Fix the listed problems. POST /v1/query/analyze checks text without running it.", "text", diags)
	}
	var warns []string
	for _, d := range diags {
		warns = append(warns, fmt.Sprintf("line %d, column %d: %s", d.Pos.Line, d.Pos.Column, d.Message))
	}
	switch req.Shape {
	case "", connector.ShapeTable, connector.ShapeTimeSeries, connector.ShapeTrace:
	default:
		return nil, apierr.Validation("unknown shape "+strconv.Quote(req.Shape), "Use table, timeseries or trace.", apierr.Detail{Path: "shape", Issue: "not a result shape"})
	}
	id := req.Datasource
	if id == "" {
		var err error
		if id, err = r.Exec.DefaultFor(ctx, req.Language); err != nil {
			return nil, err
		}
		if id == "" {
			return nil, apierr.Validation("no datasource given and none is the default for "+lang.Label(),
				"Pass datasource, or create a datasource of a type that accepts "+req.Language+" (GET /v1/datasource-types).",
				apierr.Detail{Path: "datasource", Issue: "required"})
		}
	}
	info, err := r.Exec.Datasource(ctx, id)
	if err != nil {
		return nil, err
	}
	accepts := false
	for _, l := range info.Languages {
		accepts = accepts || l == req.Language
	}
	if !accepts {
		return nil, apierr.Validation("datasource "+id+" ("+info.Type+") does not accept "+lang.Label(),
			"It accepts: "+strings.Join(info.Languages, ", ")+". Use POST /v1/datasources/{id}/query for its native query.",
			apierr.Detail{Path: "language", Issue: "not accepted by datasource type " + info.Type})
	}
	b, ok := r.binding(info.Type, req.Language)
	if !ok {
		b = genericBinding(info.Type, req.Language)
	}
	text, err := lang.Normalize(req.Text)
	if err != nil {
		return nil, apierr.Validation(err.Error(), "")
	}
	now := r.Now()
	var from, to time.Time
	if req.TimeRange != nil {
		if from, err = ParseTime(req.TimeRange.From, now); err != nil {
			return nil, apierr.Validation(err.Error(), "Use RFC 3339 or now-15m style times.", apierr.Detail{Path: "timeRange/from", Issue: err.Error()})
		}
		if to, err = ParseTime(req.TimeRange.To, now); err != nil {
			return nil, apierr.Validation(err.Error(), "Use RFC 3339 or now-15m style times.", apierr.Detail{Path: "timeRange/to", Issue: err.Error()})
		}
		if to.Before(from) {
			return nil, apierr.Validation("timeRange must have from <= to", "", apierr.Detail{Path: "timeRange", Issue: "to is before from"})
		}
	}
	if req.TimeField != "" && !from.IsZero() && req.Language == connector.LangPPL {
		if text, err = PPLTimeFilter(text, req.TimeField, pplTime(from), pplTime(to)); err != nil {
			return nil, apierr.Validation(err.Error(), "")
		}
	} else if req.TimeField != "" && !from.IsZero() && req.Language != connector.LangPPL {
		warns = append(warns, "timeField is only applied to PPL; for "+req.Language+" put the time range in the query")
	}
	mode := req.Mode
	if mode == "" && req.Language == connector.LangPromQL {
		mode = "instant"
		if !from.IsZero() {
			mode = "range"
		}
	}
	if req.Language == connector.LangPromQL && mode != "range" && mode != "instant" {
		return nil, apierr.Validation("mode must be range or instant", "", apierr.Detail{Path: "mode", Issue: "not range or instant"})
	}
	native, err := b.Build(Prepared{Req: req, Text: text, From: from, To: to, Mode: mode})
	if err != nil {
		var ae *apierr.Error
		if asAPI(err, &ae) {
			return nil, ae
		}
		return nil, apierr.Validation(err.Error(), "")
	}
	res, err := r.Exec.Run(ctx, id, Native{Query: native, From: from, To: to, MaxRows: req.MaxRows})
	if err != nil {
		return nil, err
	}
	out := &Result{Frames: res.Frames, Warnings: append(warns, res.Warnings...), Language: req.Language, Datasource: id, DatasourceType: info.Type, Text: text}
	for i := range out.Frames {
		f := &out.Frames[i]
		switch req.Shape {
		case connector.ShapeTrace:
			tf, err := connector.AsTrace(*f, req.TraceColumns)
			if err != nil {
				return nil, apierr.Validation(err.Error(), "Map your columns with traceColumns, e.g. {\"traceId\":\"trace_id\"}, or select the span columns in the query.",
					apierr.Detail{Path: "shape", Issue: "result has no span columns"})
			}
			*f = tf
		case connector.ShapeTable:
			f.Meta.Shape = connector.ShapeTable
		case connector.ShapeTimeSeries:
			f.Meta.Shape = connector.ShapeTimeSeries
			if connector.InferShape(connector.Frame{Fields: f.Fields}) != connector.ShapeTimeSeries {
				return nil, apierr.Validation("the result is not a time series: it needs a time column first and number columns after it",
					"Select a time column and numeric columns, or use shape table.", apierr.Detail{Path: "shape", Issue: "result is not time + numbers"})
			}
		default:
			f.Meta.Shape = connector.InferShape(*f)
		}
		f.Meta.Language = req.Language
		if err := connector.ValidateShape(*f); err != nil {
			out.Warnings = append(out.Warnings, "frame "+strconv.Itoa(i)+": "+err.Error())
		}
	}
	return out, nil
}

func asAPI(err error, target **apierr.Error) bool {
	e, ok := err.(*apierr.Error)
	if ok {
		*target = e
	}
	return ok
}

func pplTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04:05.000")
}

// ParseTime reads an RFC 3339 timestamp or a time relative to now: "now", "now-15m", "now+1h", "now-1d".
func ParseTime(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("a time is required")
	}
	if strings.HasPrefix(s, "now") {
		rest := s[3:]
		if rest == "" {
			return now, nil
		}
		sign := 1
		switch rest[0] {
		case '-':
			sign = -1
		case '+':
		default:
			return time.Time{}, fmt.Errorf("invalid time %q: expected now, now-<duration> or now+<duration>", s)
		}
		d, err := parseDuration(rest[1:])
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid time %q: %v", s, err)
		}
		return now.Add(time.Duration(sign) * d), nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid time %q: want RFC 3339 or now-15m", s)
	}
	return t, nil
}

// parseDuration reads Go style durations plus d (day) and w (week), e.g. 2h30m, 1d, 1w2d.
func parseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("missing duration")
	}
	var total time.Duration
	for s != "" {
		i := 0
		for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
			i++
		}
		if i == 0 {
			return 0, fmt.Errorf("bad duration")
		}
		n, err := strconv.ParseFloat(s[:i], 64)
		if err != nil {
			return 0, err
		}
		j := i
		for j < len(s) && (s[j] < '0' || s[j] > '9') && s[j] != '.' {
			j++
		}
		var unit time.Duration
		switch s[i:j] {
		case "ms":
			unit = time.Millisecond
		case "s":
			unit = time.Second
		case "m":
			unit = time.Minute
		case "h":
			unit = time.Hour
		case "d":
			unit = 24 * time.Hour
		case "w":
			unit = 7 * 24 * time.Hour
		default:
			return 0, fmt.Errorf("unknown unit %q", s[i:j])
		}
		total += time.Duration(n * float64(unit))
		s = s[j:]
	}
	return total, nil
}

// ---- analyze ----

// AnalyzeRequest asks for diagnostics, the normalized text, an explanation and completions for text, without
// running it. Cursor is a byte offset; negative or absent means the end of the text.
type AnalyzeRequest struct {
	Language string          `json:"language"`
	Text     string          `json:"text"`
	Cursor   *int            `json:"cursor,omitempty"`
	Context  CompleteContext `json:"context"`
}

type AnalyzeResult struct {
	Language    string       `json:"language"`
	Valid       bool         `json:"valid"`
	Diagnostics []Diagnostic `json:"diagnostics"`
	Normalized  string       `json:"normalized,omitempty"`
	Explanation Explanation  `json:"explanation"`
	Completions []Completion `json:"completions"`
}

// Analyze runs the language hooks only. It never contacts a datasource.
func (r *Router) Analyze(req AnalyzeRequest) (*AnalyzeResult, error) {
	lang, ok := r.Langs.Get(req.Language)
	if !ok {
		return nil, apierr.Validation("unknown query language "+strconv.Quote(req.Language), "Available languages: "+strings.Join(r.Langs.IDs(), ", "),
			apierr.Detail{Path: "language", Issue: "not a registered language"})
	}
	res := &AnalyzeResult{Language: req.Language, Diagnostics: lang.Validate(req.Text), Completions: []Completion{}}
	res.Valid = !HasErrors(res.Diagnostics)
	if res.Valid {
		res.Normalized, _ = lang.Normalize(req.Text)
	}
	if len(req.Text) <= MaxTextBytes {
		res.Explanation = lang.Explain(req.Text)
		cur := len(req.Text)
		if req.Cursor != nil && *req.Cursor >= 0 {
			cur = min(*req.Cursor, len(req.Text))
		}
		res.Completions = lang.Complete(req.Text, cur, req.Context)
		if res.Completions == nil {
			res.Completions = []Completion{}
		}
	}
	return res, nil
}

// LanguageInfo is one entry of GET /v1/query-languages.
type LanguageInfo struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	DatasourceTypes []string `json:"datasourceTypes"` // types with a binding for it
}

// Languages lists the registered languages and which datasource types have a built-in binding for each.
func (r *Router) Languages() []LanguageInfo {
	out := []LanguageInfo{}
	for _, id := range r.Langs.IDs() {
		l, _ := r.Langs.Get(id)
		li := LanguageInfo{ID: id, Label: l.Label(), DatasourceTypes: []string{}}
		for _, b := range r.bindings {
			if b.Language == id {
				li.DatasourceTypes = append(li.DatasourceTypes, b.Type)
			}
		}
		sort.Strings(li.DatasourceTypes)
		out = append(out, li)
	}
	return out
}

// BindRequest resolves the datasource (the same checks as the run itself), binds req.Vars into req.Text and req.Params and
// returns the request without Vars. Run does it itself; a caller that hands the request to another runner (the query
// engine) binds first, so no runner ever sees a variable reference with its values left over.
func (r *Router) BindRequest(ctx context.Context, req Request) (Request, error) {
	if _, ok := r.Langs.Get(req.Language); !ok {
		return req, apierr.Validation("unknown query language "+strconv.Quote(req.Language), "Available languages: "+strings.Join(r.Langs.IDs(), ", ")+". GET /v1/query-languages lists them.", apierr.Detail{Path: "language", Issue: "not a registered language"})
	}
	vars, err := ParseVars(req.Vars)
	if err != nil {
		return req, varsError(err)
	}
	if req.Datasource == "" {
		if req.Datasource, err = r.Exec.DefaultFor(ctx, req.Language); err != nil {
			return req, err
		}
		if req.Datasource == "" {
			return req, apierr.Validation("no datasource given and none is the default for "+req.Language, "Pass datasource.", apierr.Detail{Path: "datasource", Issue: "required"})
		}
	}
	info, err := r.Exec.Datasource(ctx, req.Datasource)
	if err != nil {
		return req, err
	}
	text, params, err := BindVars(req.Language, info.Type, req.Text, vars)
	if err != nil {
		return req, varsError(err)
	}
	merged := make(map[string]any, len(req.Params)+len(params))
	for k, v := range req.Params {
		merged[k] = v
	}
	req.Params = merged
	for k, v := range params {
		if _, dup := req.Params[k]; dup {
			return req, varsError(fmt.Errorf("params.%s is reserved for variables", k))
		}
		req.Params[k] = v
	}
	req.Text, req.Vars = text, nil
	return req, nil
}
