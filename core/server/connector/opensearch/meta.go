package opensearch

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"

	"nebula.dev/nebula/core/server/connector"
)

// runIndices lists indices matching a pattern (index pattern listing).
func (s *session) runIndices(ctx context.Context, q query, maxRows int) ([]connector.Frame, error) {
	pattern := q.Pattern
	if pattern == "" {
		pattern = "*"
	}
	var raw []map[string]string
	params := url.Values{"format": {"json"}, "bytes": {"b"}, "h": {"index,health,status,pri,rep,docs.count,store.size"}}
	var warn []string
	err := s.call(ctx, http.MethodGet, "/_cat/indices/"+pattern, params, nil, &raw)
	if err != nil && s.aoss() && unsupportedHere(err) {
		// a collection may not take the column and unit options: ask for its own default columns
		err = s.call(ctx, http.MethodGet, "/_cat/indices/"+pattern, url.Values{"format": {"json"}}, nil, &raw)
	}
	if err != nil && s.aoss() && unsupportedHere(err) {
		// and may not offer _cat/indices at all: list the names from the mappings, without sizes or counts
		names, merr := s.indexNamesFromMapping(ctx, pattern)
		if merr != nil {
			return nil, err
		}
		raw = names
		warn = []string{"this collection does not offer _cat/indices: the list is built from _mapping and has no health, shard, document or size columns"}
		err = nil
	}
	if err != nil {
		return nil, err
	}
	sort.Slice(raw, func(i, j int) bool { return raw[i]["index"] < raw[j]["index"] })
	truncated := false
	if len(raw) > maxRows {
		raw, truncated = raw[:maxRows], true
	}
	num := func(m map[string]string, k string) any {
		if f, err := strconv.ParseFloat(m[k], 64); err == nil {
			return f
		}
		return nil
	}
	f := connector.Frame{Name: "indices", Fields: []connector.Field{
		{Name: "index", Type: connector.TypeString}, {Name: "health", Type: connector.TypeString}, {Name: "status", Type: connector.TypeString},
		{Name: "primaries", Type: connector.TypeNumber}, {Name: "replicas", Type: connector.TypeNumber},
		{Name: "docs", Type: connector.TypeNumber}, {Name: "storeBytes", Type: connector.TypeNumber, Unit: "bytes"}},
		Values: make([][]any, 7)}
	for _, m := range raw {
		f.Values[0] = append(f.Values[0], m["index"])
		f.Values[1] = append(f.Values[1], m["health"])
		f.Values[2] = append(f.Values[2], m["status"])
		f.Values[3] = append(f.Values[3], num(m, "pri"))
		f.Values[4] = append(f.Values[4], num(m, "rep"))
		f.Values[5] = append(f.Values[5], num(m, "docs.count"))
		f.Values[6] = append(f.Values[6], num(m, "store.size"))
	}
	for i := range f.Values {
		if f.Values[i] == nil {
			f.Values[i] = []any{}
		}
	}
	f.Meta = connector.Meta{ExecutedQuery: "GET /_cat/indices/" + pattern, Truncated: truncated, Warnings: warn}
	return []connector.Frame{f}, nil
}

type mappingNode struct {
	Type       string                 `json:"type"`
	Properties map[string]mappingNode `json:"properties"`
	Fields     map[string]mappingNode `json:"fields"` // multi-fields, e.g. title.keyword
}

// runMapping discovers fields: one row per (index, field path, type), including multi-fields.
func (s *session) runMapping(ctx context.Context, q query, maxRows int) ([]connector.Frame, error) {
	var resp map[string]struct {
		Mappings mappingNode `json:"mappings"`
	}
	if err := s.call(ctx, http.MethodGet, "/"+q.Index+"/_mapping", nil, nil, &resp); err != nil {
		return nil, err
	}
	var idx, field, typ []any
	names := make([]string, 0, len(resp))
	for n := range resp {
		names = append(names, n)
	}
	sort.Strings(names)
	truncated := false
	var walk func(index, prefix string, props map[string]mappingNode)
	walk = func(index, prefix string, props map[string]mappingNode) {
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			n, path := props[k], prefix+k
			if len(idx) >= maxRows {
				truncated = true
				return
			}
			t := n.Type
			if t == "" && n.Properties != nil {
				t = "object"
			}
			idx, field, typ = append(idx, index), append(field, path), append(typ, t)
			walk(index, path+".", n.Fields)
			walk(index, path+".", n.Properties)
		}
	}
	for _, n := range names {
		walk(n, "", resp[n].Mappings.Properties)
	}
	if idx == nil {
		idx, field, typ = []any{}, []any{}, []any{}
	}
	return []connector.Frame{{Name: "mapping",
		Fields: []connector.Field{{Name: "index", Type: connector.TypeString}, {Name: "field", Type: connector.TypeString}, {Name: "type", Type: connector.TypeString}},
		Values: [][]any{idx, field, typ},
		Meta:   connector.Meta{ExecutedQuery: "GET /" + q.Index + "/_mapping", Truncated: truncated}}}, nil
}

// indexNamesFromMapping lists the index names a pattern matches from GET /<pattern>/_mapping (the one discovery call a collection always offers).
func (s *session) indexNamesFromMapping(ctx context.Context, pattern string) ([]map[string]string, error) {
	var resp map[string]json.RawMessage
	if err := s.call(ctx, http.MethodGet, "/"+pattern+"/_mapping", nil, nil, &resp); err != nil {
		return nil, err
	}
	out := make([]map[string]string, 0, len(resp))
	for n := range resp {
		out = append(out, map[string]string{"index": n})
	}
	return out, nil
}
