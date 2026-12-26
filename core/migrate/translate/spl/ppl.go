package spl

import (
	"regexp"
	"strings"
)

var safeName = regexp.MustCompile(`^[A-Za-z0-9_.*:,-]+$`)

// resolveSource decides the target index list from the search's index=/sourcetype= terms and the hints.
// extra are additional filters (an unmapped sourcetype stays a filter).
func (g *gen) resolveSource(sp searchParts, at segment) (idx []string, extra []*bnode) {
	h := g.h
	add := func(s string) {
		for _, x := range idx {
			if x == s {
				return
			}
		}
		idx = append(idx, s)
	}
	for _, v := range sp.indexes {
		if t, ok := h.IndexMap[v.s]; ok {
			add(t)
		} else if h.Index == v.s {
			add(v.s)
		} else if h.Index != "" {
			g.c.col.Warn(v.off, v.end-v.off, "index %q has no mapping; the hint index %q is used", v.s, h.Index)
			add(h.Index)
		} else if h.Table != "" && g.d.sql() {
			add(h.Table)
		} else if v.s == "*" || strings.Contains(v.s, "*") && g.d.sql() {
			g.fail(v, "index", "index %q cannot be used as a source; provide the target index with the index hint", v.s)
		} else {
			g.c.col.Warn(v.off, v.end-v.off, "index %q is kept as the target index name; map it with indexMap if the OTel data lives elsewhere", v.s)
			add(v.s)
		}
	}
	for _, v := range sp.sourcetypes {
		if t, ok := h.SourceTypeMap[v.s]; ok {
			if len(sp.indexes) == 0 {
				add(t)
			} else {
				g.c.col.Warn(v.off, v.end-v.off, "sourcetype %q maps to %q, ignored because index= is present", v.s, t)
			}
			continue
		}
		g.c.col.Warn(v.off, v.end-v.off, "sourcetype %q has no mapping (sourceTypeMap); it stays a filter on the field sourcetype", v.s)
		extra = append(extra, g.cmpLeaf(&expr{k: kBin, s: "=", args: []*expr{{k: kField, s: "sourcetype"}, v}, off: v.off, end: v.end}))
	}
	if len(idx) == 0 {
		switch {
		case h.Index != "":
			add(h.Index)
		case h.Table != "":
			add(h.Table)
		default:
			g.c.col.Unsupp("index", at.off, at.end-at.off, "the query names no index and no index or table hint was given")
			g.failed = true
		}
	}
	for _, s := range idx {
		if !safeName.MatchString(s) {
			g.c.col.Unsupp("index", at.off, at.end-at.off, "index name %q has characters that are not allowed", s)
			g.failed = true
		}
	}
	return
}

func (c *ctx) firstBad() int {
	for i, k := range c.cmds {
		if k.kind == "unsupported" {
			return i
		}
	}
	return len(c.cmds)
}

func (g *gen) aggPPL(a agg) (string, bool) {
	at := &expr{off: a.off, end: a.end}
	arg := ""
	if a.arg != nil {
		if a.arg.k == kCall && a.arg.s == "eval" {
			g.fail(at, a.name, "aggregates over eval() are not supported; compute the field with eval first")
			return "", false
		}
		arg = g.expr(a.arg)
	}
	need := func() bool {
		if a.arg == nil {
			g.fail(at, a.name, "%s needs a field", a.fn)
			return false
		}
		return true
	}
	switch a.fn {
	case "count", "c":
		return "count(" + arg + ")", true
	case "sum", "avg", "min", "max":
		return a.fn + "(" + arg + ")", need()
	case "mean":
		return "avg(" + arg + ")", need()
	case "dc", "distinct_count", "estdc":
		return "distinct_count(" + arg + ")", need()
	case "median":
		return "percentile(" + arg + ", 50)", need()
	case "perc":
		if a.param == "" || !need() {
			g.fail(at, a.name, "percentile needs a number such as perc95")
			return "", false
		}
		return "percentile(" + arg + ", " + a.param + ")", true
	case "stdev":
		return "stddev_samp(" + arg + ")", need()
	case "stdevp":
		return "stddev_pop(" + arg + ")", need()
	case "var":
		return "var_samp(" + arg + ")", need()
	case "varp":
		return "var_pop(" + arg + ")", need()
	}
	g.fail(at, a.name, "aggregate %s() has no equivalent in PPL on OpenSearch 2.x", strings.TrimPrefix(a.fn, "?"))
	return "", false
}

