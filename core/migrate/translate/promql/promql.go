// Package promql validates PromQL and passes it through, rewriting label and metric names through the OTel mapping
// hints and reporting unsupported (unknown) functions. Names that are not valid classic PromQL identifiers
// (service.name) are written in the UTF-8 quoted syntax of Prometheus 3 and flagged with a warning.
package promql

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

func init() { translate.RegisterBuiltin(Translator{}) }

// Translator implements translate.Translator for PromQL.
type Translator struct{}

func (Translator) ID() string     { return "promql" }
func (Translator) From() []string { return []string{translate.PromQL} }
func (Translator) To() []string   { return []string{translate.PromQL} }

func (Translator) Translate(ctx context.Context, req translate.TranslateRequest) (translate.TranslateResult, error) {
	col := translate.NewCollector(req.Text)
	p := &parser{col: col, src: req.Text, m: translate.NewMapper(translate.PromQL, req.Hints), h: req.Hints}
	toks, le := lex(req.Text)
	if le != nil {
		col.Unsupp("syntax", le.off, 1, "%s", le.msg)
		return col.Result("", translate.PromQL), nil
	}
	if len(toks) == 0 {
		col.Unsupp("syntax", 0, 0, "empty query")
		return col.Result("", translate.PromQL), nil
	}
	p.toks = toks
	p.parseExpr(0)
	if p.err == nil && p.i < len(p.toks) {
		p.fail(p.toks[p.i], "unexpected "+p.toks[p.i].s)
	}
	if p.err != nil {
		col.Unsupp("syntax", p.err.off, max(1, p.err.length), "%s", p.err.msg)
		return col.Result("", translate.PromQL), nil
	}
	return col.Result(p.apply(), translate.PromQL), nil
}

type perr struct {
	off, length int
	msg         string
}

type edit struct {
	off, end int
	text     string
}

type parser struct {
	col   *translate.Collector
	src   string
	toks  []token
	i     int
	m     *translate.Mapper
	h     translate.Hints
	err   *perr
	edits []edit
	depth int
}

func (p *parser) fail(t token, msg string) {
	if p.err == nil {
		p.err = &perr{t.off, t.end - t.off, msg}
	}
}

func (p *parser) peek() token {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	n := len(p.src)
	return token{k: tEOF, off: n, end: n}
}

func (p *parser) next() token { t := p.peek(); p.i++; return t }

func (p *parser) isOp(s string) bool { t := p.peek(); return t.k == tOp && t.s == s }

func (p *parser) isKw(s string) bool {
	t := p.peek()
	return t.k == tIdent && strings.EqualFold(t.s, s)
}

func (p *parser) expectOp(s string) token {
	t := p.next()
	if t.k != tOp || t.s != s {
		p.fail(t, "expected "+s)
	}
	return t
}

func (p *parser) apply() string {
	sort.Slice(p.edits, func(i, j int) bool { return p.edits[i].off < p.edits[j].off })
	var sb strings.Builder
	last := 0
	for _, e := range p.edits {
		if e.off < last {
			continue
		}
		sb.WriteString(p.src[last:e.off])
		sb.WriteString(e.text)
		last = e.end
	}
	sb.WriteString(p.src[last:])
	return sb.String()
}

var labelRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
var metricRe = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

func unq(s string) string {
	if len(s) >= 2 {
		s = s[1 : len(s)-1]
	}
	return s
}

// labelEdit rewrites a label name token (identifier or quoted string).
func (p *parser) labelEdit(t token, inString bool) {
	name := t.s
	if t.k == tStr {
		name = unq(t.s)
	}
	if name == "le" || name == "__name__" || name == "quantile" {
		return
	}
	to, changed := p.m.Field(name)
	if !changed {
		return
	}
	txt := to
	switch {
	case inString:
		// the string literal holds the label name: keep the quote style
		q := t.s[:1]
		txt = q + to + q
	case !labelRe.MatchString(to):
		txt = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(to) + `"`
		p.col.Warn(t.off, t.end-t.off, "label %q is written as the UTF-8 quoted name %q, which needs Prometheus 3 (or the utf8-names feature)", name, to)
	}
	p.edits = append(p.edits, edit{t.off, t.end, txt})
}

func (p *parser) labelList() {
	p.expectOp("(")
	for p.err == nil && !p.isOp(")") {
		t := p.next()
		if t.k != tIdent && t.k != tStr {
			p.fail(t, "expected a label name")
			return
		}
		p.labelEdit(t, false)
		if p.isOp(",") {
			p.next()
		} else if !p.isOp(")") {
			p.fail(p.peek(), "expected , or )")
		}
	}
	p.expectOp(")")
}

