package dsl

import (
	"strings"
)

// lnode is a node of a parsed Lucene or KQL query.
const maxTerms = 500

type lnode struct {
	op       string // and | or | not | leaf
	kind     string // term phrase wild range exists missing cmp regex fuzzy
	field    string
	val      string
	lo, hi   string
	loInc    bool
	hiInc    bool
	cmp      string // > >= < <=
	kids     []*lnode
	off, end int
}

type lparser struct {
	s        string
	i        int
	end      int
	kql      bool
	err      *perr
	mixed    bool
	boosts   []int
	implAnd  bool
	usedImpl bool
	depth    int
	clauses  int
}

type perr struct {
	off int
	msg string
}

func (p *lparser) skip() {
	for p.i < p.end && strings.IndexByte(" \t\r\n", p.s[p.i]) >= 0 {
		p.i++
	}
}

func (p *lparser) fail(msg string) {
	if p.err == nil {
		p.err = &perr{p.i, msg}
	}
}

func (p *lparser) peekWord(w string) bool {
	p.skip()
	if p.i+len(w) > p.end {
		return false
	}
	seg := p.s[p.i : p.i+len(w)]
	if p.kql {
		if !strings.EqualFold(seg, w) {
			return false
		}
	} else if seg != w {
		return false
	}
	n := p.i + len(w)
	return n == p.end || strings.IndexByte(" \t\r\n(", p.s[n]) >= 0
}

// parseSeq parses clauses joined by AND, OR or juxtaposition until ) or the end.
func (p *lparser) parseSeq() *lnode {
	var clauses []*lnode
	var ops []string
	pending := ""
	for p.err == nil {
		p.skip()
		if p.i >= p.end || p.s[p.i] == ')' {
			break
		}
		switch {
		case p.peekWord("AND") || (p.i+2 <= p.end && p.s[p.i:min(p.i+2, p.end)] == "&&"):
			if p.s[p.i] == '&' {
				p.i += 2
			} else {
				p.i += 3
			}
			pending = "AND"
			continue
		case p.peekWord("OR") || (p.i+2 <= p.end && p.s[p.i:min(p.i+2, p.end)] == "||"):
			p.i += 2
			pending = "OR"
			continue
		}
		c := p.parseClause()
		if c == nil {
			break
		}
		if len(clauses) > 0 {
			if pending == "" {
				pending = "IMPL"
			}
			ops = append(ops, pending)
		}
		pending = ""
		clauses = append(clauses, c)
	}
	if pending != "" && p.err == nil {
		p.fail("expected a clause after " + pending)
	}
	if len(clauses) == 0 {
		return nil
	}
	impl := "OR"
	if p.kql || p.implAnd {
		impl = "AND"
	}
	hasImpl, hasExp := false, false
	for i, o := range ops {
		if o == "IMPL" {
			ops[i] = impl
			hasImpl = true
		} else {
			hasExp = true
		}
	}
	if hasImpl && !(p.kql || p.implAnd) {
		p.usedImpl = true
	}
	if hasImpl && hasExp {
		p.mixed = true
	}
	// AND binds tighter than OR
	var ors []*lnode
	cur := clauses[0]
	for i, o := range ops {
		if o == "AND" {
			cur = &lnode{op: "and", kids: []*lnode{cur, clauses[i+1]}, off: cur.off, end: clauses[i+1].end}
		} else {
			ors = append(ors, cur)
			cur = clauses[i+1]
		}
	}
	ors = append(ors, cur)
	out := ors[0]
	for _, o := range ors[1:] {
		out = &lnode{op: "or", kids: []*lnode{out, o}, off: out.off, end: o.end}
	}
	return out
}

