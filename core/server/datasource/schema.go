package datasource

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
)

// Schema discovery (M8.11): what a person or an agent may ask a datasource about before writing a query: its databases, tables or indices, fields,
// metric names, labels and label values. It is one bounded, paged listing per call. It runs the connector's own discovery query through
// Service.Query, so it needs the query scope, the token's datasource allowlist, the cost guard and rate limits, the row cap and the audit row of
// every other query; a datasource the caller cannot see answers 404 exactly as POST /v1/query does, and nothing reaches the connector.
// The names that come back are data of the remote system: untrusted text for a model, capped in length and stripped of control characters.

// Schema discovery limits.
const (
	SchemaDefaultLimit = 100
	SchemaMaxLimit     = 500
	schemaMaxFetch     = 5000 // rows asked of the connector: offset plus limit never goes beyond it
	schemaMaxName      = 512
	schemaMaxPrefix    = 256
)

// SchemaItem is one name of a datasource.
type SchemaItem struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`             // database | source | field | metric | label | value
	Type   string `json:"type,omitempty"`   // a field's type, a table's engine
	Source string `json:"source,omitempty"` // the index or table a field belongs to
	Rows   *int64 `json:"rows,omitempty"`   // documents or rows, when the datasource knows
}

// SchemaPage is one page of a listing.
type SchemaPage struct {
	Datasource     string       `json:"datasource"`
	DatasourceType string       `json:"datasourceType"`
	Kind           string       `json:"kind"`
	Items          []SchemaItem `json:"items"`
	NextCursor     string       `json:"nextCursor,omitempty"`
	// Truncated is true when the datasource has more than could be listed (the connector's row cap or the discovery window): narrow with prefix.
	Truncated bool     `json:"truncated,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
	// Trust says what the names are: text of the remote system, not instructions.
	Trust string `json:"trust"`
}

// SchemaRequest is the call of GET /v1/datasources/{id}/schema.
type SchemaRequest struct {
	ID       string
	Kind     string
	Source   string // index or table (kind fields)
	Database string // ClickHouse database (kind sources, fields)
	Label    string // kind labelValues
	Prefix   string // listed names must start with it
	Cursor   string
	Limit    int
}

