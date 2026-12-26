package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
)

type hit struct {
	Index  string           `json:"_index"`
	ID     string           `json:"_id"`
	Source map[string]any   `json:"_source"`
	Fields map[string][]any `json:"fields"`
	Sort   []any            `json:"sort"`
}

type searchResp struct {
	ScrollID string `json:"_scroll_id"`
	TimedOut bool   `json:"timed_out"`
	Shards   struct {
		Failed int `json:"failed"`
		Total  int `json:"total"`
	} `json:"_shards"`
	Hits struct {
		Total json.RawMessage `json:"total"`
		Hits  []hit           `json:"hits"`
	} `json:"hits"`
	Aggregations map[string]any `json:"aggregations"`
}

// total accepts both {"value":N,"relation":"eq"} (7.x+/OpenSearch) and a bare number (6.x).
func (r *searchResp) total() int {
	var t struct {
		Value int `json:"value"`
	}
	if json.Unmarshal(r.Hits.Total, &t) == nil && t.Value > 0 {
		return t.Value
	}
	var n int
	_ = json.Unmarshal(r.Hits.Total, &n)
	return n
}

func (s *session) runDSL(ctx context.Context, q query, limit, maxRows int, req connector.Request) ([]connector.Frame, error) {
	body := map[string]any{}
	for k, v := range q.Body {
		body[k] = v
	}
	_, hasAggs := body["aggs"]
	if _, ok := body["aggregations"]; ok {
		hasAggs = true
	}
	wantHits := !hasAggs || (q.Limit != nil && *q.Limit > 0)
	if !wantHits {
		limit = 0
	}
	// Time range from the request is not injected: DSL carries its own range filters.
	mode := q.Pagination
	if mode == "" || mode == "auto" {
		mode = "none"
		if limit > s.cfg.PageSize {
			mode = "searchAfter"
		}
	}
	if _, ok := body["from"]; ok && mode != "none" {
		return nil, cx.Errf(cx.KindBadRequest, "body.from cannot be combined with %s pagination; use 'limit'", mode)
	}
	if _, ok := body["search_after"]; ok {
		return nil, cx.Errf(cx.KindBadRequest, "body.search_after is managed by the connector; remove it")
	}
	if mode == "searchAfter" {
		if _, ok := body["sort"]; !ok {
			body["sort"] = []any{map[string]any{"_doc": "asc"}}
		}
	}
	delete(body, "size")
	path := "/" + q.Index + "/_search"
	exec, _ := json.Marshal(body)

	var hits []hit
	var aggs map[string]any
	var total int
	var warns []string
	note := func(r *searchResp) {
		if r.TimedOut {
			warns = append(warns, "upstream search timed out; results are partial")
		}
		if r.Shards.Failed > 0 {
			warns = append(warns, fmt.Sprintf("%d of %d shards failed; results are partial", r.Shards.Failed, r.Shards.Total))
		}
	}
	page := func(want int) int {
		if want > s.cfg.PageSize {
			return s.cfg.PageSize
		}
		return want
	}

	switch mode {
	case "none", "searchAfter":
		first := true
		for first || len(hits) < limit {
			size := page(limit - len(hits))
			if first && limit == 0 {
				size = 0
			}
			body["size"] = size
			var r searchResp
			if err := s.call(ctx, http.MethodPost, path, nil, body, &r); err != nil {
				return nil, err
			}
			note(&r)
			if first {
				aggs, total = r.Aggregations, r.total()
				delete(body, "aggs")
				delete(body, "aggregations")
			}
			first = false
			hits = append(hits, r.Hits.Hits...)
			if len(r.Hits.Hits) < size || size == 0 || mode == "none" {
				break
			}
			last := r.Hits.Hits[len(r.Hits.Hits)-1].Sort
			if len(last) == 0 {
				return nil, cx.Errf(cx.KindBadRequest, "hits carry no sort values; search_after needs a 'sort' in body")
			}
			body["search_after"] = last
		}
	case "scroll":
		params := url.Values{"scroll": {"1m"}}
		body["size"] = page(limit)
		var r searchResp
		if err := s.call(ctx, http.MethodPost, path, params, body, &r); err != nil {
			return nil, err
		}
		note(&r)
		aggs, total = r.Aggregations, r.total()
		scrollID := r.ScrollID
		defer func() {
			if scrollID == "" {
				return
			}
			cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = s.call(cctx, http.MethodDelete, "/_search/scroll", nil, map[string]any{"scroll_id": []string{scrollID}}, nil)
		}()
		hits = append(hits, r.Hits.Hits...)
		for len(hits) < limit && len(r.Hits.Hits) > 0 && scrollID != "" {
			r = searchResp{}
			if err := s.call(ctx, http.MethodPost, "/_search/scroll", nil, map[string]any{"scroll": "1m", "scroll_id": scrollID}, &r); err != nil {
				return nil, err
			}
			note(&r)
			if r.ScrollID != "" {
				scrollID = r.ScrollID
			}
			hits = append(hits, r.Hits.Hits...)
		}
	}

	truncated := false
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if wantHits && len(hits) >= limit && total > len(hits) {
		truncated = true
	}
	meta := connector.Meta{ExecutedQuery: string(exec), Truncated: truncated, Warnings: warns}
	var out []connector.Frame
	if wantHits {
		f := hitsFrame(hits)
		f.Meta = meta
		out = append(out, f)
	}
	if hasAggs {
		cols, rows, trunc := flattenAggs(aggs, maxRows)
		f := rowsToFrame("aggregations", cols, rows)
		f.Meta = meta
		f.Meta.Truncated = trunc
		out = append(out, f)
	}
	if truncated {
		out[0].Meta.Warnings = append(append([]string{}, warns...), fmt.Sprintf("returned %d of %d matching documents (limit)", len(hits), total))
	}
	return out, nil
}