func (p *lparser) parseClause() *lnode {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 100 {
		p.fail("query is nested too deeply")
		return nil
	}
	if p.clauses++; p.clauses > maxTerms {
		p.fail("query has too many terms")
		return nil
	}
	p.skip()
	if p.i >= p.end {
		return nil
	}
	st := p.i
	c := p.s[p.i]
	switch {
	case c == '!' || (p.kql && p.peekWord("not")) || p.peekWord("NOT"):
		if c == '!' {
			p.i++
		} else {
			p.i += 3
		}
		x := p.parseClause()
		if x == nil {
			p.fail("expected a clause after NOT")
			return nil
		}
		return &lnode{op: "not", kids: []*lnode{x}, off: st, end: x.end}
	case c == '-' && p.i+1 < p.end && p.s[p.i+1] != ' ':
		p.i++
		x := p.parseClause()
		if x == nil {
			return nil
		}
		return &lnode{op: "not", kids: []*lnode{x}, off: st, end: x.end}
	case c == '+' && p.i+1 < p.end && p.s[p.i+1] != ' ':
		p.i++
		return p.parseClause()
	case c == '(':
		p.i++
		x := p.parseSeq()
		p.skip()
		if p.i >= p.end || p.s[p.i] != ')' {
			p.fail("expected )")
			return nil
		}
		p.i++
		if x == nil {
			p.fail("empty parentheses")
			return nil
		}
		return x
	}
	return p.parseField()
}

func isStop(c byte) bool { return strings.IndexByte(" \t\r\n()", c) >= 0 }

// word reads up to whitespace, parenthesis, or (when stopColon) a colon; backslash escapes.
func (p *lparser) word(stopColon bool) string {
	var sb strings.Builder
	for p.i < p.end {
		c := p.s[p.i]
		if c == '\\' && p.i+1 < p.end {
			sb.WriteByte(p.s[p.i+1])
			p.i += 2
			continue
		}
		if isStop(c) || stopColon && c == ':' {
			break
		}
		sb.WriteByte(c)
		p.i++
	}
	return sb.String()
}

func (p *lparser) parseField() *lnode {
	st := p.i
	if p.s[p.i] == '"' || p.s[p.i] == '/' || p.s[p.i] == '[' || p.s[p.i] == '{' {
		return p.parseValue("", st)
	}
	save := p.i
	w := p.word(true)
	if w == "" {
		p.fail("unexpected character " + string(p.s[p.i]))
		return nil
	}
	if p.i < p.end && p.s[p.i] == ':' {
		p.i++
		field := w
		if field == "_exists_" {
			v := p.word(false)
			return &lnode{op: "leaf", kind: "exists", field: v, off: st, end: p.i}
		}
		if field == "_missing_" {
			v := p.word(false)
			return &lnode{op: "leaf", kind: "missing", field: v, off: st, end: p.i}
		}
		if p.i < p.end && p.s[p.i] == '(' {
			p.i++
			x := p.parseSeq()
			p.skip()
			if p.err == nil && (p.i >= p.end || p.s[p.i] != ')') {
				p.fail("expected )")
			}
			if p.err != nil {
				return nil
			}
			p.i++
			if x == nil {
				p.fail("empty parentheses")
				return nil
			}
			setField(x, field)
			x.off = st
			return x
		}
		if p.i < p.end && strings.IndexByte("<>", p.s[p.i]) >= 0 {
			op := string(p.s[p.i])
			p.i++
			if p.i < p.end && p.s[p.i] == '=' {
				op += "="
				p.i++
			}
			v := p.value()
			return &lnode{op: "leaf", kind: "cmp", field: field, cmp: op, val: v, off: st, end: p.i}
		}
		return p.parseValue(field, st)
	}
	// KQL: field <op> value
	if p.kql {
		q := p.i
		p.skip()
		for _, op := range []string{">=", "<=", ">", "<"} {
			if strings.HasPrefix(p.s[p.i:p.end], op) {
				p.i += len(op)
				p.skip()
				v := p.value()
				return &lnode{op: "leaf", kind: "cmp", field: w, cmp: op, val: v, off: st, end: p.i}
			}
		}
		p.i = q
	}
	p.i = save
	return p.parseValue("", st)
}

func setField(n *lnode, f string) {
	if n.op == "leaf" {
		if n.field == "" {
			n.field = f
		}
		return
	}
	for _, k := range n.kids {
		setField(k, f)
	}
}