func aliasText(g *gen, s string) string {
	if isSimpleIdent(s) && !strings.HasPrefix(s, "@") {
		return s
	}
	return "`" + strings.NewReplacer("`", "", `\`, "").Replace(s) + "`"
}

func (g *gen) statsPPL(k cmd, bin *cmd) string {
	var as []string
	for _, a := range k.aggs {
		txt, ok := g.aggPPL(a)
		if !ok {
			continue
		}
		name := a.alias
		if name == "" {
			name = a.name
		}
		if strings.ReplaceAll(txt, " ", "") != strings.ReplaceAll(name, " ", "") {
			txt += " as " + aliasText(g, name)
		}
		as = append(as, txt)
	}
	var by []string
	if k.kind == "timechart" {
		span := k.span
		if span == "" {
			span = "1h"
			g.c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "timechart without span: Splunk picks the span from the time range; 1h is used")
		}
		by = append(by, g.spanText(span, &expr{off: k.seg.off, end: k.seg.end})+" as _time")
	}
	for _, f := range k.by {
		if bin != nil && f == bin.field {
			by = append(by, g.spanText(bin.span, &expr{off: bin.seg.off, end: bin.seg.end})+" as "+aliasText(g, f))
			continue
		}
		if k.kind == "stats" && k.span != "" && f == "_time" {
			by = append(by, g.spanText(k.span, &expr{off: k.seg.off, end: k.seg.end})+" as _time")
			continue
		}
		t := g.fieldName(f)
		if t != f && t != "`"+f+"`" {
			g.c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "grouping field %s is output as %s", f, strings.Trim(t, "`"))
		}
		by = append(by, t)
	}
	if k.kind == "timechart" && len(k.by) > 1 {
		g.c.unsupp(k.seg, "timechart", "timechart splits by one field only")
		g.failed = true
	}
	if len(k.by) > 0 {
		g.c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "SPL drops events where a by field is missing; PPL groups them under null")
	}
	if k.kind == "timechart" && len(k.by) > 0 {
		g.c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "timechart ... by <field> returns one row per time and value instead of one column per value")
	}
	s := "stats " + strings.Join(as, ", ")
	if len(by) > 0 {
		s += " by " + strings.Join(by, ", ")
	}
	if len(as) == 0 {
		g.failed = true
	}
	return s
}

