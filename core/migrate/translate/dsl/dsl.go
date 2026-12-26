package dsl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

type obj = map[string]any

// jpos finds the byte offset of `"key"` in the source at or after from (positions are best effort).
func (r *ppl) jpos(key string, from int) int {
	if i := strings.Index(r.col.Src[min(from, len(r.col.Src)):], `"`+key+`"`); i >= 0 {
		return from + i
	}
	return from
}

func keys(o obj) []string {
	k := make([]string, 0, len(o))
	for x := range o {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

// dsl translates a search body (or a bare query object) to PPL.
func (r *ppl) dsl(text, src string) string {
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		off := 0
		if se, ok := err.(*json.SyntaxError); ok {
			off = int(se.Offset)
		}
		r.failed = true
		r.col.Unsupp("syntax", off, 1, "not valid JSON: %v", err)
		return ""
	}
	body, ok := root.(obj)
	if !ok {
		r.failed = true
		r.col.Unsupp("syntax", 0, len(text), "expected a JSON object")
		return ""
	}
	// a bare query clause ({"match":{...}}) is accepted
	if _, has := body["query"]; !has && !hasAny(body, "size", "sort", "aggs", "aggregations", "_source", "from") {
		body = obj{"query": body}
	}
	var parts []string
	parts = append(parts, src)
	cursor := 0
	if q, ok := body["query"]; ok {
		cursor = r.jpos("query", 0)
		if b := r.query(q, cursor); b != nil && !r.failed {
			parts = append(parts, "where "+r.render(b, cursor, 5))
		}
	}
	if pf, ok := body["post_filter"]; ok {
		r.col.Warn(r.jpos("post_filter", 0), 11, "post_filter is applied as a regular filter")
		if b := r.query(pf, r.jpos("post_filter", 0)); b != nil && !r.failed {
			parts = append(parts, "where "+r.render(b, 0, 1))
		}
	}
	aggs, hasAggs := body["aggs"]
	if !hasAggs {
		aggs, hasAggs = body["aggregations"]
	}
	size := -1
	if v, ok := body["size"]; ok {
		if n, err := json.Number(fmt.Sprint(v)).Int64(); err == nil {
			size = int(n)
		}
	}
	if v, ok := body["from"]; ok && fmt.Sprint(v) != "0" {
		r.failed = true
		r.col.Unsupp("from", r.jpos("from", 0), 6, "pagination offsets (from) have no PPL equivalent")
	}
	for _, k := range []string{"highlight", "suggest", "collapse", "search_after", "script_fields", "rescore", "runtime_mappings", "docvalue_fields", "stored_fields"} {
		if _, ok := body[k]; ok {
			r.col.Unsupp(k, r.jpos(k, 0), len(k)+2, "%s is not supported", k)
			r.failed = true
		}
	}
	for _, k := range []string{"track_total_hits", "timeout", "version", "seq_no_primary_term", "explain", "min_score", "terminate_after", "profile"} {
		if _, ok := body[k]; ok {
			r.col.Warn(r.jpos(k, 0), len(k)+2, "%s has no effect on the translated query and is ignored", k)
		}
	}
	if hasAggs {
		stats, sortBy, ok := r.aggs(aggs)
		if !ok {
			return ""
		}
		parts = append(parts, stats)
		if sortBy != "" {
			parts = append(parts, sortBy)
		}
		if size > 0 && size != 0 {
			r.col.Warn(r.jpos("size", 0), 6, "size limits hits in OpenSearch; with aggregations the translation returns only the aggregate rows")
		}
	} else {
		if s, ok := body["sort"]; ok {
			if st := r.sort(s); st != "" {
				parts = append(parts, st)
			}
		}
		if v, ok := body["_source"]; ok {
			if f := r.source_(v); f != "" {
				parts = append(parts, f)
			}
		}
		if size == -1 {
			size = 10
			r.col.Warn(0, 1, "OpenSearch returns 10 hits when size is not set; head 10 is added")
		}
		if size > 0 {
			parts = append(parts, fmt.Sprintf("head %d", size))
		}
	}
	if r.failed {
		return ""
	}
	return strings.Join(parts, " | ")
}

func hasAny(o obj, ks ...string) bool {
	for _, k := range ks {
		if _, ok := o[k]; ok {
			return true
		}
	}
	return false
}

func (r *ppl) sort(v any) string {
	var items []any
	switch t := v.(type) {
	case []any:
		items = t
	default:
		items = []any{v}
	}
	var ks []string
	for _, it := range items {
		switch t := it.(type) {
		case string:
			if t == "_score" {
				r.col.Warn(0, 1, "sorting by _score is ignored (PPL where is not scored)")
				continue
			}
			ks = append(ks, "+"+r.field(t))
		case obj:
			for _, f := range keys(t) {
				order := "asc"
				switch o := t[f].(type) {
				case string:
					order = o
				case obj:
					if s, ok := o["order"].(string); ok {
						order = s
					}
					for _, bad := range []string{"mode", "nested", "missing", "unmapped_type", "format"} {
						if _, ok := o[bad]; ok {
							r.col.Warn(r.jpos(f, 0), len(f), "sort option %s is ignored", bad)
						}
					}
				}
				if f == "_score" {
					r.col.Warn(r.jpos(f, 0), len(f), "sorting by _score is ignored (PPL where is not scored)")
					continue
				}
				if f == "_doc" || f == "_script" || f == "_geo_distance" {
					r.failed = true
					r.col.Unsupp("sort", r.jpos(f, 0), len(f), "sort by %s is not supported", f)
					continue
				}
				p := "+"
				if order == "desc" {
					p = "-"
				}
				ks = append(ks, p+r.field(f))
			}
		}
	}
	if len(ks) == 0 {
		return ""
	}
	return "sort " + strings.Join(ks, ", ")
}

func (r *ppl) source_(v any) string {
	switch t := v.(type) {
	case bool:
		return ""
	case string:
		return "fields " + r.field(t)
	case []any:
		var f []string
		for _, x := range t {
			if s, ok := x.(string); ok {
				if strings.Contains(s, "*") {
					r.failed = true
					r.col.Unsupp("_source", r.jpos("_source", 0), 8, "wildcard source filter %q is not supported", s)
					return ""
				}
				f = append(f, r.field(s))
			}
		}
		if len(f) > 0 {
			return "fields " + strings.Join(f, ", ")
		}
	case obj:
		r.failed = true
		r.col.Unsupp("_source", r.jpos("_source", 0), 8, "includes/excludes source filtering is not supported; list the fields")
	}
	return ""
}

func str(v any) (string, bool) {
	switch t := v.(type) {
	case string:
		return t, true
	case json.Number:
		return t.String(), true
	case bool:
		return fmt.Sprint(t), true
	}
	return "", false
}

// query lowers a query clause.
func (r *ppl) query(v any, pos int) *translate.Bool {
	r.depth++
	defer func() { r.depth-- }()
	if r.depth > 64 {
		return r.fail("query", pos, 1, "the query is nested too deeply")
	}
	o, ok := v.(obj)
	if !ok || len(o) != 1 {
		r.failed = true
		r.col.Unsupp("query", pos, 1, "a query clause must be an object with exactly one query type")
		return nil
	}
	name := keys(o)[0]
	arg := o[name]
	pos = r.jpos(name, pos)
	ln := len(name) + 2
	switch name {
	case "match_all":
		return nil
	case "match_none":
		return r.fail("match_none", pos, ln, "match_none is not supported")
	case "bool":
		return r.boolQuery(arg, pos)
	case "constant_score":
		if m, ok := arg.(obj); ok {
			return r.query(m["filter"], pos)
		}
	case "function_score":
		r.col.Warn(pos, ln, "function_score scoring is ignored; only its query is translated")
		if m, ok := arg.(obj); ok {
			if q, ok := m["query"]; ok {
				return r.query(q, pos)
			}
			return nil
		}
	case "dis_max":
		if m, ok := arg.(obj); ok {
			if qs, ok := m["queries"].([]any); ok {
				var out *translate.Bool
				for _, q := range qs {
					b := r.query(q, pos)
					if b == nil {
						continue
					}
					if out == nil {
						out = b
					} else {
						out = translate.Or(out, b)
					}
				}
				return out
			}
		}
	case "match", "match_phrase", "match_bool_prefix", "match_phrase_prefix":
		return r.matchQuery(name, arg, pos, ln)
	case "term", "terms", "range", "prefix", "wildcard", "exists", "regexp", "fuzzy", "ids":
		return r.termLevel(name, arg, pos, ln)
	case "multi_match":
		return r.multiMatch(arg, pos, ln)
	case "query_string", "simple_query_string":
		return r.queryString(name, arg, pos, ln)
	}
	return r.fail(name, pos, ln, "query type %s has no PPL equivalent", name)
}

func (r *ppl) boolQuery(arg any, pos int) *translate.Bool {
	o, ok := arg.(obj)
	if !ok {
		return r.fail("bool", pos, 4, "bool must be an object")
	}
	list := func(k string) []any {
		switch t := o[k].(type) {
		case []any:
			return t
		case obj:
			return []any{t}
		}
		return nil
	}
	var must, should []*translate.Bool
	for _, k := range []string{"must", "filter"} {
		for _, q := range list(k) {
			if b := r.query(q, pos); b != nil {
				must = append(must, b)
			}
		}
	}
	for _, q := range list("must_not") {
		if b := r.query(q, pos); b != nil {
			must = append(must, translate.Not(b))
		}
	}
	for _, q := range list("should") {
		if b := r.query(q, pos); b != nil {
			should = append(should, b)
		}
	}
	msm := ""
	if v, ok := o["minimum_should_match"]; ok {
		msm, _ = str(v)
	}
	var shouldB *translate.Bool
	for _, s := range should {
		if shouldB == nil {
			shouldB = s
		} else {
			shouldB = translate.Or(shouldB, s)
		}
	}
	if shouldB != nil {
		switch {
		case len(must) == 0 && (msm == "" || msm == "1"):
			must = append(must, shouldB)
		case msm == "1":
			must = append(must, shouldB)
		case len(must) > 0 && msm == "":
			r.col.Warn(pos, 4, "should clauses next to must/filter are optional (scoring only) and are dropped")
		case msm != "":
			return r.fail("minimum_should_match", r.jpos("minimum_should_match", pos), 22, "minimum_should_match %q is not supported (only 1)", msm)
		}
	}
	if len(must) == 0 {
		return nil
	}
	return translate.AndAll(must)
}

func (r *ppl) fieldArg(arg any, pos int, name string) (field string, spec any, ok bool) {
	o, isObj := arg.(obj)
	if !isObj || len(o) != 1 {
		r.fail(name, pos, len(name)+2, "%s expects one field", name)
		return "", nil, false
	}
	f := keys(o)[0]
	return f, o[f], true
}

func (r *ppl) matchQuery(name string, arg any, pos, ln int) *translate.Bool {
	f, spec, ok := r.fieldArg(arg, pos, name)
	if !ok {
		return translate.Leaf("?")
	}
	fp := r.jpos(f, pos)
	q, op := "", ""
	switch t := spec.(type) {
	case obj:
		q, _ = str(t["query"])
		if o, ok := t["operator"].(string); ok {
			op = strings.ToUpper(o)
		}
		for _, bad := range []string{"fuzziness", "analyzer", "minimum_should_match", "zero_terms_query", "cutoff_frequency", "fuzzy_transpositions", "max_expansions", "slop", "prefix_length", "fuzzy_rewrite"} {
			if _, ok := t[bad]; ok {
				return r.fail(name, fp, len(f)+2, "match option %s is not supported", bad)
			}
		}
		if _, ok := t["boost"]; ok {
			r.col.Warn(fp, len(f)+2, "boost only affects scoring and is ignored")
		}
	default:
		q, _ = str(spec)
	}
	if name == "match_phrase_prefix" || name == "match_bool_prefix" {
		return r.fail(name, pos, ln, "%s has no PPL equivalent", name)
	}
	if name == "match_phrase" {
		return translate.Leaf("match_phrase(" + r.field(f) + ", " + r.str(q) + ")")
	}
	if op == "AND" {
		return translate.Leaf("match(" + r.field(f) + ", " + r.str(q) + ", operator='AND')")
	}
	return translate.Leaf("match(" + r.field(f) + ", " + r.str(q) + ")")
}

func (r *ppl) termLevel(name string, arg any, pos, ln int) *translate.Bool {
	if name == "ids" || name == "regexp" || name == "fuzzy" {
		return r.fail(name, pos, ln, "%s queries have no PPL equivalent", name)
	}
	if name == "exists" {
		if o, ok := arg.(obj); ok {
			if f, ok := o["field"].(string); ok {
				return translate.Leaf("isnotnull(" + r.field(f) + ")")
			}
		}
		return r.fail(name, pos, ln, "exists needs a field")
	}
	f, spec, ok := r.fieldArg(arg, pos, name)
	if !ok {
		return translate.Leaf("?")
	}
	fp := r.jpos(f, pos)
	fl := len(f) + 2
	fld := r.field(f)
	val := func(v any) string {
		s, _ := str(v)
		return r.value(s, fp, fl)
	}
	switch name {
	case "term":
		switch t := spec.(type) {
		case obj:
			if ci, ok := t["case_insensitive"].(bool); ok && ci {
				r.col.Warn(fp, fl, "case_insensitive is ignored; PPL = is case-sensitive")
			}
			return translate.Leaf(fld + " = " + val(t["value"]))
		default:
			return translate.Leaf(fld + " = " + val(spec))
		}
	case "terms":
		arr, ok := spec.([]any)
		if !ok {
			return r.fail(name, fp, fl, "terms lookup is not supported; give a list of values")
		}
		var vs []string
		for _, a := range arr {
			vs = append(vs, val(a))
		}
		return translate.Leaf(fld + " in (" + strings.Join(vs, ", ") + ")")
	case "prefix", "wildcard":
		var pat string
		switch t := spec.(type) {
		case obj:
			pat, _ = str(t["value"])
			if pat == "" {
				pat, _ = str(t["wildcard"])
			}
			if ci, ok := t["case_insensitive"].(bool); ok && ci {
				r.col.Warn(fp, fl, "case_insensitive is ignored")
			}
		default:
			pat, _ = str(spec)
		}
		if name == "prefix" {
			pat = strings.NewReplacer("*", "\\*", "?", "\\?").Replace(pat) + "*"
		}
		return translate.Leaf("like(" + fld + ", " + r.str(translate.LikePattern(pat)) + ")")
	case "range":
		t, ok := spec.(obj)
		if !ok {
			return r.fail(name, fp, fl, "range needs bounds")
		}
		if fm, ok := t["format"].(string); ok {
			if fm == "epoch_millis" {
				val = func(v any) string {
					s, _ := str(v)
					return "from_unixtime(" + s + " / 1000)"
				}
			} else if fm != "strict_date_optional_time" && fm != "date_optional_time" {
				r.col.Warn(fp, fl, "date format %q is ignored; values are compared as written", fm)
			}
		}
		if _, ok := t["time_zone"]; ok {
			r.col.Warn(fp, fl, "time_zone is ignored; times are compared in UTC")
		}
		var ps []*translate.Bool
		for _, c := range []struct{ k, op string }{{"gte", ">="}, {"gt", ">"}, {"lte", "<="}, {"lt", "<"}, {"from", ">="}, {"to", "<="}} {
			if v, ok := t[c.k]; ok && v != nil {
				ps = append(ps, translate.Leaf(fld+" "+c.op+" "+val(v)))
			}
		}
		if len(ps) == 0 {
			return r.fail(name, fp, fl, "range without bounds")
		}
		return translate.AndAll(ps)
	}
	return r.fail(name, pos, ln, "%s is not supported", name)
}

func (r *ppl) multiMatch(arg any, pos, ln int) *translate.Bool {
	o, ok := arg.(obj)
	if !ok {
		return r.fail("multi_match", pos, ln, "multi_match must be an object")
	}
	q, _ := str(o["query"])
	var fs []string
	if arr, ok := o["fields"].([]any); ok {
		for _, f := range arr {
			s, _ := str(f)
			if strings.Contains(s, "*") || strings.Contains(s, "^") {
				return r.fail("multi_match", pos, ln, "wildcard or boosted field %q is not supported", s)
			}
			fs = append(fs, s)
		}
	}
	if len(fs) == 0 {
		return r.fail("multi_match", pos, ln, "multi_match needs an explicit field list")
	}
	if t, ok := o["type"].(string); ok && t != "best_fields" {
		return r.fail("multi_match", pos, ln, "multi_match type %s is not supported", t)
	}
	r.col.Warn(pos, ln, "multi_match is written as an OR of match() over the listed fields; scoring and per-field analysis differ")
	var out *translate.Bool
	for _, f := range fs {
		b := translate.Leaf("match(" + r.field(f) + ", " + r.str(q) + ")")
		if out == nil {
			out = b
		} else {
			out = translate.Or(out, b)
		}
	}
	return out
}

func (r *ppl) queryString(name string, arg any, pos, ln int) *translate.Bool {
	o, ok := arg.(obj)
	if !ok {
		return r.fail(name, pos, ln, "%s must be an object", name)
	}
	q, _ := str(o["query"])
	if name == "simple_query_string" {
		r.col.Warn(pos, ln, "simple_query_string is read with the Lucene syntax")
	}
	for _, bad := range []string{"fuzziness", "analyzer", "phrase_slop", "type"} {
		if _, ok := o[bad]; ok {
			r.col.Warn(pos, ln, "query_string option %s is ignored", bad)
		}
	}
	implAnd := false
	if d, ok := o["default_operator"].(string); ok && strings.EqualFold(d, "AND") {
		implAnd = true
	}
	n, p := parseLucene(q, 0, len(q), false, implAnd)
	if p.err != nil {
		return r.fail("query_string", pos, ln, "cannot read the query string %q: %s", q, p.err.msg)
	}
	if n == nil {
		return nil
	}
	if df, ok := o["default_field"].(string); ok && df != "*" {
		setField(n, df)
	} else if fs, ok := o["fields"].([]any); ok && len(fs) == 1 {
		s, _ := str(fs[0])
		setField(n, s)
	} else if ok && len(fs) > 1 {
		return r.fail("query_string", pos, ln, "query_string over several fields is not supported")
	}
	for range p.boosts {
		r.col.Warn(pos, ln, "boost (^) only affects scoring and is ignored")
	}
	return r.lucene(n)
}

// ---- aggregations ----

type aggNode struct {
	name   string
	typ    string
	spec   obj
	subs   obj
	srcPos int
}

func (r *ppl) aggs(v any) (stats, sortBy string, ok bool) {
	root, isObj := v.(obj)
	if !isObj {
		r.failed = true
		r.col.Unsupp("aggs", r.jpos("aggs", 0), 6, "aggs must be an object")
		return "", "", false
	}
	var by []string
	var metrics []string
	var sortParts []string
	limit := 0
	cur := root
	for depth := 0; depth < 6 && cur != nil; depth++ {
		var bucket *aggNode
		var mets []*aggNode
		for _, name := range keys(cur) {
			a, good := r.parseAgg(name, cur[name])
			if !good {
				return "", "", false
			}
			switch a.typ {
			case "terms", "date_histogram", "histogram":
				if bucket != nil {
					r.failed = true
					r.col.Unsupp("aggs", a.srcPos, len(name)+2, "several sibling bucket aggregations cannot be combined in one PPL stats")
					return "", "", false
				}
				bucket = a
			default:
				mets = append(mets, a)
			}
		}
		if bucket != nil && len(mets) > 0 && depth > 0 || bucket != nil && len(mets) > 0 && bucket.subs != nil {
			r.failed = true
			r.col.Unsupp("aggs", bucket.srcPos, len(bucket.name)+2, "metric aggregations next to a bucket aggregation at the same level are not supported")
			return "", "", false
		}
		for _, m := range mets {
			ms, good := r.metric(m)
			if !good {
				return "", "", false
			}
			metrics = append(metrics, ms...)
			if m.subs != nil {
				r.failed = true
				r.col.Unsupp("aggs", m.srcPos, len(m.name)+2, "sub aggregations of a metric are not supported")
				return "", "", false
			}
		}
		if bucket == nil {
			break
		}
		f, _ := bucket.spec["field"].(string)
		if f == "" {
			r.failed = true
			r.col.Unsupp(bucket.typ, bucket.srcPos, len(bucket.name)+2, "%s needs a field (scripts are not supported)", bucket.typ)
			return "", "", false
		}
		switch bucket.typ {
		case "terms":
			by = append(by, r.field(f))
			if n, ok := bucket.spec["size"].(json.Number); ok {
				if x, err := n.Int64(); err == nil && depth == 0 {
					limit = int(x)
				}
			} else if depth == 0 {
				limit = 10
			}
			if _, has := bucket.spec["order"]; has {
				r.col.Warn(bucket.srcPos, len(bucket.name)+2, "terms order is replaced by descending document count")
			}
			if depth > 0 {
				r.col.Warn(bucket.srcPos, len(bucket.name)+2, "the size of a nested terms aggregation is not applied per parent")
			}
		case "date_histogram", "histogram":
			iv := ""
			for _, k := range []string{"fixed_interval", "calendar_interval", "interval"} {
				if s, ok := str(bucket.spec[k]); ok {
					iv = s
				}
			}
			if iv == "" {
				r.failed = true
				r.col.Unsupp(bucket.typ, bucket.srcPos, len(bucket.name)+2, "%s needs an interval", bucket.typ)
				return "", "", false
			}
			if bucket.typ == "date_histogram" {
				iv = ppsSpan(iv)
			}
			by = append(by, "span("+r.field(f)+", "+iv+") as "+translate.PPLIdent(f+"_bucket"))
			sortParts = append(sortParts, "+"+translate.PPLIdent(f+"_bucket"))
		}
		cur = bucket.subs
	}
	if len(metrics) == 0 {
		metrics = []string{"count() as doc_count"}
	} else if len(by) > 0 {
		metrics = append([]string{"count() as doc_count"}, metrics...)
	}
	s := "stats " + strings.Join(metrics, ", ")
	if len(by) > 0 {
		s += " by " + strings.Join(by, ", ")
	}
	switch {
	case len(sortParts) > 0:
		sortBy = "sort " + strings.Join(sortParts, ", ")
	case limit > 0 || len(by) > 0:
		sortBy = "sort - doc_count"
	}
	if limit > 0 {
		sortBy += " | head " + fmt.Sprint(limit)
	}
	return s, sortBy, !r.failed
}

func ppsSpan(iv string) string {
	switch iv {
	case "minute":
		return "1m"
	case "hour":
		return "1h"
	case "day":
		return "1d"
	case "week":
		return "1w"
	case "month":
		return "1M"
	case "quarter":
		return "1q"
	case "year":
		return "1y"
	}
	return iv
}

func (r *ppl) parseAgg(name string, v any) (*aggNode, bool) {
	o, ok := v.(obj)
	pos := r.jpos(name, 0)
	if !ok {
		r.failed = true
		r.col.Unsupp("aggs", pos, len(name)+2, "aggregation %s must be an object", name)
		return nil, false
	}
	a := &aggNode{name: name, srcPos: pos}
	for _, k := range keys(o) {
		switch k {
		case "aggs", "aggregations":
			a.subs, _ = o[k].(obj)
		case "meta":
		default:
			if a.typ != "" {
				r.failed = true
				r.col.Unsupp("aggs", pos, len(name)+2, "aggregation %s has several types", name)
				return nil, false
			}
			a.typ = k
			a.spec, _ = o[k].(obj)
		}
	}
	if a.typ == "" || a.spec == nil {
		r.failed = true
		r.col.Unsupp("aggs", pos, len(name)+2, "aggregation %s has no supported type", name)
		return nil, false
	}
	return a, true
}

func (r *ppl) metric(a *aggNode) ([]string, bool) {
	f, _ := a.spec["field"].(string)
	if f == "" {
		r.failed = true
		r.col.Unsupp(a.typ, a.srcPos, len(a.name)+2, "%s needs a field (scripts are not supported)", a.typ)
		return nil, false
	}
	fld := r.field(f)
	al := func(n string) string { return " as " + translate.PPLIdent(n) }
	switch a.typ {
	case "avg", "sum", "min", "max":
		return []string{a.typ + "(" + fld + ")" + al(a.name)}, true
	case "value_count":
		return []string{"count(" + fld + ")" + al(a.name)}, true
	case "cardinality":
		r.col.Warn(a.srcPos, len(a.name)+2, "cardinality is approximate in OpenSearch; distinct_count is also approximate but may differ")
		return []string{"distinct_count(" + fld + ")" + al(a.name)}, true
	case "stats":
		return []string{"count(" + fld + ")" + al(a.name+"_count"), "min(" + fld + ")" + al(a.name+"_min"), "max(" + fld + ")" + al(a.name+"_max"),
			"avg(" + fld + ")" + al(a.name+"_avg"), "sum(" + fld + ")" + al(a.name+"_sum")}, true
	case "percentiles":
		var out []string
		ps, _ := a.spec["percents"].([]any)
		if len(ps) == 0 {
			ps = []any{json.Number("1"), json.Number("5"), json.Number("25"), json.Number("50"), json.Number("75"), json.Number("95"), json.Number("99")}
		}
		for _, p := range ps {
			s, _ := str(p)
			out = append(out, "percentile("+fld+", "+s+")"+al(a.name+"_p"+strings.ReplaceAll(s, ".", "_")))
		}
		return out, true
	}
	r.failed = true
	r.col.Unsupp(a.typ, a.srcPos, len(a.name)+2, "aggregation type %s has no PPL equivalent", a.typ)
	return nil, false
}
