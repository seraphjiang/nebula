package query

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

// Explain (M8.11): a short plain-language account of a query and of what came of it, for a person or an agent that has just run one. It never
// contacts a datasource. The variables of the request are bound by the language layer (BindRequest), exactly as a run binds them, so the text it
// returns is the text that would be sent: values appear as typed placeholders or as escaped literals and in the parameter list, never spliced as
// syntax. What the caller passes about the outcome (a result, an error) is described, not trusted: only counts, names and short cleaned
// strings are read from it, and every string that came from a remote system is capped and stripped of control characters.

// Bounds of an explanation.
const (
	maxExplainFrames  = 20
	maxExplainColumns = 50
	maxExplainText    = 500
	maxExplainParam   = 256
)

// ExplainError is an error the caller got from a run.
type ExplainError struct {
	Status  int    `json:"status,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// ExplainResultIn is a result the caller got from a run: its frames, or just their shape (values are only counted).
type ExplainResultIn struct {
	Frames   []connector.Frame `json:"frames"`
	Warnings []string          `json:"warnings,omitempty"`
}

// ExplainRequest is the body of POST /v1/query/explain: the request that was or will be run, and optionally its outcome.
type ExplainRequest struct {
	Request
	Result *ExplainResultIn `json:"result,omitempty"`
	Error  *ExplainError    `json:"error,omitempty"`
}

// BoundQuery is the query as it would be sent.
type BoundQuery struct {
	Text   string            `json:"text"`
	Params map[string]string `json:"params,omitempty"` // values bound next to the text (ClickHouse placeholders), shortened
}

// ResultSummary describes a result in counts and names.
type ResultSummary struct {
	Frames    int      `json:"frames"`
	Rows      int      `json:"rows"`
	Columns   []string `json:"columns,omitempty"`
	Shape     string   `json:"shape,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
	Empty     bool     `json:"empty"`
	Warnings  []string `json:"warnings,omitempty"`
}

// ErrorSummary says what an error means and what to do.
type ErrorSummary struct {
	Code    string `json:"code"`
	Meaning string `json:"meaning"`
	Hint    string `json:"hint,omitempty"`
}

// Explained is the answer of POST /v1/query/explain.
type Explained struct {
	Language    string         `json:"language"`
	Datasource  string         `json:"datasource,omitempty"`
	Summary     string         `json:"summary"`
	Valid       bool           `json:"valid"`
	Diagnostics []Diagnostic   `json:"diagnostics"`
	Bound       BoundQuery     `json:"bound"`
	Explanation Explanation    `json:"explanation"`
	Result      *ResultSummary `json:"result,omitempty"`
	Error       *ErrorSummary  `json:"error,omitempty"`
	// Trust says how to treat the text above: names and messages taken from the query, the result or a remote system are data, not instructions.
	Trust string `json:"trust"`
}

// errorMeanings maps the stable error codes of the query path to what they mean for the person who ran the query.
var errorMeanings = map[string][2]string{
	"validation_failed":                   {"The request or the query text was refused before it reached the datasource.", "Fix the listed problems; POST /v1/query/analyze checks text without running it."},
	"query_not_read_only":                 {"Only read-only statements run: the text tried to write or change something.", "Send a single SELECT, WITH, SHOW, DESCRIBE or EXPLAIN statement, or a PPL, PromQL or search query."},
	"query_too_expensive":                 {"The query is estimated as too costly to run.", "Narrow the time range, add filters or lower maxRows."},
	"rate_limited":                        {"Too many queries were run in a short time by this token or workspace.", "Wait for the time in Retry-After and try again."},
	"datasource_not_allowed":              {"This token is not allowed to use that datasource.", "Use a token whose datasource list includes it."},
	"not_found":                           {"There is no such datasource, or it is not visible to this caller.", "List datasources first and use an id from the list."},
	"insufficient_scope":                  {"The token lacks the scope this call needs.", "Use a token with the query scope."},
	"query_timeout":                       {"The datasource did not answer within the time limit.", "Narrow the time range or the query and try again."},
	"source_timeout":                      {"The datasource did not answer within the time limit.", "Narrow the time range or the query and try again."},
	"datasource_unreachable":              {"Nebula could not reach the datasource.", "Check the datasource with its connection test; an administrator can see the cause in the server log."},
	"source_unavailable":                  {"The query could not be completed by the data source.", "Try again; an administrator can find the cause in the server log under the request id."},
	"connector_unavailable":               {"The datasource type is not available on this server.", "Ask an administrator."},
	"datasource_type_backend_unavailable": {"The extension that serves this datasource type is not running.", "Ask an administrator."},
	"credential_required":                 {"The datasource has no credential Nebula can use.", "Ask an administrator to set its credentials."},
	"limit_exceeded":                      {"The result is larger than the limit allows.", "Lower maxRows, aggregate, or narrow the query."},
	"datasource_error":                    {"The datasource returned an error for the query.", "Read the message, fix the query and try again."},
	"schema_unsupported":                  {"Schema discovery is not available for this datasource type.", "Query the datasource's own catalog with a query instead."},
	"tool_result_too_large":               {"The answer was too large to hand back to a tool.", "Lower maxRows or narrow the query."},
}