func (p *lparser) value() string {
	p.skip()
	if p.i < p.end && p.s[p.i] == '"' {
		s, _ := p.quoted()
		return s
	}
	return p.word(false)
}

func (p *lparser) quoted() (string, bool) {
	j := p.i + 1
	var sb strings.Builder
	for j < p.end {
		if p.s[j] == '\\' && j+1 < p.end {
			sb.WriteByte(p.s[j+1])
			j += 2
			continue
		}
		if p.s[j] == '"' {
			p.i = j + 1
			return sb.String(), true
		}
		sb.WriteByte(p.s[j])
		j++
	}
	p.fail("unterminated phrase")
	return "", false
}

func (p *lparser) parseValue(field string, st int) *lnode {
	if p.i >= p.end {
		p.fail("expected a value")
		return nil
	}
	c := p.s[p.i]
	var n *lnode
	switch {
	case c == '"':
		s, ok := p.quoted()
		if !ok {
			return nil
		}
		n = &lnode{op: "leaf", kind: "phrase", field: field, val: s, off: st}
		if p.i < p.end && p.s[p.i] == '~' { // proximity
			p.i++
			p.word(false)
			n.kind = "fuzzy"
		}
	case c == '[' || c == '{':
		close := byte(']')
		loInc := c == '['
		p.i++
		lo := p.rangeWord()
		p.skip()
		if !p.peekWord("TO") && !p.peekWord("to") {
			p.fail("expected TO in range")
			return nil
		}
		p.i += 2
		hi := p.rangeWord()
		p.skip()
		hiInc := true
		if p.i < p.end && (p.s[p.i] == ']' || p.s[p.i] == '}') {
			hiInc = p.s[p.i] == ']'
			p.i++
		} else {
			p.fail("expected " + string(close))
			return nil
		}
		n = &lnode{op: "leaf", kind: "range", field: field, lo: lo, hi: hi, loInc: loInc, hiInc: hiInc, off: st}
	case c == '/':
		j := strings.IndexByte(p.s[p.i+1:p.end], '/')
		if j < 0 {
			p.fail("unterminated regular expression")
			return nil
		}
		n = &lnode{op: "leaf", kind: "regex", field: field, val: p.s[p.i+1 : p.i+1+j], off: st}
		p.i += j + 2
	default:
		w := p.word(false)
		if w == "" {
			p.fail("unexpected character " + string(p.s[p.i]))
			return nil
		}
		// fuzzy ~ and boost ^ suffixes
		kind := "term"
		raw := w
		if i := strings.IndexByte(raw, '^'); i >= 0 {
			p.boosts = append(p.boosts, st)
			raw = raw[:i]
		}
		if i := strings.IndexByte(raw, '~'); i >= 0 {
			raw = raw[:i]
			kind = "fuzzy"
		}
		if kind == "term" && strings.ContainsAny(raw, "*?") {
			kind = "wild"
		}
		n = &lnode{op: "leaf", kind: kind, field: field, val: raw, off: st}
	}
	if p.i < p.end && p.s[p.i] == '^' { // boost after a phrase/range
		p.boosts = append(p.boosts, st)
		p.i++
		p.word(false)
	}
	n.end = p.i
	return n
}

func (p *lparser) rangeWord() string {
	p.skip()
	if p.i < p.end && p.s[p.i] == '"' {
		s, _ := p.quoted()
		return s
	}
	st := p.i
	for p.i < p.end && strings.IndexByte(" \t\r\n]}", p.s[p.i]) < 0 {
		p.i++
	}
	return p.s[st:p.i]
}

// parseLucene parses src[off:end]; kql selects KQL operators and the implicit AND.
func parseLucene(src string, off, end int, kql, implAnd bool) (*lnode, *lparser) {
	p := &lparser{s: src, i: off, end: end, kql: kql, implAnd: implAnd}
	n := p.parseSeq()
	if p.err == nil {
		p.skip()
		if p.i < p.end {
			p.fail("unexpected " + string(p.s[p.i]))
		}
	}
	return n, p
}
