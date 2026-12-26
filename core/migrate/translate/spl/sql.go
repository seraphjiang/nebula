package spl

import "strings"

// sq is the state of the SELECT being built.
type sq struct {
	from    string
	where   []*bnode
	sel     []string // explicit select list; empty = *
	extra   []string // eval columns added next to *
	group   []string
	order   []string
	limit   int
	shaped  bool // select list is explicit (after stats or fields)
	cols    []string
	wraps   int
	aliased map[string]string
}

func (s *sq) render(g *gen) string {
	var sel string
	switch {
	case len(s.sel) > 0:
		sel = strings.Join(s.sel, ", ")
	case len(s.extra) > 0:
		sel = "*, " + strings.Join(s.extra, ", ")
	default:
		sel = "*"
	}
	out := "SELECT " + sel + " FROM " + s.from
	if w := andAll(s.where); w != nil {
		out += " WHERE " + w.RenderGrouped()
	}
	if len(s.group) > 0 {
		out += " GROUP BY " + strings.Join(s.group, ", ")
	}
	if len(s.order) > 0 {
		out += " ORDER BY " + strings.Join(s.order, ", ")
	}
	if s.limit > 0 {
		out += " LIMIT " + itoa(s.limit)
	}
	return out
}

func (s *sq) wrap(g *gen) {
	s.wraps++
	inner := s.render(g)
	cols := s.cols
	*s = sq{from: "(" + inner + ") AS t" + itoa(s.wraps), wraps: s.wraps, cols: cols}
	g.evals = map[string]string{}
}

func (g *gen) sqlSource(idx []string) string {
	t := idx[0]
	if g.d == dCH {
		return t
	}
	return "`" + t + "`"
}

func (g *gen) aggSQL(a agg) (string, bool) {
	at := &expr{off: a.off, end: a.end}
	arg := ""
	if a.arg != nil {
		if a.arg.k == kCall && a.arg.s == "eval" {
			g.fail(at, a.name, "aggregates over eval() are not supported; compute the field with eval first")
			return "", false
		}
		arg = g.expr(a.arg)
	}
	need := a.arg != nil
	ch := g.d == dCH
	switch a.fn {
	case "count", "c":
		if a.arg == nil {
			return "COUNT(*)", true
		}
		return "COUNT(" + arg + ")", true
	case "sum", "avg", "min", "max":
		return strings.ToUpper(a.fn) + "(" + arg + ")", need
	case "mean":
		return "AVG(" + arg + ")", need
	case "dc", "distinct_count", "estdc":
		if ch {
			return "uniqExact(" + arg + ")", need
		}
		return "COUNT(DISTINCT " + arg + ")", need
	case "median":
		if ch {
			return "quantile(0.5)(" + arg + ")", need
		}
		return "PERCENTILE(" + arg + ", 50)", need
	case "perc":
		if a.param == "" || !need {
			break
		}
		if ch {
			return "quantile(0." + strings.TrimLeft(a.param, "0") + ")(" + arg + ")", true
		}
		return "PERCENTILE(" + arg + ", " + a.param + ")", true
	case "stdev":
		if ch {
			return "stddevSamp(" + arg + ")", need
		}
		return "STDDEV_SAMP(" + arg + ")", need
	case "stdevp":
		if ch {
			return "stddevPop(" + arg + ")", need
		}
		return "STDDEV_POP(" + arg + ")", need
	case "var":
		if ch {
			return "varSamp(" + arg + ")", need
		}
		return "VAR_SAMP(" + arg + ")", need
	case "varp":
		if ch {
			return "varPop(" + arg + ")", need
		}
		return "VAR_POP(" + arg + ")", need
	case "first", "earliest":
		if ch {
			return "argMin(" + arg + ", " + g.timeCol() + ")", need
		}
	case "last", "latest":
		if ch {
			return "argMax(" + arg + ", " + g.timeCol() + ")", need
		}
	}
	g.fail(at, a.name, "aggregate %s() has no equivalent for this SQL target", strings.TrimPrefix(a.fn, "?"))
	return "", false
}

