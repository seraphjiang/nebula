package spl

import (
	"strings"
)

// ---- search expression lowering (shared by PPL and SQL) ----

// conj flattens the top level AND of e.
func conj(e *expr, out *[]*expr) {
	if e == nil {
		return
	}
	if e.k == kBin && e.s == "and" {
		conj(e.args[0], out)
		conj(e.args[1], out)
		return
	}
	*out = append(*out, e)
}

func fieldIs(e *expr, names ...string) bool {
	if e.k != kField {
		return false
	}
	for _, n := range names {
		if strings.EqualFold(e.s, n) {
			return true
		}
	}
	return false
}

// valuesOf extracts `name=a OR name=b` and `name IN (a,b)` into the values; ok=false if e is anything else.
func valuesOf(e *expr, name string) ([]*expr, bool) {
	switch {
	case e.k == kBin && e.s == "=" && fieldIs(e.args[0], name):
		return []*expr{e.args[1]}, true
	case e.k == kIn && fieldIs(e.args[0], name):
		return e.args[1:], true
	case e.k == kBin && e.s == "or":
		l, ok1 := valuesOf(e.args[0], name)
		r, ok2 := valuesOf(e.args[1], name)
		if ok1 && ok2 {
			return append(l, r...), true
		}
	}
	return nil, false
}

// searchSplit pulls index= and sourcetype= out of the top level conjunction of the first search.
type searchParts struct {
	indexes     []*expr
	sourcetypes []*expr
	rest        []*expr
}

func splitSearch(e *expr) searchParts {
	var sp searchParts
	var cs []*expr
	conj(e, &cs)
	for _, c := range cs {
		if v, ok := valuesOf(c, "index"); ok {
			sp.indexes = append(sp.indexes, v...)
		} else if v, ok := valuesOf(c, "sourcetype"); ok {
			sp.sourcetypes = append(sp.sourcetypes, v...)
		} else {
			sp.rest = append(sp.rest, c)
		}
	}
	return sp
}

// lowerSearch turns a search expression into a boolean tree of rendered leaves.
func (g *gen) lowerSearch(e *expr) *bnode {
	switch e.k {
	case kBin:
		switch e.s {
		case "and":
			return and2(g.lowerSearch(e.args[0]), g.lowerSearch(e.args[1]))
		case "or":
			return or2(g.lowerSearch(e.args[0]), g.lowerSearch(e.args[1]))
		}
		return g.searchCmp(e)
	case kNot:
		return not1(g.lowerSearch(e.args[0]))
	case kTerm:
		return leaf(g.term(e))
	case kIn:
		f := e.args[0]
		if fieldIs(f, "index", "sourcetype") {
			g.fail(e, f.s, "%s inside a nested condition is not supported; use it at the top level of the search", f.s)
			return leaf("?")
		}
		var out *bnode
		for _, v := range e.args[1:] {
			n := g.searchCmp(&expr{k: kBin, s: "=", args: []*expr{f, v}, off: v.off, end: v.end})
			if out == nil {
				out = n
			} else {
				out = or2(out, n)
			}
		}
		return out
	case kTime:
		return leaf(g.timePred(e))
	}
	g.fail(e, "search", "unsupported search expression")
	return leaf("?")
}

func (g *gen) isNull(f string) string {
	if g.d == dCH {
		return "isNull(" + f + ")"
	}
	return "isnull(" + f + ")"
}
func (g *gen) isNotNull(f string) string {
	if g.d == dCH {
		return "isNotNull(" + f + ")"
	}
	return "isnotnull(" + f + ")"
}

func (g *gen) likeText(f, pat string) string {
	switch g.d {
	case dPPL:
		return "like(" + f + ", " + g.str(pat) + ")"
	case dCH:
		return f + " LIKE " + g.str(pat)
	}
	return f + " LIKE " + g.str(pat)
}

func (g *gen) searchCmp(e *expr) *bnode {
	f := e.args[0]
	if fieldIs(f, "index", "sourcetype") {
		g.fail(e, f.s, "%s inside a nested condition is not supported; use it at the top level of the search", f.s)
		return leaf("?")
	}
	if fieldIs(f, "earliest", "latest") {
		g.fail(e, f.s, "write %s= with =", f.s)
		return leaf("?")
	}
	return g.cmpLeaf(e)
}

func (g *gen) cmpLeaf(e *expr) *bnode {
	f, v := e.args[0], e.args[1]
	fn := g.fieldName(f.s)
	switch e.s {
	case "=", "!=":
		var l *bnode
		switch {
		case v.k == kNum:
			l = leaf(fn + " = " + v.s)
		case v.k == kStr && v.wild && strings.Trim(v.s, "*") == "":
			l = leaf(g.isNotNull(fn))
		case v.k == kStr && v.wild:
			l = leaf(g.likeText(fn, likePattern(v.s)))
		default:
			g.c.col.WarnOnce("Splunk matches field values case-insensitively; the target compares text case-sensitively")
			l = leaf(fn + " = " + g.str(v.s))
		}
		if e.s == "!=" {
			// Splunk's != also matches events that do not have the field at all
			return or2(leaf(g.isNull(fn)), not1(l))
		}
		return l
	case "<", ">", "<=", ">=":
		val := v.s
		if v.k == kStr {
			val = g.str(v.s)
		}
		return leaf(fn + " " + e.s + " " + val)
	}
	g.fail(e, e.s, "unsupported comparison")
	return leaf("?")
}

func (g *gen) term(e *expr) string {
	body := g.ident(g.m.Body)
	g.c.col.WarnOnce("bare search terms are matched against the %s field as full text; Splunk searches the raw event, which may include other fields", g.m.Body)
	if e.wild {
		g.c.col.Warn(e.off, e.end-e.off, "wildcard term %q is matched as a substring of %s; Splunk matches whole tokens", e.s, g.m.Body)
		p := "%" + likePattern(e.s) + "%"
		p = strings.ReplaceAll(p, "%%", "%")
		if g.d == dCH {
			return body + " ILIKE " + g.str(p)
		}
		return g.likeText(body, p)
	}
	if g.d == dCH {
		return body + " ILIKE " + g.str("%"+likePattern(strings.ReplaceAll(e.s, "*", ""))+"%")
	}
	if e.quoted {
		return "match_phrase(" + body + ", " + g.str(e.s) + ")"
	}
	return "match(" + body + ", " + g.str(e.s) + ")"
}
