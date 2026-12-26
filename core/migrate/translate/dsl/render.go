package dsl

import (
	"strconv"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

// ppl renders leaves for PPL and records problems with positions in the source text.
type ppl struct {
	col    *translate.Collector
	m      *translate.Mapper
	h      translate.Hints
	failed bool
	depth  int
}

func (r *ppl) fail(name string, off, length int, format string, a ...any) *translate.Bool {
	r.failed = true
	r.col.Unsupp(name, off, length, format, a...)
	return translate.Leaf("?")
}

func (r *ppl) field(name string) string {
	t, _ := r.m.Field(name)
	if t == name {
		switch name {
		case "@timestamp", "timestamp":
			t = r.m.Time
		}
	}
	return translate.PPLIdent(t)
}

func (r *ppl) bodyField() string { return translate.PPLIdent(r.m.Body) }

func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil && s != "" && !strings.HasSuffix(s, ".") && !strings.ContainsAny(s, "xXnN")
}

func (r *ppl) value(s string, off, length int) string {
	if isNumber(s) {
		return s
	}
	if e, approx, ok := translate.DateMath(s); ok {
		if approx {
			r.col.Warn(off, length, "date rounding in %q is ignored", s)
		}
		return e
	}
	return r.str(s)
}

// lucene lowers a parsed Lucene/KQL tree.
func (r *ppl) lucene(n *lnode) *translate.Bool {
	switch n.op {
	case "and":
		return translate.And(r.lucene(n.kids[0]), r.lucene(n.kids[1]))
	case "or":
		return translate.Or(r.lucene(n.kids[0]), r.lucene(n.kids[1]))
	case "not":
		return translate.Not(r.lucene(n.kids[0]))
	}
	length := n.end - n.off
	f := ""
	if n.field != "" && n.field != "*" {
		f = r.field(n.field)
	}
	switch n.kind {
	case "exists":
		return translate.Leaf("isnotnull(" + r.field(n.field) + ")")
	case "missing":
		return translate.Leaf("isnull(" + r.field(n.field) + ")")
	case "regex":
		return r.fail("regular expression", n.off, length, "regular expression queries have no PPL equivalent")
	case "fuzzy":
		return r.fail("fuzzy or proximity", n.off, length, "fuzzy (~) and proximity queries have no PPL equivalent")
	case "cmp":
		return translate.Leaf(f + " " + n.cmp + " " + r.value(n.val, n.off, length))
	case "range":
		var parts []*translate.Bool
		if n.lo != "*" {
			op := ">"
			if n.loInc {
				op = ">="
			}
			parts = append(parts, translate.Leaf(f+" "+op+" "+r.value(n.lo, n.off, length)))
		}
		if n.hi != "*" {
			op := "<"
			if n.hiInc {
				op = "<="
			}
			parts = append(parts, translate.Leaf(f+" "+op+" "+r.value(n.hi, n.off, length)))
		}
		if f == "" {
			return r.fail("range", n.off, length, "a range needs a field")
		}
		if len(parts) == 0 {
			return translate.Leaf("isnotnull(" + f + ")")
		}
		return translate.AndAll(parts)
	}
	// free text and field values
	if f == "" {
		r.col.WarnOnce("free text terms are matched against the %s field only; Lucene searches all fields", r.m.Body)
		f = r.bodyField()
		switch n.kind {
		case "wild":
			r.col.Warn(n.off, length, "wildcard term %q is matched as a substring of %s", n.val, r.m.Body)
			p := strings.ReplaceAll("%"+translate.LikePattern(n.val)+"%", "%%", "%")
			return translate.Leaf("like(" + f + ", " + r.str(p) + ")")
		case "phrase":
			return translate.Leaf("match_phrase(" + f + ", " + r.str(n.val) + ")")
		}
		return translate.Leaf("match(" + f + ", " + r.str(n.val) + ")")
	}
	switch n.kind {
	case "wild":
		if strings.Trim(n.val, "*") == "" {
			return translate.Leaf("isnotnull(" + f + ")")
		}
		return translate.Leaf("like(" + f + ", " + r.str(translate.LikePattern(n.val)) + ")")
	case "phrase":
		return translate.Leaf("match_phrase(" + f + ", " + r.str(n.val) + ")")
	}
	if isNumber(n.val) {
		return translate.Leaf(f + " = " + n.val)
	}
	if n.val == "true" || n.val == "false" {
		return translate.Leaf(f + " = " + n.val)
	}
	return translate.Leaf("match(" + f + ", " + r.str(n.val) + ")")
}

func (r *ppl) render(b *translate.Bool, off, length int) string {
	if r.h.PPLParens {
		return b.RenderGrouped()
	}
	s, ok := b.RenderFlat()
	if !ok {
		r.fail("boolean expression", off, length, "the condition is too complex to write without parentheses, which OpenSearch 2.x PPL does not accept; set hint pplParens for 3.x targets")
		return "?"
	}
	return s
}

// str writes a PPL string literal or records the value as unsupported.
func (r *ppl) str(s string) string {
	q, err := translate.QuoteString(translate.QuotePPL, s)
	if err != nil {
		r.failed = true
		r.col.Unsupp("string literal", 0, 1, "%v", err)
		return "?"
	}
	return q
}
