package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The expression language of WORKFLOWS 3.5: a small grammar with CEL naming, so a later move to CEL stays a superset. Literals,
// params.*, steps.<id>.{status,output,rowsWritten,error}, run.*, now, loop variables, comparison, boolean operators, arithmetic,
// size, has, contains, startsWith, endsWith, duration, lower, upper, string, int, min, max, list indexing. There are no loops, no
// recursion, no user functions, no I/O and no regular expressions, so every expression terminates; evaluation has a step budget
// and a size cap on top. Step ids contain hyphens: after `steps.` the next name may too.

// Expression limits.
const (
	maxExprLen    = 1024
	maxExprNodes  = 256
	maxExprDepth  = 24
	evalBudget    = 20000
	maxStringSize = 64 << 10
	maxListLit    = 256
)

// ErrExpr is wrapped by every parse and evaluation error (rule WF020 at validation, `invalid` at run time).
var ErrExpr = errors.New("expression error")

func exprErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrExpr, fmt.Sprintf(format, a...))
}

type node struct {
	kind  string // num, str, bool, null, name, member, index, call, unary, binary, list
	op    string
	num   float64
	str   string
	b     bool
	left  *node
	right *node
	args  []*node
}

type exprParser struct {
	s     string
	i     int
	nodes int
	depth int
}

// parseExpr parses one expression (the text between ${ and }).
func parseExpr(src string) (*node, error) {
	if len(src) > maxExprLen {
		return nil, exprErr("expression is longer than %d characters", maxExprLen)
	}
	p := &exprParser{s: src}
	n, err := p.or()
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.i < len(p.s) {
		return nil, exprErr("unexpected %q at position %d", string(p.s[p.i]), p.i)
	}
	return n, nil
}

func (p *exprParser) ws() {
	for p.i < len(p.s) && (p.s[p.i] == ' ' || p.s[p.i] == '\t' || p.s[p.i] == '\n') {
		p.i++
	}
}

func (p *exprParser) mk(n *node) (*node, error) {
	p.nodes++
	if p.nodes > maxExprNodes {
		return nil, exprErr("expression is too large")
	}
	return n, nil
}

func (p *exprParser) eat(tok string) bool {
	p.ws()
	if strings.HasPrefix(p.s[p.i:], tok) {
		p.i += len(tok)
		return true
	}
	return false
}

func (p *exprParser) enter() error {
	p.depth++
	if p.depth > maxExprDepth {
		return exprErr("expression is nested too deeply")
	}
	return nil
}

func (p *exprParser) or() (*node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	defer func() { p.depth-- }()
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.eat("||") {
		r, err := p.and()
		if err != nil {
			return nil, err
		}
		if l, err = p.mk(&node{kind: "binary", op: "||", left: l, right: r}); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func (p *exprParser) and() (*node, error) {
	l, err := p.cmp()
	if err != nil {
		return nil, err
	}
	for p.eat("&&") {
		r, err := p.cmp()
		if err != nil {
			return nil, err
		}
		if l, err = p.mk(&node{kind: "binary", op: "&&", left: l, right: r}); err != nil {
			return nil, err
		}
	}
	return l, nil
}

func (p *exprParser) cmp() (*node, error) {
	l, err := p.add()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		op := ""
		for _, c := range []string{"==", "!=", "<=", ">=", "<", ">"} {
			if strings.HasPrefix(p.s[p.i:], c) {
				op = c
				break
			}
		}
		if op == "" {
			return l, nil
		}
		p.i += len(op)
		r, err := p.add()
		if err != nil {
			return nil, err
		}
		if l, err = p.mk(&node{kind: "binary", op: op, left: l, right: r}); err != nil {
			return nil, err
		}
	}
}

func (p *exprParser) add() (*node, error) {
	l, err := p.mul()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		if p.i >= len(p.s) || (p.s[p.i] != '+' && p.s[p.i] != '-') {
			return l, nil
		}
		op := string(p.s[p.i])
		p.i++
		r, err := p.mul()
		if err != nil {
			return nil, err
		}
		if l, err = p.mk(&node{kind: "binary", op: op, left: l, right: r}); err != nil {
			return nil, err
		}
	}
}