var precedence = map[string]int{"or": 1, "and": 2, "unless": 2, "==": 3, "!=": 3, "<": 3, ">": 3, "<=": 3, ">=": 3, "+": 4, "-": 4, "*": 5, "/": 5, "%": 5, "atan2": 5, "^": 6}

func (p *parser) binop() (string, bool) {
	t := p.peek()
	switch {
	case t.k == tOp:
		if _, ok := precedence[t.s]; ok {
			return t.s, true
		}
	case t.k == tIdent:
		l := strings.ToLower(t.s)
		if l == "or" || l == "and" || l == "unless" || l == "atan2" {
			return l, true
		}
	}
	return "", false
}

func (p *parser) parseExpr(min int) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > 200 {
		p.fail(p.peek(), "expression is nested too deeply")
		return
	}
	p.parseUnary()
	for p.err == nil {
		op, ok := p.binop()
		if !ok || precedence[op] < min {
			return
		}
		cmp := precedence[op] == 3
		p.next()
		if p.isKw("bool") {
			if !cmp {
				p.fail(p.peek(), "bool is only allowed on comparisons")
			}
			p.next()
		}
		if p.isKw("on") || p.isKw("ignoring") {
			p.next()
			p.labelList()
			if p.isKw("group_left") || p.isKw("group_right") {
				p.next()
				if p.isOp("(") {
					p.labelList()
				}
			}
		}
		next := precedence[op] + 1
		if op == "^" {
			next = precedence[op]
		}
		p.parseExpr(next)
	}
}

func (p *parser) parseUnary() {
	t := p.peek()
	if t.k == tOp && (t.s == "-" || t.s == "+") {
		p.next()
		p.parseUnary()
		return
	}
	p.parsePostfix()
}

func (p *parser) parsePostfix() {
	p.parsePrimary()
	for p.err == nil {
		switch {
		case p.isOp("["):
			p.next()
			if t := p.next(); t.k != tDur {
				p.fail(t, "expected a duration")
				return
			}
			if p.isOp(":") { // subquery
				p.next()
				if p.peek().k == tDur {
					p.next()
				}
			}
			p.expectOp("]")
		case p.isKw("offset"):
			p.next()
			if p.isOp("-") {
				p.next()
			}
			if t := p.next(); t.k != tDur {
				p.fail(t, "expected a duration after offset")
				return
			}
		case p.isOp("@"):
			p.next()
			t := p.next()
			switch {
			case t.k == tNum:
			case t.k == tOp && t.s == "-":
				if n := p.next(); n.k != tNum {
					p.fail(n, "expected a timestamp after @")
				}
			case t.k == tIdent && (t.s == "start" || t.s == "end"):
				p.expectOp("(")
				p.expectOp(")")
			default:
				p.fail(t, "expected a timestamp, start() or end() after @")
			}
		default:
			return
		}
	}
}

func (p *parser) parsePrimary() {
	t := p.next()
	switch t.k {
	case tNum:
		return
	case tStr:
		return
	case tOp:
		switch t.s {
		case "(":
			p.parseExpr(0)
			p.expectOp(")")
			return
		case "{":
			p.i--
			p.parseSelector(nil)
			return
		}
	case tIdent:
		low := strings.ToLower(t.s)
		if (low == "inf" || low == "nan") && !p.isOp("(") && !p.isOp("{") {
			return
		}
		if p.isOp("(") {
			p.parseCall(t)
			return
		}
		if _, ok := aggs[low]; ok && (p.isKw("by") || p.isKw("without")) {
			p.parseCall(t)
			return
		}
		p.i--
		p.parseSelector(&t)
		p.i = max(p.i, 0)
		return
	}
	p.fail(t, "unexpected "+describe(t))
}

func describe(t token) string {
	if t.k == tEOF {
		return "end of query"
	}
	return `"` + t.s + `"`
}

