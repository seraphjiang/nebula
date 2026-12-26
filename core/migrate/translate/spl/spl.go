// Package spl translates Splunk SPL to PPL (default) and SQL (OpenSearch or ClickHouse dialect). It supports the
// subset documented in docs/MIGRATION-QUERIES.md: search terms and field filters, index/sourcetype/earliest/latest,
// where, eval, stats, timechart, top, rare, sort, head, tail, table, fields, rename, dedup, rex. Everything else
// (lookup, join, subsearches, transaction, ...) is reported as unsupported with its position.
package spl

import (
	"context"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

func init() { translate.RegisterBuiltin(Translator{}) }

// Translator implements translate.Translator for SPL.
type Translator struct{}

func (Translator) ID() string     { return "spl" }
func (Translator) From() []string { return []string{translate.SPL} }
func (Translator) To() []string   { return []string{translate.PPL, translate.SQL} }

func (Translator) Translate(ctx context.Context, req translate.TranslateRequest) (translate.TranslateResult, error) {
	col := translate.NewCollector(req.Text)
	to := translate.Canonical(req.ToLanguage)
	if to != translate.PPL && to != translate.SQL {
		return translate.TranslateResult{}, translate.ErrNoTranslator
	}
	c := &ctx_{}
	_ = c
	return run(req, col, to), nil
}

type ctx_ struct{}

func run(req translate.TranslateRequest, col *translate.Collector, to string) translate.TranslateResult {
	src := req.Text
	c := &ctx{src: src, col: col}
	segs, subs, err := splitPipeline(src)
	if err != nil {
		col.Unsupp("syntax", err.off, 1, "%s", err.msg)
		return col.Result("", to)
	}
	if strings.TrimSpace(src) == "" {
		col.Unsupp("syntax", 0, 0, "empty query")
		return col.Result("", to)
	}
	for _, s := range subs {
		col.Unsupp("subsearch", s[0], s[1]-s[0], "subsearches ([ ... ]) run a second search first and feed its results in; no equivalent")
	}
	for i, s := range segs {
		in := false
		for _, sb := range subs {
			if sb[0] >= s.off && sb[1] <= s.end {
				in = true
			}
		}
		if in {
			c.add(cmd{kind: "unsupported", seg: s})
			continue
		}
		c.parseOne(i, s)
	}
	h := req.Hints
	g := &gen{c: c, m: translate.NewMapper(translate.SPL, h), h: h}
	switch to {
	case translate.PPL:
		g.d = dPPL
	default:
		g.d = dSQL
		if strings.EqualFold(h.Dialect, "clickhouse") {
			g.d = dCH
		}
	}
	// a pipeline that does not start with a search still needs a source
	if len(c.cmds) > 0 && c.cmds[0].kind != "search" && c.cmds[0].kind != "unsupported" {
		c.cmds = append([]cmd{{kind: "search", seg: segs[0]}}, c.cmds...)
	}
	var text string
	if to == translate.PPL {
		text = g.ppl()
	} else {
		text = g.sql()
	}
	if g.m.Mapped() == 0 && h.DefaultOTel == false && len(h.FieldMap) == 0 {
		col.WarnOnce("no field mapping was given: field names are copied unchanged (set defaultOtel or fieldMap to map them to OpenTelemetry names)")
	}
	r := col.Result(text, to)
	if text == "" && len(r.Unsupported) == 0 {
		col.Unsupp("query", 0, len(src), "nothing could be translated")
		r = col.Result(text, to)
	}
	return r
}