func (p *exprParser) mul() (*node, error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		if p.i >= len(p.s) || (p.s[p.i] != '*' && p.s[p.i] != '/' && p.s[p.i] != '%') {
			return l, nil
		}
		op := string(p.s[p.i])
		p.i++
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		if l, err = p.mk(&node{kind: "binary", op: op, left: l, right: r}); err != nil {
			return nil, err
		}
	}
}

func (p *exprParser) unary() (*node, error) {
	p.ws()
	if p.i < len(p.s) && (p.s[p.i] == '!' || p.s[p.i] == '-') && !strings.HasPrefix(p.s[p.i:], "!=") {
		op := string(p.s[p.i])
		p.i++
		if err := p.enter(); err != nil {
			return nil, err
		}
		defer func() { p.depth-- }()
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		return p.mk(&node{kind: "unary", op: op, left: x})
	}
	return p.postfix()
}

func isIdentStart(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func isIdentChar(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

func (p *exprParser) ident(hyphen bool) (string, error) {
	p.ws()
	st := p.i
	if p.i >= len(p.s) || !isIdentStart(p.s[p.i]) {
		return "", exprErr("a name is expected at position %d", p.i)
	}
	for p.i < len(p.s) && (isIdentChar(p.s[p.i]) || hyphen && p.s[p.i] == '-') {
		p.i++
	}
	return p.s[st:p.i], nil
}

func (p *exprParser) postfix() (*node, error) {
	x, err := p.primary()
	if err != nil {
		return nil, err
	}
	for {
		p.ws()
		if p.i >= len(p.s) {
			return x, nil
		}
		switch p.s[p.i] {
		case '.':
			p.i++
			hy := x.kind == "name" && x.str == "steps"
			name, err := p.ident(hy)
			if err != nil {
				return nil, err
			}
			p.ws()
			if p.i < len(p.s) && p.s[p.i] == '(' { // method call: x.contains(y)
				args, err := p.callArgs()
				if err != nil {
					return nil, err
				}
				if x, err = p.mk(&node{kind: "call", str: name, args: append([]*node{x}, args...)}); err != nil {
					return nil, err
				}
				continue
			}
			if x, err = p.mk(&node{kind: "member", str: name, left: x}); err != nil {
				return nil, err
			}
		case '[':
			p.i++
			idx, err := p.or()
			if err != nil {
				return nil, err
			}
			if !p.eat("]") {
				return nil, exprErr("] is expected")
			}
			if x, err = p.mk(&node{kind: "index", left: x, right: idx}); err != nil {
				return nil, err
			}
		default:
			return x, nil
		}
	}
}

func (p *exprParser) callArgs() ([]*node, error) {
	if !p.eat("(") {
		return nil, exprErr("( is expected")
	}
	var args []*node
	if p.eat(")") {
		return args, nil
	}
	for {
		a, err := p.or()
		if err != nil {
			return nil, err
		}
		args = append(args, a)
		if len(args) > 8 {
			return nil, exprErr("too many arguments")
		}
		if p.eat(")") {
			return args, nil
		}
		if !p.eat(",") {
			return nil, exprErr(", or ) is expected")
		}
	}
}

func (p *exprParser) primary() (*node, error) {
	p.ws()
	if p.i >= len(p.s) {
		return nil, exprErr("the expression ends too early")
	}
	c := p.s[p.i]
	switch {
	case c == '(':
		p.i++
		x, err := p.or()
		if err != nil {
			return nil, err
		}
		if !p.eat(")") {
			return nil, exprErr(") is expected")
		}
		return x, nil
	case c == '[':
		p.i++
		var items []*node
		if !p.eat("]") {
			for {
				a, err := p.or()
				if err != nil {
					return nil, err
				}
				items = append(items, a)
				if len(items) > maxListLit {
					return nil, exprErr("list literal is too long")
				}
				if p.eat("]") {
					break
				}
				if !p.eat(",") {
					return nil, exprErr(", or ] is expected")
				}
			}
		}
		return p.mk(&node{kind: "list", args: items})
	case c == '\'' || c == '"':
		p.i++
		var sb strings.Builder
		for {
			if p.i >= len(p.s) {
				return nil, exprErr("a string is not closed")
			}
			d := p.s[p.i]
			p.i++
			if d == c {
				break
			}
			if d == '\\' {
				if p.i >= len(p.s) {
					return nil, exprErr("a string is not closed")
				}
				e := p.s[p.i]
				p.i++
				switch e {
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				case '\\', '\'', '"':
					sb.WriteByte(e)
				default:
					return nil, exprErr("unknown escape \\%c", e)
				}
				continue
			}
			sb.WriteByte(d)
			if sb.Len() > maxStringSize {
				return nil, exprErr("string literal is too long")
			}
		}
		return p.mk(&node{kind: "str", str: sb.String()})
	case c >= '0' && c <= '9':
		st := p.i
		for p.i < len(p.s) && (p.s[p.i] >= '0' && p.s[p.i] <= '9' || p.s[p.i] == '.') {
			p.i++
		}
		f, err := strconv.ParseFloat(p.s[st:p.i], 64)
		if err != nil {
			return nil, exprErr("bad number %q", p.s[st:p.i])
		}
		return p.mk(&node{kind: "num", num: f})
	case isIdentStart(c):
		name, _ := p.ident(false)
		switch name {
		case "true", "false":
			return p.mk(&node{kind: "bool", b: name == "true"})
		case "null":
			return p.mk(&node{kind: "null"})
		}
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == '(' {
			args, err := p.callArgs()
			if err != nil {
				return nil, err
			}
			return p.mk(&node{kind: "call", str: name, args: args})
		}
		return p.mk(&node{kind: "name", str: name})
	}
	return nil, exprErr("unexpected %q at position %d", string(c), p.i)
}

// funcs is the allow list: name -> argument count (receiver included).
var funcs = map[string]int{"size": 1, "has": 1, "contains": 2, "startsWith": 2, "endsWith": 2, "duration": 1, "lower": 1, "upper": 1,
	"string": 1, "int": 1, "min": 2, "max": 2}

// Analysis is what an expression refers to, for the validator (WF008, WF020, WF021).
type Analysis struct {
	Params []string
	Steps  []string
	Names  []string // other root names (loop variables, run, now, loop)
	Err    error    // syntax error or unknown function
}

// Analyze parses src and lists its references.
func Analyze(src string) Analysis {
	n, err := parseExpr(src)
	if err != nil {
		return Analysis{Err: err}
	}
	var a Analysis
	var walk func(n *node)
	walk = func(n *node) {
		if n == nil {
			return
		}
		switch n.kind {
		case "member":
			if l := n.left; l != nil && l.kind == "name" {
				switch l.str {
				case "params":
					a.Params = append(a.Params, n.str)
				case "steps":
					a.Steps = append(a.Steps, n.str)
				}
			}
		case "name":
			a.Names = append(a.Names, n.str)
		case "call":
			if _, ok := funcs[n.str]; !ok {
				a.Err = exprErr("unknown function %s", n.str)
			} else if len(n.args) != funcs[n.str] {
				a.Err = exprErr("%s takes %d argument(s)", n.str, funcs[n.str])
			}
		}
		walk(n.left)
		walk(n.right)
		for _, c := range n.args {
			walk(c)
		}
	}
	walk(n)
	return a
}

// Segment is a piece of a template: literal text or an expression source.
type Segment struct {
	Text string
	Expr string
	IsEx bool
}

// SplitTemplate cuts s at ${...}. A `${` without a closing brace is an error (WF020); braces inside a string literal of the
// expression are honored.
func SplitTemplate(s string) ([]Segment, error) {
	var out []Segment
	for len(s) > 0 {
		i := strings.Index(s, "${")
		if i < 0 {
			out = append(out, Segment{Text: s})
			break
		}
		if i > 0 {
			out = append(out, Segment{Text: s[:i]})
		}
		rest := s[i+2:]
		end, q := -1, byte(0)
		for j := 0; j < len(rest); j++ {
			c := rest[j]
			switch {
			case q != 0:
				if c == '\\' {
					j++
				} else if c == q {
					q = 0
				}
			case c == '\'' || c == '"':
				q = c
			case c == '}':
				end = j
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return nil, exprErr("${ is not closed")
		}
		out = append(out, Segment{Expr: strings.TrimSpace(rest[:end]), IsEx: true})
		s = rest[end+1:]
	}
	return out, nil
}

// Env is the evaluation scope. Root holds params, steps, run, now, loop and the loop variables.
type Env struct {
	Root map[string]any
}

type evaluator struct {
	env    Env
	budget int
}

// Eval evaluates one expression source.
func Eval(src string, env Env) (any, error) {
	n, err := parseExpr(src)
	if err != nil {
		return nil, err
	}
	ev := &evaluator{env: env, budget: evalBudget}
	return ev.eval(n)
}

// EvalBool evaluates a condition; the result must be a boolean.
func EvalBool(src string, env Env) (bool, error) {
	v, err := Eval(src, env)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, exprErr("a condition must be true or false")
	}
	return b, nil
}

// Render evaluates a template. A string that is exactly one ${...} returns the typed value; otherwise the pieces are joined as text.
func Render(tmpl string, env Env) (any, error) {
	segs, err := SplitTemplate(tmpl)
	if err != nil {
		return nil, err
	}
	if len(segs) == 1 && segs[0].IsEx {
		return Eval(segs[0].Expr, env)
	}
	var sb strings.Builder
	for _, sg := range segs {
		if !sg.IsEx {
			sb.WriteString(sg.Text)
		} else {
			v, err := Eval(sg.Expr, env)
			if err != nil {
				return nil, err
			}
			sb.WriteString(text(v))
		}
		if sb.Len() > maxStringSize {
			return nil, exprErr("the text is longer than %d bytes", maxStringSize)
		}
	}
	return sb.String(), nil
}

// text is the string form of a value in a template.
func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1e15 {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	b, _ := json.Marshal(v)
	if len(b) > 4096 {
		b = b[:4096]
	}
	return string(b)
}

func (ev *evaluator) tick() error {
	ev.budget--
	if ev.budget < 0 {
		return exprErr("the expression is too expensive")
	}
	return nil
}

func (ev *evaluator) eval(n *node) (any, error) {
	if err := ev.tick(); err != nil {
		return nil, err
	}
	switch n.kind {
	case "num":
		return n.num, nil
	case "str":
		return n.str, nil
	case "bool":
		return n.b, nil
	case "null":
		return nil, nil
	case "list":
		out := make([]any, 0, len(n.args))
		for _, a := range n.args {
			v, err := ev.eval(a)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case "name":
		v, ok := ev.env.Root[n.str]
		if !ok {
			return nil, exprErr("unknown name %s", n.str)
		}
		return v, nil
	case "member":
		l, err := ev.eval(n.left)
		if err != nil {
			return nil, err
		}
		m, ok := l.(map[string]any)
		if !ok {
			return nil, exprErr("%s is not an object", n.str)
		}
		v, ok := m[n.str]
		if !ok {
			return nil, exprErr("no field %s", n.str)
		}
		return v, nil
	case "index":
		l, err := ev.eval(n.left)
		if err != nil {
			return nil, err
		}
		ix, err := ev.eval(n.right)
		if err != nil {
			return nil, err
		}
		switch c := l.(type) {
		case []any:
			f, ok := ix.(float64)
			if !ok || f != math.Trunc(f) || f < 0 || int(f) >= len(c) {
				return nil, exprErr("index out of range")
			}
			return c[int(f)], nil
		case map[string]any:
			k, ok := ix.(string)
			if !ok {
				return nil, exprErr("an object is indexed by text")
			}
			v, ok := c[k]
			if !ok {
				return nil, exprErr("no field %s", k)
			}
			return v, nil
		}
		return nil, exprErr("cannot index this value")
	case "unary":
		x, err := ev.eval(n.left)
		if err != nil {
			return nil, err
		}
		if n.op == "!" {
			b, ok := x.(bool)
			if !ok {
				return nil, exprErr("! needs true or false")
			}
			return !b, nil
		}
		f, ok := x.(float64)
		if !ok {
			return nil, exprErr("- needs a number")
		}
		return -f, nil
	case "binary":
		return ev.binary(n)
	case "call":
		return ev.call(n)
	}
	return nil, exprErr("bad expression")
}

func (ev *evaluator) binary(n *node) (any, error) {
	if n.op == "&&" || n.op == "||" { // short circuit, so a guarded reference is safe
		l, err := ev.eval(n.left)
		if err != nil {
			return nil, err
		}
		lb, ok := l.(bool)
		if !ok {
			return nil, exprErr("%s needs true or false", n.op)
		}
		if n.op == "&&" && !lb {
			return false, nil
		}
		if n.op == "||" && lb {
			return true, nil
		}
		r, err := ev.eval(n.right)
		if err != nil {
			return nil, err
		}
		rb, ok := r.(bool)
		if !ok {
			return nil, exprErr("%s needs true or false", n.op)
		}
		return rb, nil
	}
	l, err := ev.eval(n.left)
	if err != nil {
		return nil, err
	}
	r, err := ev.eval(n.right)
	if err != nil {
		return nil, err
	}
	switch n.op {
	case "==":
		return equal(l, r), nil
	case "!=":
		return !equal(l, r), nil
	case "<", "<=", ">", ">=":
		if ls, ok := l.(string); ok {
			rs, ok := r.(string)
			if !ok {
				return nil, exprErr("cannot compare text with a number")
			}
			return order(n.op, strings.Compare(ls, rs)), nil
		}
		lf, lok := l.(float64)
		rf, rok := r.(float64)
		if !lok || !rok {
			return nil, exprErr("%s compares two numbers or two texts", n.op)
		}
		c := 0
		if lf < rf {
			c = -1
		} else if lf > rf {
			c = 1
		}
		return order(n.op, c), nil
	case "+":
		if ls, ok := l.(string); ok {
			rs, ok := r.(string)
			if !ok {
				return nil, exprErr("+ joins two texts or adds two numbers")
			}
			if len(ls)+len(rs) > maxStringSize {
				return nil, exprErr("the text is too long")
			}
			return ls + rs, nil
		}
	}
	lf, lok := l.(float64)
	rf, rok := r.(float64)
	if !lok || !rok {
		return nil, exprErr("%s needs two numbers", n.op)
	}
	switch n.op {
	case "+":
		return lf + rf, nil
	case "-":
		return lf - rf, nil
	case "*":
		return lf * rf, nil
	case "/":
		if rf == 0 {
			return nil, exprErr("division by zero")
		}
		return lf / rf, nil
	case "%":
		if rf == 0 {
			return nil, exprErr("division by zero")
		}
		return math.Mod(lf, rf), nil
	}
	return nil, exprErr("bad operator")
}

func order(op string, c int) bool {
	switch op {
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	}
	return c >= 0
}

func equal(a, b any) bool {
	switch x := a.(type) {
	case nil:
		return b == nil
	case float64:
		y, ok := b.(float64)
		return ok && x == y
	case string:
		y, ok := b.(string)
		return ok && x == y
	case bool:
		y, ok := b.(bool)
		return ok && x == y
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func (ev *evaluator) call(n *node) (any, error) {
	if want, ok := funcs[n.str]; !ok || len(n.args) != want {
		return nil, exprErr("unknown function or wrong argument count: %s", n.str)
	}
	if n.str == "has" { // a macro: true when the reference resolves, never an error for a missing field
		_, err := ev.eval(n.args[0])
		return err == nil, nil
	}
	args := make([]any, len(n.args))
	for i, a := range n.args {
		v, err := ev.eval(a)
		if err != nil {
			return nil, err
		}
		args[i] = v
	}
	switch n.str {
	case "size":
		switch x := args[0].(type) {
		case string:
			return float64(utf8.RuneCountInString(x)), nil
		case []any:
			return float64(len(x)), nil
		case map[string]any:
			return float64(len(x)), nil
		}
		return nil, exprErr("size needs text, a list or an object")
	case "contains":
		switch x := args[0].(type) {
		case string:
			y, ok := args[1].(string)
			if !ok {
				return nil, exprErr("contains needs text")
			}
			return strings.Contains(x, y), nil
		case []any:
			for _, e := range x {
				if equal(e, args[1]) {
					return true, nil
				}
			}
			return false, nil
		}
		return nil, exprErr("contains needs text or a list")
	case "startsWith", "endsWith":
		x, ok1 := args[0].(string)
		y, ok2 := args[1].(string)
		if !ok1 || !ok2 {
			return nil, exprErr("%s needs text", n.str)
		}
		if n.str == "startsWith" {
			return strings.HasPrefix(x, y), nil
		}
		return strings.HasSuffix(x, y), nil
	case "duration":
		s, ok := args[0].(string)
		if !ok {
			return nil, exprErr("duration needs text such as 5m")
		}
		d, err := parseDuration(s)
		if err != nil {
			return nil, err
		}
		return float64(d / time.Millisecond), nil
	case "lower", "upper":
		s, ok := args[0].(string)
		if !ok {
			return nil, exprErr("%s needs text", n.str)
		}
		if n.str == "lower" {
			return strings.ToLower(s), nil
		}
		return strings.ToUpper(s), nil
	case "string":
		return text(args[0]), nil
	case "int":
		switch x := args[0].(type) {
		case float64:
			return math.Trunc(x), nil
		case string:
			f, err := strconv.ParseFloat(x, 64)
			if err != nil {
				return nil, exprErr("not a number")
			}
			return math.Trunc(f), nil
		}
		return nil, exprErr("int needs a number or text")
	case "min", "max":
		x, ok1 := args[0].(float64)
		y, ok2 := args[1].(float64)
		if !ok1 || !ok2 {
			return nil, exprErr("%s needs two numbers", n.str)
		}
		if n.str == "min" {
			return math.Min(x, y), nil
		}
		return math.Max(x, y), nil
	}
	return nil, exprErr("unknown function %s", n.str)
}

// parseDuration reads 90s, 5m, 2h, 1d, 500ms (a duration parameter and the duration function).
func parseDuration(s string) (time.Duration, error) {
	if len(s) < 2 || len(s) > 16 {
		return 0, exprErr("a duration looks like 500ms, 30s, 5m, 2h or 1d")
	}
	unit := map[string]time.Duration{"ms": time.Millisecond, "s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}
	for _, u := range []string{"ms", "s", "m", "h", "d", "w"} {
		if strings.HasSuffix(s, u) {
			n, err := strconv.ParseFloat(strings.TrimSuffix(s, u), 64)
			if err != nil || n < 0 || n > 1e6 {
				return 0, exprErr("a duration looks like 500ms, 30s, 5m, 2h or 1d")
			}
			return time.Duration(n * float64(unit[u])), nil
		}
	}
	return 0, exprErr("a duration looks like 500ms, 30s, 5m, 2h or 1d")
}