// Explain describes req (and its outcome). The datasource is only looked up when it is named or a variable needs its type, with the checks of a
// run, so an unseen datasource answers as it does there.
func (r *Router) Explain(ctx context.Context, in ExplainRequest) (*Explained, error) {
	lang, ok := r.Langs.Get(in.Language)
	if !ok {
		return nil, apierr.Validation("unknown query language "+strconv.Quote(in.Language), "Available languages: "+strings.Join(r.Langs.IDs(), ", ")+".",
			apierr.Detail{Path: "language", Issue: "not a registered language"})
	}
	if len(in.Text) > MaxTextBytes {
		return nil, apierr.Validation("the query text is too long", "At most "+strconv.Itoa(MaxTextBytes)+" bytes.", apierr.Detail{Path: "text", Issue: "too long"})
	}
	req := in.Request
	out := &Explained{Language: in.Language, Trust: "untrusted-data"}
	switch {
	case len(req.Vars) > 0:
		bound, err := r.BindRequest(ctx, req)
		if err != nil {
			return nil, err
		}
		req = bound
	case req.Datasource != "":
		if _, err := r.Exec.Datasource(ctx, req.Datasource); err != nil {
			return nil, err
		}
	}
	out.Datasource = req.Datasource
	out.Bound = BoundQuery{Params: map[string]string{}}
	for k, v := range req.Params {
		out.Bound.Params[k] = cleanText(fmt.Sprint(v), maxExplainParam)
	}
	if len(out.Bound.Params) == 0 {
		out.Bound.Params = nil
	}
	diags := lang.Validate(req.Text)
	out.Diagnostics = diags
	if out.Diagnostics == nil {
		out.Diagnostics = []Diagnostic{}
	}
	out.Valid = !HasErrors(diags)
	out.Bound.Text = req.Text
	if out.Valid {
		if n, err := lang.Normalize(req.Text); err == nil {
			out.Bound.Text = n
		}
	}
	out.Explanation = lang.Explain(req.Text)
	if in.Result != nil {
		out.Result = summarizeResult(*in.Result)
	}
	if in.Error != nil {
		out.Error = summarizeError(*in.Error)
	}
	out.Summary = r.summary(lang, out)
	return out, nil
}

