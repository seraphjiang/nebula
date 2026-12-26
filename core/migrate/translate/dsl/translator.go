// Package dsl translates Lucene query strings, KQL and OpenSearch/Elasticsearch query DSL (JSON) to PPL.
package dsl

import (
	"context"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

func init() { translate.RegisterBuiltin(Translator{}) }

// Translator implements translate.Translator for Lucene, KQL and DSL.
type Translator struct{}

func (Translator) ID() string { return "dsl" }
func (Translator) From() []string {
	return []string{translate.Lucene, translate.KQL, translate.DSL}
}
func (Translator) To() []string { return []string{translate.PPL} }

func (Translator) Translate(ctx context.Context, req translate.TranslateRequest) (translate.TranslateResult, error) {
	from := translate.Canonical(req.FromLanguage)
	if translate.Canonical(req.ToLanguage) != translate.PPL {
		return translate.TranslateResult{}, translate.ErrNoTranslator
	}
	col := translate.NewCollector(req.Text)
	r := &ppl{col: col, m: translate.NewMapper(from, req.Hints), h: req.Hints}
	if strings.TrimSpace(req.Text) == "" {
		col.Unsupp("syntax", 0, 0, "empty query")
		return col.Result("", translate.PPL), nil
	}
	src := r.source()
	if src == "" {
		return col.Result("", translate.PPL), nil
	}
	var text string
	switch from {
	case translate.DSL:
		text = r.dsl(req.Text, src)
	default:
		text = r.luceneQuery(req.Text, src, from == translate.KQL, 0, len(req.Text))
	}
	if r.failed && !strings.HasPrefix(text, "source=") {
		text = ""
	}
	if req.Hints.DefaultOTel == false && len(req.Hints.FieldMap) == 0 {
		col.WarnOnce("no field mapping was given: field names are copied unchanged (set defaultOtel or fieldMap to map them to OpenTelemetry names)")
	}
	return col.Result(text, translate.PPL), nil
}

func (r *ppl) source() string {
	idx := r.h.Index
	if idx == "" {
		idx = r.h.Table
	}
	if idx == "" {
		r.col.Unsupp("index", 0, len(r.col.Src), "the query has no index; pass the index hint")
		return ""
	}
	if !translate.SafeSource.MatchString(idx) {
		r.col.Unsupp("index", 0, len(r.col.Src), "index name %q has characters that are not allowed", idx)
		return ""
	}
	return "source=" + idx
}

// luceneQuery renders a Lucene or KQL string as `source=... | where ...`.
func (r *ppl) luceneQuery(text, src string, kql bool, off, end int) string {
	n, p := parseLucene(text, off, end, kql, false)
	if p.err != nil {
		r.failed = true
		r.col.Unsupp("syntax", p.err.off, 1, "%s", p.err.msg)
		return ""
	}
	if n == nil {
		return src
	}
	if p.mixed {
		r.col.Warn(off, end-off, "the query mixes explicit and implicit operators; implicit ones are read as %s", map[bool]string{true: "AND", false: "OR"}[kql])
	} else if p.usedImpl {
		r.col.Warn(off, end-off, "clauses without an operator are combined with OR (the Lucene query_string default)")
	}
	for _, b := range p.boosts {
		r.col.Warn(b, 1, "boost (^) only affects scoring and is ignored")
	}
	b := r.lucene(n)
	if r.failed {
		return ""
	}
	return src + " | where " + r.render(b, off, end-off)
}