// ppl generates the PPL text for the supported prefix of the pipeline.
func (g *gen) ppl() string {
	c := g.c
	n := c.firstBad()
	var parts []string
	var bin *cmd
	var frozen []string
	stopped := false
	for i := 0; i < n; i++ {
		before := len(parts)
		g.failed = false
		k := c.cmds[i]
		g.curOff = k.seg.off
		if bin != nil && k.kind != "stats" && k.kind != "timechart" {
			c.unsupp(bin.seg, "bin", "bin is supported only directly before stats grouped by the binned field")
			bin = nil
			g.failed = true
			break
		}
		switch k.kind {
		case "search":
			if i == 0 {
				sp := splitSearch(k.cond)
				idx, extra := g.resolveSource(sp, k.seg)
				if g.failed {
					break
				}
				parts = append(parts, "source="+strings.Join(idx, ","))
				var bs []*bnode
				for _, e := range sp.rest {
					bs = append(bs, g.lowerSearch(e))
				}
				bs = append(bs, extra...)
				if w := andAll(bs); w != nil && !g.failed {
					parts = append(parts, "where "+g.renderBool(w, k.cond))
				}
			} else if k.cond != nil {
				parts = append(parts, "where "+g.renderBool(g.lowerSearch(k.cond), k.cond))
			}
		case "where":
			parts = append(parts, "where "+g.renderBool(g.boolOf(k.cond), k.cond))
		case "eval":
			var as []string
			for _, a := range k.asg {
				as = append(as, aliasText(g, a.name)+" = "+g.expr(a.x))
			}
			parts = append(parts, "eval "+strings.Join(as, ", "))
		case "stats", "timechart":
			parts = append(parts, g.statsPPL(k, bin))
			if k.kind == "timechart" {
				parts = append(parts, "sort _time")
			}
			bin = nil
		case "bin":
			kk := k
			bin = &kk
		case "top", "rare":
			var f []string
			for _, x := range k.names {
				f = append(f, g.fieldName(x))
			}
			s := k.kind + " "
			lim := k.limit
			if k.hasLim && lim == 0 {
				lim = 10000
				c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "limit=0 (all values) is written as 10000")
			}
			if k.kind == "top" {
				s += itoa(lim) + " "
			} else if k.hasLim && lim != 10 {
				c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "PPL rare takes no limit; the limit %d is not applied", lim)
			}
			s += strings.Join(f, ", ")
			if len(k.by) > 0 {
				var b []string
				for _, x := range k.by {
					b = append(b, g.fieldName(x))
				}
				s += " by " + strings.Join(b, ", ")
			}
			parts = append(parts, s)
		case "sort":
			var ks []string
			for _, x := range k.keys {
				p := "+"
				if x.desc {
					p = "-"
				}
				ks = append(ks, p+g.fieldName(x.field))
			}
			parts = append(parts, "sort "+strings.Join(ks, ", "))
			if k.hasLim && k.limit > 0 {
				parts = append(parts, "head "+itoa(k.limit))
			}
		case "head":
			parts = append(parts, "head "+itoa(k.n))
		case "tail":
			c.unsupp(k.seg, "tail", "PPL on OpenSearch 2.x has no tail command")
			g.failed = true
		case "fields":
			var f []string
			for _, x := range k.names {
				f = append(f, g.fieldName(x))
			}
			s := "fields "
			if k.remove {
				s += "- "
			}
			parts = append(parts, s+strings.Join(f, ", "))
		case "rename":
			var f []string
			for _, p := range k.pairs {
				f = append(f, g.fieldName(p[0])+" as "+aliasText(g, p[1]))
			}
			parts = append(parts, "rename "+strings.Join(f, ", "))
		case "dedup":
			var f []string
			for _, x := range k.names {
				f = append(f, g.fieldName(x))
			}
			s := "dedup "
			if k.n > 1 {
				s += itoa(k.n) + " "
			}
			parts = append(parts, s+strings.Join(f, ", "))
		case "rex":
			pat := strings.ReplaceAll(k.pat, "(?P<", "(?<")
			for _, m := range regexp.MustCompile(`\(\?<([A-Za-z0-9_]+)>`).FindAllStringSubmatch(pat, -1) {
				if strings.Contains(m[1], "_") {
					c.col.Unsupp("rex", k.patOff, len(k.pat), "capture group name %q contains an underscore, which Java regular expressions (PPL parse) do not allow", m[1])
					g.failed = true
				}
			}
			c.col.Warn(k.patOff, len(k.pat), "rex is translated to PPL parse (Java regular expressions); syntax differences from PCRE are possible")
			if !g.failed {
				parts = append(parts, "parse "+g.fieldName(k.field)+" "+g.str(pat))
			}
		default:
			c.unsupp(k.seg, k.kind, "not translated")
			g.failed = true
		}
		if g.failed && !stopped {
			stopped = true
			frozen = append([]string{}, parts[:before]...)
		}
		if stopped {
			parts = frozen
		}
	}
	if bin != nil && !stopped {
		c.unsupp(bin.seg, "bin", "bin is supported only directly before stats grouped by the binned field")
		stopped = true
	}
	if n < len(c.cmds) {
		stopped = true
	}
	g.partial = stopped
	return strings.Join(parts, " | ")
}