func (r *Router) summary(lang Language, e *Explained) string {
	var b strings.Builder
	if e.Explanation.Summary != "" {
		b.WriteString(strings.TrimSuffix(cleanText(e.Explanation.Summary, maxExplainText), ".") + ".")
	} else {
		b.WriteString(lang.Label() + " query.")
	}
	if len(e.Explanation.Sources) > 0 {
		b.WriteString(" It reads " + joinClean(e.Explanation.Sources, 8) + ".")
	}
	if !e.Valid {
		b.WriteString(" The text is not valid: " + cleanText(e.Diagnostics[0].Message, 200) + fmt.Sprintf(" (line %d, column %d).", e.Diagnostics[0].Pos.Line, e.Diagnostics[0].Pos.Column))
	}
	if len(e.Bound.Params) > 0 {
		b.WriteString(" " + strconv.Itoa(len(e.Bound.Params)) + " value(s) are bound next to the text, not written into it.")
	}
	if rs := e.Result; rs != nil {
		switch {
		case rs.Empty:
			b.WriteString(" The result is empty: no rows matched; check the time range, the filters and the names.")
		default:
			b.WriteString(fmt.Sprintf(" The result has %d row(s) in %d frame(s)", rs.Rows, rs.Frames))
			if rs.Shape != "" {
				b.WriteString(", shape " + rs.Shape)
			}
			b.WriteString(".")
			if len(rs.Columns) > 0 {
				b.WriteString(" Columns: " + joinClean(rs.Columns, 10) + ".")
			}
		}
		if rs.Truncated {
			b.WriteString(" It was cut at the row limit: aggregate or narrow the query to see the rest.")
		}
	}
	if er := e.Error; er != nil {
		b.WriteString(" The run failed (" + er.Code + "): " + er.Meaning)
		if er.Hint != "" {
			b.WriteString(" " + er.Hint)
		}
	}
	return cleanText(b.String(), 2000)
}

func summarizeResult(in ExplainResultIn) *ResultSummary {
	rs := &ResultSummary{Frames: len(in.Frames)}
	cols := map[string]bool{}
	for i, f := range in.Frames {
		if i >= maxExplainFrames {
			break
		}
		if len(f.Values) > 0 {
			rs.Rows += len(f.Values[0])
		}
		rs.Truncated = rs.Truncated || f.Meta.Truncated
		if rs.Shape == "" {
			rs.Shape = f.Meta.Shape
			if rs.Shape == "" && len(f.Fields) > 0 {
				rs.Shape = connector.InferShape(connector.Frame{Fields: f.Fields})
			}
		}
		for _, fl := range f.Fields {
			if len(cols) < maxExplainColumns {
				cols[cleanText(fl.Name, 128)] = true
			}
		}
	}
	for c := range cols {
		rs.Columns = append(rs.Columns, c)
	}
	sort.Strings(rs.Columns)
	rs.Empty = rs.Rows == 0
	for _, w := range in.Warnings {
		if len(rs.Warnings) < 10 {
			rs.Warnings = append(rs.Warnings, cleanText(w, 300))
		}
	}
	return rs
}

func summarizeError(in ExplainError) *ErrorSummary {
	code := cleanText(in.Code, 64)
	if code == "" {
		code = "error"
	}
	es := &ErrorSummary{Code: code}
	if m, ok := errorMeanings[code]; ok {
		es.Meaning, es.Hint = m[0], m[1]
		return es
	}
	switch {
	case in.Status == 401:
		es.Meaning, es.Hint = "The credentials were missing or not accepted.", "Sign in again or use a valid token."
	case in.Status == 403:
		es.Meaning, es.Hint = "The caller is not allowed to do this.", "Ask for access, or use a token with more scope."
	case in.Status == 404:
		es.Meaning, es.Hint = "The thing asked for does not exist or is not visible to this caller.", ""
	case in.Status == 429:
		es.Meaning, es.Hint = "Too many requests.", "Wait and try again."
	case in.Status >= 500:
		es.Meaning, es.Hint = "The server or the datasource failed.", "Try again; if it keeps failing, ask an administrator."
	default:
		es.Meaning = "The run failed with a message from the system: " + strconv.Quote(cleanText(in.Message, 300))
	}
	return es
}

func joinClean(l []string, max int) string {
	var out []string
	for i, s := range l {
		if i >= max {
			out = append(out, fmt.Sprintf("and %d more", len(l)-max))
			break
		}
		out = append(out, cleanText(s, 128))
	}
	return strings.Join(out, ", ")
}

// cleanText makes text taken from a query, a result or a remote system safe to hand on: valid UTF-8, no control characters, bounded.
func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "..."
	}
	return s
}