// sql generates SQL for the supported prefix of the pipeline.
func (g *gen) sql() string {
	c := g.c
	n := c.firstBad()
	g.evals = map[string]string{}
	var q *sq
	var bin *cmd
	stopped := false
	var frozen string
	snapshot := func() string {
		if q == nil {
			return ""
		}
		return q.render(g)
	}
	for i := 0; i < n; i++ {
		before := snapshot()
		g.failed = false
		k := c.cmds[i]
		g.curOff = k.seg.off
		if q == nil && k.kind != "search" {
			c.unsupp(k.seg, k.kind, "the pipeline has no source")
			break
		}
		if bin != nil && k.kind != "stats" && k.kind != "timechart" {
			c.unsupp(bin.seg, "bin", "bin is supported only directly before stats grouped by the binned field")
			bin = nil
			g.failed = true
		}
		switch k.kind {
		case "search":
			if i == 0 {
				sp := splitSearch(k.cond)
				idx, extra := g.resolveSource(sp, k.seg)
				if len(idx) > 1 {
					c.col.Unsupp("index", k.seg.off, k.seg.end-k.seg.off, "several indexes cannot be read by one SQL statement")
					g.failed = true
				}
				if g.failed {
					break
				}
				q = &sq{from: g.sqlSource(idx)}
				for _, e := range sp.rest {
					q.where = append(q.where, g.lowerSearch(e))
				}
				q.where = append(q.where, extra...)
			} else if k.cond != nil {
				if len(q.group) > 0 || q.limit > 0 {
					q.wrap(g)
				}
				q.where = append(q.where, g.lowerSearch(k.cond))
			}
		case "where":
			if len(q.group) > 0 || q.limit > 0 {
				q.wrap(g)
			}
			q.where = append(q.where, g.boolOf(k.cond))
		case "eval":
			if len(q.group) > 0 || q.limit > 0 {
				q.wrap(g)
			}
			for _, a := range k.asg {
				x := g.expr(a.x)
				if g.failed {
					break
				}
				g.evals[a.name] = x
				if q.shaped {
					q.sel = append(q.sel, x+" AS "+g.ident(a.name))
				} else {
					q.extra = append(q.extra, x+" AS "+g.ident(a.name))
				}
				q.cols = append(q.cols, a.name)
			}
		case "stats", "timechart":
			if len(q.group) > 0 || q.limit > 0 || len(q.order) > 0 {
				q.wrap(g)
			}
			var sel, group []string
			var names []string
			if k.kind == "timechart" {
				span := k.span
				if span == "" {
					span = "1h"
					c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "timechart without span: Splunk picks the span from the time range; 1h is used")
				}
				sp := g.spanText(span, &expr{off: k.seg.off, end: k.seg.end})
				sel = append(sel, sp+" AS _time")
				group = append(group, sp)
				names = append(names, "_time")
			}
			for _, f := range k.by {
				if bin != nil && f == bin.field {
					sp := g.spanText(bin.span, &expr{off: bin.seg.off, end: bin.seg.end})
					sel = append(sel, sp+" AS "+g.ident(f))
					group = append(group, sp)
				} else if k.kind == "stats" && k.span != "" && f == "_time" {
					sp := g.spanText(k.span, &expr{off: k.seg.off, end: k.seg.end})
					sel = append(sel, sp+" AS _time")
					group = append(group, sp)
				} else {
					t := g.fieldName(f)
					group = append(group, t)
					if _, isEval := g.evals[f]; isEval {
						sel = append(sel, t+" AS "+g.ident(f))
					} else {
						sel = append(sel, t)
					}
				}
				names = append(names, f)
			}
			bin = nil
			for _, a := range k.aggs {
				txt, ok := g.aggSQL(a)
				if !ok {
					continue
				}
				name := a.alias
				if name == "" {
					name = a.name
				}
				sel = append(sel, txt+" AS "+g.ident(name))
				names = append(names, name)
			}
			if len(k.by) > 0 {
				c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "SPL drops events where a by field is missing; SQL groups them under null")
			}
			if k.kind == "timechart" && len(k.by) > 0 {
				c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "timechart ... by <field> returns one row per time and value instead of one column per value")
			}
			if g.failed {
				break
			}
			q.sel, q.group, q.extra, q.shaped, q.cols = sel, group, nil, true, names
			g.evals = map[string]string{}
			if k.kind == "timechart" {
				q.order = []string{"_time"}
			}
		case "bin":
			kk := k
			bin = &kk
		case "top", "rare":
			if len(k.by) > 0 {
				c.unsupp(k.seg, k.kind, "%s ... by needs per group ranking, which this target does not translate", k.kind)
				g.failed = true
				break
			}
			if len(q.group) > 0 || q.limit > 0 {
				q.wrap(g)
			}
			var f []string
			for _, x := range k.names {
				f = append(f, g.fieldName(x))
			}
			dir := "DESC"
			if k.kind == "rare" {
				dir = "ASC"
			}
			q.sel = append(append([]string{}, f...), "COUNT(*) AS "+g.ident("count"))
			q.group = f
			q.shaped = true
			q.cols = append(append([]string{}, k.names...), "count")
			q.order = []string{g.ident("count") + " " + dir}
			if !k.hasLim || k.limit > 0 {
				q.limit = k.limit
			}
			c.col.Warn(k.seg.off, k.seg.end-k.seg.off, "Splunk %s also returns a percent column; the translation returns only the count", k.kind)
		case "sort":
			if q.limit > 0 {
				q.wrap(g)
			}
			var ks []string
			for _, x := range k.keys {
				d := "ASC"
				if x.desc {
					d = "DESC"
				}
				ks = append(ks, g.fieldName(x.field)+" "+d)
			}
			q.order = ks
			if k.hasLim && k.limit > 0 {
				q.limit = k.limit
			}
		case "head":
			if q.limit > 0 {
				q.wrap(g)
			}
			q.limit = k.n
		case "fields":
			if k.remove {
				if len(q.cols) == 0 {
					c.unsupp(k.seg, "fields -", "removing fields needs an explicit column list, which is not known at this point")
					g.failed = true
					break
				}
				drop := map[string]bool{}
				for _, x := range k.names {
					drop[x] = true
				}
				var keep []string
				for _, x := range q.cols {
					if !drop[x] {
						keep = append(keep, x)
					}
				}
				k.names = keep
			}
			if len(q.group) > 0 {
				q.wrap(g)
			}
			var f []string
			for _, x := range k.names {
				t := g.fieldName(x)
				if _, isEval := g.evals[x]; isEval {
					t += " AS " + g.ident(x)
				}
				f = append(f, t)
			}
			q.sel, q.extra, q.shaped, q.cols = f, nil, true, k.names
		case "rename":
			if len(q.cols) == 0 {
				c.unsupp(k.seg, "rename", "renaming needs an explicit column list; add a fields or stats command before it")
				g.failed = true
				break
			}
			if q.shaped && len(q.group) == 0 && q.limit == 0 && len(q.order) == 0 {
				// rewrite aliases in place
			}
			q.wrap(g)
			ren := map[string]string{}
			for _, p := range k.pairs {
				ren[p[0]] = p[1]
			}
			var sel, cols []string
			for _, x := range q.cols {
				if to, ok := ren[x]; ok {
					sel = append(sel, g.fieldName(x)+" AS "+g.ident(to))
					cols = append(cols, to)
				} else {
					sel = append(sel, g.fieldName(x))
					cols = append(cols, x)
				}
			}
			q.sel, q.shaped, q.cols = sel, true, cols
		default:
			c.unsupp(k.seg, k.kind, "%s is not translated to SQL", k.kind)
			g.failed = true
		}
		if g.failed && !stopped {
			stopped = true
			frozen = before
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
	if q == nil {
		return ""
	}
	if stopped && frozen != "" {
		return frozen
	}
	if stopped && frozen == "" && len(g.c.col.Unsupported) > 0 && g.failed {
		return ""
	}
	return snapshot()
}