func (p *parser) parseCall(name token) {
	low := strings.ToLower(name.s)
	ag, isAgg := aggs[low]
	spec, isFn := funcs[low]
	switch {
	case isAgg:
		if ag.exp {
			p.col.Warn(name.off, name.end-name.off, "%s is experimental in Prometheus and needs --enable-feature=promql-experimental-functions", low)
		}
		if p.isKw("by") || p.isKw("without") {
			p.next()
			p.labelList()
		}
	case isFn:
		if spec.exp {
			p.col.Warn(name.off, name.end-name.off, "%s is experimental in Prometheus and needs --enable-feature=promql-experimental-functions", low)
		}
	default:
		p.col.Unsupp("function "+low, name.off, name.end-name.off, "unknown PromQL function %s(); it is not available in Prometheus", low)
		p.err = nil
	}
	p.expectOp("(")
	argc := 0
	for p.err == nil && !p.isOp(")") {
		at := p.peek()
		// string arguments naming labels
		if at.k == tStr && p.labelArg(low, argc) {
			p.next()
			p.labelEdit(at, true)
		} else {
			p.parseExpr(0)
		}
		argc++
		if p.isOp(",") {
			p.next()
		} else if !p.isOp(")") {
			p.fail(p.peek(), "expected , or )")
		}
	}
	end := p.expectOp(")")
	if isAgg {
		want := 1
		if ag.param {
			want = 2
		}
		if argc != want && p.err == nil {
			p.fail(name, "aggregation "+low+" takes "+itoa(want)+" argument(s), got "+itoa(argc))
		}
		if p.isKw("by") || p.isKw("without") {
			p.next()
			p.labelList()
		}
	} else if isFn && p.err == nil {
		if argc < spec.min || spec.max >= 0 && argc > spec.max {
			p.fail(name, "function "+low+" got "+itoa(argc)+" argument(s)")
		}
	}
	_ = end
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// labelArg says whether argument index i of the function is a literal label name.
func (p *parser) labelArg(fn string, i int) bool {
	switch fn {
	case "label_replace":
		return i == 1 || i == 3
	case "label_join":
		return i == 1 || i >= 3
	case "count_values":
		return i == 0
	}
	return false
}

// parseSelector parses [metric] [{matchers}]. name is the already consumed metric token (rewound).
func (p *parser) parseSelector(name *token) {
	var metric *token
	if name != nil {
		t := p.next()
		metric = &t
	}
	hasMatchers := false
	var openBrace *token
	nonEmpty := false
	if p.isOp("{") {
		b := p.next()
		openBrace = &b
		for p.err == nil && !p.isOp("}") {
			t := p.next()
			if t.k != tIdent && t.k != tStr {
				p.fail(t, "expected a label name")
				return
			}
			if t.k == tStr && (p.isOp(",") || p.isOp("}")) { // quoted metric name (Prometheus 3)
				p.metricEdit(t, true, nil, nil)
				nonEmpty = true
			} else {
				op := p.next()
				if op.k != tOp || (op.s != "=" && op.s != "!=" && op.s != "=~" && op.s != "!~") {
					p.fail(op, "expected a matcher operator (=, !=, =~, !~)")
					return
				}
				v := p.next()
				if v.k != tStr {
					p.fail(v, "expected a quoted label value")
					return
				}
				p.labelEdit(t, false)
				hasMatchers = true
				val := unq(v.s)
				if !(op.s == "=" && val == "" || op.s == "=~" && (val == ".*" || val == "") || op.s == "!=" && val != "" && false) {
					nonEmpty = true
				}
				if t.s == "__name__" {
					nonEmpty = true
				}
			}
			if p.isOp(",") {
				p.next()
			} else if !p.isOp("}") {
				p.fail(p.peek(), "expected , or }")
				return
			}
		}
		p.expectOp("}")
	}
	if p.err != nil {
		return
	}
	if metric == nil && openBrace == nil {
		p.fail(p.peek(), "expected a selector")
		return
	}
	if metric == nil && !nonEmpty {
		p.fail(*openBrace, "vector selector must contain at least one non-empty matcher")
		return
	}
	if metric != nil {
		p.metricEdit(*metric, false, openBrace, &hasMatchers)
	}
}

func (p *parser) metricEdit(t token, quoted bool, brace *token, hasMatchers *bool) {
	name := t.s
	if quoted {
		name = unq(t.s)
	}
	to, ok := p.h.MetricMap[name]
	if !ok || to == name {
		return
	}
	switch {
	case quoted:
		p.edits = append(p.edits, edit{t.off, t.end, `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(to) + `"`})
	case metricRe.MatchString(to):
		p.edits = append(p.edits, edit{t.off, t.end, to})
	default:
		p.col.Warn(t.off, t.end-t.off, "metric %q is written as the UTF-8 quoted name %q, which needs Prometheus 3 (or the utf8-names feature)", name, to)
		q := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(to) + `"`
		if brace == nil {
			p.edits = append(p.edits, edit{t.off, t.end, "{" + q + "}"})
			return
		}
		sep := ", "
		if hasMatchers != nil && !*hasMatchers {
			sep = ""
		}
		p.edits = append(p.edits, edit{t.off, t.end, ""}, edit{brace.end, brace.end, q + sep})
	}
}
