package spl

import (
	"strings"
)

// Expression kinds shared by `where`, `eval`, stats arguments and the search command.
type kind int

const (
	kNum   kind = iota // s = literal text
	kStr               // s = unescaped value; wild = contains an unescaped *
	kField             // s = field name
	kCall              // s = lower case function name, args
	kBin               // s = operator (and, or, =, !=, <, +, ., like ...), args[0], args[1]
	kNot               // args[0]
	kNeg               // args[0]
	kIn                // args[0] = field/expr, args[1:] = values
	kTerm              // bare search term: s = text, wild, quoted
	kTime              // search earliest/latest: s = "earliest" | "latest", args[0] = kStr holding the modifier
)

type expr struct {
	k      kind
	s      string
	args   []*expr
	off    int // byte offsets into the whole source text
	end    int
	wild   bool
	quoted bool
}

// ---- eval-mode lexer ----

type tkind int

const (
	tEOF tkind = iota
	tNum
	tStr   // double quoted
	tIdent // bare identifier or single quoted field
	tWord  // starts with a digit but is not a number (1h, 5m)
	tOp
)

type tok struct {
	k      tkind
	s      string
	off    int
	end    int
	quoted bool // single quoted identifier
}

func isIdStart(c byte) bool {
	return c == '_' || c == '@' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
func isIdByte(c byte) bool {
	return isIdStart(c) || c >= '0' && c <= '9' || c == '.' || c == ':' || c == '{' || c == '}'
}

// lex tokenizes text[base:...]; offsets are relative to the whole source, so base is added to every offset.
func lex(text string, base int) ([]tok, *lexErr) {
	var out []tok
	i := 0
	for i < len(text) {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '"' || c == '\'':
			j := i + 1
			var sb strings.Builder
			closed := false
			for j < len(text) {
				if text[j] == '\\' && j+1 < len(text) {
					n := text[j+1]
					switch {
					case n == 'n':
						sb.WriteByte('\n')
					case n == 't':
						sb.WriteByte('\t')
					case n == '"' || n == '\'' || n == '\\':
						sb.WriteByte(n)
					default:
						sb.WriteByte('\\')
						sb.WriteByte(n)
					}
					j += 2
					continue
				}
				if text[j] == c {
					closed = true
					j++
					break
				}
				sb.WriteByte(text[j])
				j++
			}
			if !closed {
				return out, &lexErr{base + i, "unterminated string"}
			}
			k := tStr
			if c == '\'' {
				k = tIdent
			}
			out = append(out, tok{k: k, s: sb.String(), off: base + i, end: base + j, quoted: c == '\''})
			i = j
		case c >= '0' && c <= '9' || c == '.' && i+1 < len(text) && text[i+1] >= '0' && text[i+1] <= '9':
			j := i
			for j < len(text) && (text[j] >= '0' && text[j] <= '9' || text[j] == '.' || text[j] >= 'a' && text[j] <= 'z' || text[j] >= 'A' && text[j] <= 'Z' || text[j] == '_') {
				j++
			}
			k := tNum
			if strings.IndexFunc(text[i:j], func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' }) >= 0 {
				k = tWord
				// 1e5 style exponents are numbers
				if _, ok := parseNum(text[i:j]); ok {
					k = tNum
				}
			}
			out = append(out, tok{k: k, s: text[i:j], off: base + i, end: base + j})
			i = j
		case isIdStart(c):
			j := i + 1
			for j < len(text) && isIdByte(text[j]) {
				j++
			}
			// a trailing dot is the concatenation operator, not part of the name
			for j > i+1 && text[j-1] == '.' {
				j--
			}
			out = append(out, tok{k: tIdent, s: text[i:j], off: base + i, end: base + j})
			i = j
		default:
			n := 1
			if i+1 < len(text) {
				switch text[i : i+2] {
				case "<=", ">=", "!=", "==", "<>":
					n = 2
				}
			}
			out = append(out, tok{k: tOp, s: text[i : i+n], off: base + i, end: base + i + n})
			i += n
		}
	}
	return out, nil
}

type lexErr struct {
	off int
	msg string
}

func parseNum(s string) (float64, bool) {
	var f float64
	var rest string
	n, _ := sscanFloat(s, &f, &rest)
	return f, n == 1 && rest == ""
}

// ---- parser ----

type parser struct {
	toks  []tok
	p     int
	end   int // end offset of the whole text (for EOF errors)
	err   *lexErr
	depth int
	nodes int
}

func (p *parser) peek() tok {
	if p.p < len(p.toks) {
		return p.toks[p.p]
	}
	return tok{k: tEOF, off: p.end, end: p.end}
}
func (p *parser) next() tok { t := p.peek(); p.p++; return t }
func (p *parser) fail(t tok, msg string) {
	if p.err == nil {
		p.err = &lexErr{t.off, msg}
	}
}
func (p *parser) isKw(t tok, kw string) bool {
	return t.k == tIdent && !t.quoted && strings.EqualFold(t.s, kw)
}
func (p *parser) isOp(s string) bool { t := p.peek(); return t.k == tOp && t.s == s }

// parseExpr parses an eval expression with the usual precedence: or < and < not < comparison < concat/+/- < * / % < unary.
func (p *parser) parseExpr() *expr {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxDepth {
		p.fail(p.peek(), "expression is nested too deeply")
		return &expr{k: kNum, s: "0"}
	}
	return p.parseOr()
}