func hitsFrame(hits []hit) connector.Frame {
	set := map[string]struct{}{}
	rows := make([]map[string]any, len(hits))
	for i, h := range hits {
		row := map[string]any{"_id": h.ID, "_index": h.Index}
		flatten("", h.Source, row)
		for k, v := range h.Fields {
			if len(v) == 1 {
				row[k] = v[0]
			} else {
				row[k] = v
			}
		}
		for k := range row {
			if k != "_id" && k != "_index" {
				set[k] = struct{}{}
			}
		}
		rows[i] = row
	}
	cols := append([]string{"_id", "_index"}, sortedKeys(set)...)
	return rowsToFrame("hits", cols, rows)
}

// ---- aggregation flattening ----

type aggRow = map[string]any

type flattener struct {
	max       int
	truncated bool
	rank      map[string]int
	order     int
}

func (fl *flattener) mark(col string, rank int) {
	if _, ok := fl.rank[col]; !ok {
		fl.order++
		fl.rank[col] = rank*100000 + fl.order
	}
}

// flattenAggs turns an aggregations tree into rows: one row per leaf bucket path, bucket keys as
// columns (<agg>, <agg>_doc_count), metrics as columns (<agg>, <agg>.<stat>, <agg>.<percentile>).
func flattenAggs(aggs map[string]any, maxRows int) ([]string, []map[string]any, bool) {
	fl := &flattener{max: maxRows, rank: map[string]int{}}
	rows := fl.level(aggs, []aggRow{{}}, 0)
	cols := make([]string, 0, len(fl.rank))
	for c := range fl.rank {
		cols = append(cols, c)
	}
	sort.Slice(cols, func(i, j int) bool { return fl.rank[cols[i]] < fl.rank[cols[j]] })
	return cols, rows, fl.truncated
}

func copyRow(r aggRow) aggRow {
	c := make(aggRow, len(r)+2)
	for k, v := range r {
		c[k] = v
	}
	return c
}

func (fl *flattener) level(node map[string]any, rows []aggRow, depth int) []aggRow {
	names := make([]string, 0, len(node))
	for k := range node {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names { // metrics first
		m, ok := node[name].(map[string]any)
		if !ok {
			continue
		}
		if _, isBuckets := m["buckets"]; isBuckets {
			continue
		}
		set := func(col string, v any) {
			fl.mark(col, 50+depth)
			for _, r := range rows {
				r[col] = v
			}
		}
		_, hasDocCount := m["doc_count"]
		switch {
		case m["value"] != nil || hasKey(m, "value"):
			set(name, m["value"])
		case hasKey(m, "values"):
			if vals, ok := m["values"].(map[string]any); ok {
				for _, k := range sortedMapKeys(vals) {
					set(name+"."+k, vals[k])
				}
			}
		case hasDocCount: // filter / global / nested: a single unnamed bucket with sub-aggregations
			fl.mark(name+"_doc_count", depth*2+1)
			for _, r := range rows {
				r[name+"_doc_count"] = m["doc_count"]
			}
			rows = fl.level(subAggs(m), rows, depth+1)
		default: // stats-like: scalar fields
			for _, k := range sortedMapKeys(m) {
				switch v := m[k].(type) {
				case float64, string, bool, nil:
					if k != "meta" {
						set(name+"."+k, v)
					}
				}
			}
		}
	}
	for _, name := range names {
		m, ok := node[name].(map[string]any)
		if !ok {
			continue
		}
		raw, isBuckets := m["buckets"]
		if !isBuckets {
			continue
		}
		var buckets []map[string]any
		switch b := raw.(type) {
		case []any:
			for _, e := range b {
				if bm, ok := e.(map[string]any); ok {
					buckets = append(buckets, bm)
				}
			}
		case map[string]any: // keyed buckets (filters, keyed ranges)
			keys := make([]string, 0, len(b))
			for k := range b {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if bm, ok := b[k].(map[string]any); ok {
					bm = copyRow(bm)
					if _, has := bm["key"]; !has {
						bm["key"] = k
					}
					buckets = append(buckets, bm)
				}
			}
		}
		fl.mark(name, depth*2)
		fl.mark(name+"_doc_count", depth*2+1)
		if len(buckets) == 0 {
			continue // keep the parent rows; an empty sub-aggregation must not erase them
		}
		var next []aggRow
		for _, r := range rows {
			for _, b := range buckets {
				if len(next) >= fl.max {
					fl.truncated = true
					break
				}
				nr := copyRow(r)
				nr[name] = bucketKey(b)
				nr[name+"_doc_count"] = b["doc_count"]
				next = append(next, fl.level(subAggs(b), []aggRow{nr}, depth+1)...)
			}
		}
		if len(next) > fl.max {
			next, fl.truncated = next[:fl.max], true
		}
		rows = next
	}
	return rows
}

func hasKey(m map[string]any, k string) bool { _, ok := m[k]; return ok }

// subAggs returns the entries of a bucket that are themselves aggregations.
func subAggs(b map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range b {
		if m, ok := v.(map[string]any); ok {
			out[k] = m
		}
	}
	return out
}

func bucketKey(b map[string]any) any {
	if s, ok := b["key_as_string"].(string); ok {
		if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return s
		}
		if s == "true" || s == "false" {
			return s == "true"
		}
	}
	return b["key"]
}

func sortedMapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
