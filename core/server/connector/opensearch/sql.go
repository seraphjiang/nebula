package opensearch

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
)

// sqlResp covers both dialects: OpenSearch (schema/datarows) and Elasticsearch (columns/rows).
type sqlResp struct {
	Schema   []sqlCol `json:"schema"`
	Columns  []sqlCol `json:"columns"`
	Datarows [][]any  `json:"datarows"`
	Rows     [][]any  `json:"rows"`
	Cursor   string   `json:"cursor"`
}

type sqlCol struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Alias string `json:"alias"`
}

func (r *sqlResp) cols() []sqlCol {
	if len(r.Schema) > 0 {
		return r.Schema
	}
	return r.Columns
}

func (r *sqlResp) rows() [][]any {
	if r.Datarows != nil {
		return r.Datarows
	}
	return r.Rows
}

func sqlType(t string) connector.FieldType {
	switch strings.ToLower(t) {
	case "long", "integer", "int", "short", "byte", "double", "float", "half_float", "scaled_float", "unsigned_long", "bigint", "smallint", "tinyint", "real", "decimal":
		return connector.TypeNumber
	case "keyword", "text", "string", "ip", "varchar", "char":
		return connector.TypeString
	case "boolean", "bool":
		return connector.TypeBool
	case "timestamp", "datetime", "date", "date_nanos":
		return connector.TypeTime
	}
	return connector.TypeJSON
}

// normTime converts OpenSearch's "2024-05-01 12:00:00.123" to RFC 3339; other layouts pass through.
func normTime(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	for _, layout := range []string{"2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05", time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return cx.RFC3339(t)
		}
	}
	return v
}

func (s *session) runSQL(ctx context.Context, q query, limit, maxRows int) ([]connector.Frame, error) {
	if limit == 0 {
		limit = defaultLimit
	}
	var path, closePath string
	switch {
	case q.Type == "sql" && s.cfg.Flavor == "elasticsearch":
		path, closePath = "/_sql", "/_sql/close"
	case q.Type == "sql":
		path, closePath = "/_plugins/_sql", "/_plugins/_sql/close"
	case s.cfg.Flavor == "elasticsearch":
		return nil, cx.Errf(cx.KindUnsupported, "PPL is only available on OpenSearch; use sql or flavor opensearch")
	default:
		path = "/_plugins/_ppl"
	}
	params := map[string][]string{}
	if s.cfg.Flavor == "elasticsearch" {
		params["format"] = []string{"json"}
	}
	reqBody := map[string]any{"query": q.Query}
	if q.Type == "sql" {
		size := s.cfg.PageSize
		if limit < size {
			size = limit
		}
		reqBody["fetch_size"] = size
	}
	var cols []sqlCol
	var rows [][]any
	var cursor string
	first := true
	for first || (cursor != "" && len(rows) < limit) {
		body := reqBody
		if !first {
			body = map[string]any{"cursor": cursor}
		}
		var r sqlResp
		if err := s.call(ctx, http.MethodPost, path, params, body, &r); err != nil {
			return nil, err
		}
		if first {
			cols = r.cols()
		}
		first = false
		rows = append(rows, r.rows()...)
		cursor = r.Cursor
		if q.Type == "ppl" { // PPL has no cursor
			break
		}
	}
	if cursor != "" && closePath != "" {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		_ = s.call(cctx, http.MethodPost, closePath, nil, map[string]any{"cursor": cursor}, nil)
		cancel()
	}
	truncated := cursor != ""
	if len(rows) > limit {
		rows, truncated = rows[:limit], true
	}
	if len(cols) == 0 {
		return nil, cx.Errf(cx.KindUpstream, "response has no schema")
	}
	f := connector.Frame{Name: q.Type, Fields: make([]connector.Field, len(cols)), Values: make([][]any, len(cols))}
	for i, c := range cols {
		name := c.Name
		if c.Alias != "" {
			name = c.Alias
		}
		t := sqlType(c.Type)
		col := make([]any, len(rows))
		for r, row := range rows {
			if i >= len(row) {
				return nil, cx.Errf(cx.KindUpstream, "row %d shorter than schema", r)
			}
			col[r] = row[i]
			if t == connector.TypeTime {
				col[r] = normTime(row[i])
			}
		}
		if t == connector.TypeJSON { // unknown/object types: keep structure, let values decide
			t = inferType(col)
		}
		f.Fields[i] = connector.Field{Name: name, Type: t}
		f.Values[i] = col
	}
	f.Meta = connector.Meta{ExecutedQuery: q.Query, Truncated: truncated}
	if truncated {
		f.Meta.Warnings = []string{fmt.Sprintf("result limited to %d rows", limit)}
	}
	return []connector.Frame{f}, nil
}