const maxDepth = 100

const maxTerms = 500

func (p *parser) parseOr() *expr {
	l := p.parseAnd()
	for p.err == nil {
		t := p.peek()
		if p.isKw(t, "or") || p.isKw(t, "xor") {
			p.next()
			r := p.parseAnd()
			l = &expr{k: kBin, s: strings.ToLower(t.s), args: []*expr{l, r}, off: l.off, end: r.end}
		} else {
			break
		}
	}
	return l
}

func (p *parser) parseAnd() *expr {
	l := p.parseNot()
	for p.err == nil && p.isKw(p.peek(), "and") {
		p.next()
		r := p.parseNot()
		l = &expr{k: kBin, s: "and", args: []*expr{l, r}, off: l.off, end: r.end}
	}
	return l
}

func (p *parser) parseNot() *expr {
	t := p.peek()
	if p.isKw(t, "not") {
		p.next()
		p.depth++
		defer func() { p.depth-- }()
		if p.depth > maxDepth {
			p.fail(t, "expression is nested too deeply")
			return &expr{k: kNum, s: "0"}
		}
		x := p.parseNot()
		return &expr{k: kNot, args: []*expr{x}, off: t.off, end: x.end}
	}
	return p.parseCmp()
}

func (p *parser) parseCmp() *expr {
	l := p.parseAdd()
	for p.err == nil {
		t := p.peek()
		switch {
		case t.k == tOp && (t.s == "=" || t.s == "==" || t.s == "!=" || t.s == "<>" || t.s == "<" || t.s == ">" || t.s == "<=" || t.s == ">="):
			p.next()
			r := p.parseAdd()
			op := t.s
			if op == "==" {
				op = "="
			}
			if op == "<>" {
				op = "!="
			}
			l = &expr{k: kBin, s: op, args: []*expr{l, r}, off: l.off, end: r.end}
		case p.isKw(t, "like"):
			p.next()
			r := p.parseAdd()
			l = &expr{k: kBin, s: "like", args: []*expr{l, r}, off: l.off, end: r.end}
		default:
			return l
		}
	}
	return l
}

func (p *parser) parseAdd() *expr {
	l := p.parseMul()
	for p.err == nil {
		t := p.peek()
		if t.k == tOp && (t.s == "+" || t.s == "-" || t.s == ".") {
			p.next()
			r := p.parseMul()
			l = &expr{k: kBin, s: t.s, args: []*expr{l, r}, off: l.off, end: r.end}
		} else {
			break
		}
	}
	return l
}

func (p *parser) parseMul() *expr {
	l := p.parseUnary()
	for p.err == nil {
		t := p.peek()
		if t.k == tOp && (t.s == "*" || t.s == "/" || t.s == "%") {
			p.next()
			r := p.parseUnary()
			l = &expr{k: kBin, s: t.s, args: []*expr{l, r}, off: l.off, end: r.end}
		} else {
			break
		}
	}
	return l
}

func (p *parser) parseUnary() *expr {
	t := p.peek()
	if t.k == tOp && t.s == "-" {
		p.next()
		p.depth++
		defer func() { p.depth-- }()
		if p.depth > maxDepth {
			p.fail(t, "expression is nested too deeply")
			return &expr{k: kNum, s: "0"}
		}
		x := p.parseUnary()
		return &expr{k: kNeg, args: []*expr{x}, off: t.off, end: x.end}
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() *expr {
	t := p.next()
	if p.nodes++; p.nodes > 4*maxTerms {
		p.fail(t, "expression has too many terms")
		return &expr{k: kNum, s: "0", off: t.off, end: t.end}
	}
	switch {
	case t.k == tNum:
		return &expr{k: kNum, s: t.s, off: t.off, end: t.end}
	case t.k == tWord:
		p.fail(t, "unexpected "+t.s)
	case t.k == tStr:
		return &expr{k: kStr, s: t.s, off: t.off, end: t.end, quoted: true}
	case t.k == tIdent && t.quoted:
		return &expr{k: kField, s: t.s, off: t.off, end: t.end}
	case t.k == tIdent:
		if n := p.peek(); n.k == tOp && n.s == "(" && n.off == t.end {
			p.next()
			var args []*expr
			if !p.isOp(")") {
				for p.err == nil {
					args = append(args, p.parseExpr())
					if p.isOp(",") {
						p.next()
						continue
					}
					break
				}
			}
			c := p.next()
			if c.k != tOp || c.s != ")" {
				p.fail(c, "expected )")
			}
			return &expr{k: kCall, s: strings.ToLower(t.s), args: args, off: t.off, end: c.end}
		}
		low := strings.ToLower(t.s)
		if low == "true" || low == "false" {
			return &expr{k: kNum, s: low, off: t.off, end: t.end}
		}
		return &expr{k: kField, s: t.s, off: t.off, end: t.end}
	case t.k == tOp && t.s == "(":
		x := p.parseExpr()
		c := p.next()
		if c.k != tOp || c.s != ")" {
			p.fail(c, "expected )")
		}
		x.off, x.end = t.off, c.end
		return x
	}
	p.fail(t, "unexpected "+describe(t))
	return &expr{k: kNum, s: "0", off: t.off, end: t.end}
}

func describe(t tok) string {
	if t.k == tEOF {
		return "end of expression"
	}
	return "\"" + t.s + "\""
}