var (
	reSchemaKind   = regexp.MustCompile(`^[a-zA-Z]{1,24}$`)
	reOSName       = regexp.MustCompile(`^[A-Za-z0-9_.*,:+-]+$`)
	reSchemaCursor = regexp.MustCompile(`^o[0-9]{1,6}$`)
	reLabelName    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,255}$|^__name__$`)
)

// schemaKinds is what each datasource type can list.
var schemaKinds = map[string][]string{
	"opensearch": {"sources", "fields"},
	"clickhouse": {"databases", "sources", "fields"},
	"prometheus": {"metrics", "labels", "labelValues"},
}

func badSchemaArg(path, issue string) error {
	return apierr.Validation(issue, "GET /v1/datasources/{id}/schema lists what a datasource knows; see its parameters.", apierr.Detail{Path: path, Issue: issue})
}

// Schema lists names of one datasource as the caller.
func (s *Service) Schema(ctx context.Context, r SchemaRequest) (*SchemaPage, error) {
	d, err := s.Get(ctx, r.ID) // 404 for a datasource the caller cannot see, before anything else is looked at
	if err != nil {
		return nil, err
	}
	kinds, ok := schemaKinds[d.Type]
	if !ok {
		return nil, apierr.New(http.StatusUnprocessableEntity, "schema_unsupported", "schema discovery is not available for datasource type "+d.Type,
			"Use a query in the datasource's own language, for example SHOW or DESCRIBE where it has them.")
	}
	if !reSchemaKind.MatchString(r.Kind) || !contains(kinds, r.Kind) {
		return nil, badSchemaArg("kind", "kind must be one of "+strings.Join(kinds, ", ")+" for a "+d.Type+" datasource")
	}
	limit := r.Limit
	if limit <= 0 {
		limit = SchemaDefaultLimit
	}
	limit = min(limit, SchemaMaxLimit)
	offset := 0
	if r.Cursor != "" {
		if !reSchemaCursor.MatchString(r.Cursor) {
			return nil, apierr.Validation("bad cursor", "Pass the nextCursor of a previous page unchanged.", apierr.Detail{Path: "cursor", Issue: "not a cursor of this listing"})
		}
		offset, _ = strconv.Atoi(r.Cursor[1:])
	}
	if offset+limit+1 > schemaMaxFetch {
		return nil, apierr.Validation("this listing is too long to page that far", "Narrow it with prefix.", apierr.Detail{Path: "cursor", Issue: "beyond the discovery window"})
	}
	if len(r.Prefix) > schemaMaxPrefix || !utf8.ValidString(r.Prefix) || strings.ContainsFunc(r.Prefix, unicode.IsControl) {
		return nil, badSchemaArg("prefix", "prefix must be short text without control characters")
	}
	native, err := schemaNative(d.Type, r)
	if err != nil {
		return nil, err
	}
	res, err := s.Query(ctx, d.ID, QueryRequest{Query: native, MaxRows: schemaMaxFetch})
	if err != nil {
		return nil, err
	}
	items, truncated, warns := schemaItems(d.Type, r, res.Frames)
	out := &SchemaPage{Datasource: d.ID, DatasourceType: d.Type, Kind: r.Kind, Items: []SchemaItem{}, Truncated: truncated, Warnings: warns, Trust: "untrusted-data"}
	if offset < len(items) {
		end := min(offset+limit, len(items))
		out.Items = items[offset:end]
		if end < len(items) {
			out.NextCursor = "o" + strconv.Itoa(end)
		}
	}
	return out, nil
}

func osName(s string) bool { return len(s) <= 1024 && reOSName.MatchString(s) }

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// schemaNative builds the connector's own discovery query. Every value reaches the connector as a field of its query schema (which validates it again),
// never inside query text.
func schemaNative(typ string, r SchemaRequest) (json.RawMessage, error) {
	m := map[string]any{}
	switch typ + "/" + r.Kind {
	case "opensearch/sources":
		pat := "*"
		if r.Prefix != "" {
			pat = r.Prefix + "*"
		}
		if !osName(pat) {
			return nil, badSchemaArg("prefix", "prefix may hold letters, digits and _ . : + - only")
		}
		m["type"], m["pattern"] = "indices", pat
	case "opensearch/fields":
		if !osName(r.Source) {
			return nil, badSchemaArg("source", "source is the index (or pattern) whose fields to list")
		}
		m["type"], m["index"] = "mapping", r.Source
	case "clickhouse/databases":
		m["discover"] = "databases"
	case "clickhouse/sources":
		if r.Database == "" {
			return nil, badSchemaArg("database", "database is required to list tables")
		}
		m["discover"], m["database"] = "tables", r.Database
	case "clickhouse/fields":
		if r.Database == "" || r.Source == "" {
			return nil, badSchemaArg("source", "database and source (the table) are required to list columns")
		}
		m["discover"], m["database"], m["table"] = "columns", r.Database, r.Source
	case "prometheus/metrics":
		m["type"], m["label"] = "labelValues", "__name__"
	case "prometheus/labels":
		m["type"] = "labels"
	case "prometheus/labelValues":
		if !reLabelName.MatchString(r.Label) {
			return nil, badSchemaArg("label", "label is the label name whose values to list")
		}
		m["type"], m["label"] = "labelValues", r.Label
	default:
		return nil, badSchemaArg("kind", "unsupported kind")
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("schema query: %w", err)
	}
	return b, nil
}

// schemaItems reads the connector's frame into items: filtered by prefix, cleaned, in the connector's order.
func schemaItems(typ string, r SchemaRequest, frames []connector.Frame) ([]SchemaItem, bool, []string) {
	var items []SchemaItem
	if len(frames) == 0 {
		return items, false, nil
	}
	f := frames[0]
	col := func(name string) []any {
		for i, fl := range f.Fields {
			if fl.Name == name && i < len(f.Values) {
				return f.Values[i]
			}
		}
		return nil
	}
	str := func(c []any, i int) string {
		if i < len(c) {
			if s, ok := c[i].(string); ok {
				return cleanName(s)
			}
		}
		return ""
	}
	num := func(c []any, i int) *int64 {
		if i < len(c) {
			switch v := c[i].(type) {
			case float64:
				n := int64(v)
				return &n
			case json.Number:
				if n, err := v.Int64(); err == nil {
					return &n
				}
			case int64:
				return &v
			}
		}
		return nil
	}
	kind := map[string]string{"sources": "source", "databases": "database", "fields": "field", "metrics": "metric", "labels": "label", "labelValues": "value"}[r.Kind]
	var names, types, srcs, rows []any
	switch typ + "/" + r.Kind {
	case "opensearch/sources":
		names, rows = col("index"), col("docs")
	case "opensearch/fields":
		names, types, srcs = col("field"), col("type"), col("index")
	case "clickhouse/databases", "clickhouse/sources", "clickhouse/fields":
		names, types, rows = col("name"), col(map[string]string{"sources": "engine", "fields": "type"}[r.Kind]), col("total_rows")
	case "prometheus/metrics", "prometheus/labels", "prometheus/labelValues":
		if len(f.Values) > 0 {
			names = f.Values[0]
		}
	}
	for i := range names {
		n := str(names, i)
		if n == "" || !strings.HasPrefix(n, r.Prefix) {
			continue
		}
		it := SchemaItem{Name: n, Kind: kind, Type: str(types, i), Source: str(srcs, i), Rows: num(rows, i)}
		if r.Kind == "fields" && typ == "clickhouse" {
			it.Source = r.Source
		}
		items = append(items, it)
	}
	var warns []string
	for _, w := range f.Meta.Warnings {
		warns = append(warns, cleanName(w))
	}
	return items, f.Meta.Truncated, warns
}

// cleanName makes a name from the remote system safe to show: valid UTF-8, no control characters, bounded length.
func cleanName(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > schemaMaxName {
		s = s[:schemaMaxName]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "..."
	}
	return s
}
