// Package when is the Go twin of packages/sdk/src/when.ts: the `when` condition grammar of manifests and commands (G6.1). It is parsed by a small
// recursive descent parser and never evaluated as code; length, tokens and depth are bounded. The two implementations read the same vectors
// (tests/unit/fixtures/when-vectors.json), so they accept, refuse and evaluate the same inputs the same way.
package when

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	MaxLength = 512
	MaxTokens = 128
	MaxDepth  = 16
	MaxList   = 32
)

// Keys are the names a condition may read.
var Keys = []string{"route", "datasource.type", "user.roles", "selection.kind"}

// Context is what the keys hold. A nil Roles or an unset text is "not set".
type Context struct {
	Route         *string
	DatasourceTyp *string
	Roles         []string
	SelectionKind *string
}

// Error is a refusal: why, and the character offset.
type Error struct {
	Msg string
	At  int
}

func (e *Error) Error() string { return fmt.Sprintf("%s (at %d)", e.Msg, e.At) }

type kind int

const (
	nOr kind = iota
	nAnd
	nNot
	nEq
	nNe
	nIn
	nKey
	nStr
	nBool
	nList
)

// Node is one node of the parsed condition.
type Node struct {
	t    kind
	a    []*Node
	l, r *Node
	s    string
	b    bool
	list []string
}

type tok struct {
	k  string
	v  string
	at int
}

func bad(at int, f string, a ...any) error { return &Error{Msg: fmt.Sprintf(f, a...), At: at} }

func lex(src string) ([]tok, error) {
	var out []tok
	for i := 0; i < len(src); {
		c := src[i]
		if c == ' ' || c == '\t' {
			i++
			continue
		}
		if len(out) >= MaxTokens {
			return nil, bad(i, "the condition is too long (more than %d parts)", MaxTokens)
		}
		if i+1 < len(src) {
			if two := src[i : i+2]; two == "&&" || two == "||" || two == "==" || two == "!=" {
				out = append(out, tok{k: two, at: i})
				i += 2
				continue
			}
		}
		if strings.IndexByte("()![],", c) >= 0 {
			out = append(out, tok{k: string(c), at: i})
			i++
			continue
		}
		if c == '\'' || c == '"' {
			var v strings.Builder
			j := i + 1
			for ; ; j++ {
				if j >= len(src) {
					return nil, bad(i, "a text is not closed")
				}
				d := src[j]
				if d == c {
					break
				}
				if d == '\\' {
					j++
					if j >= len(src) || (src[j] != '\\' && src[j] != '\'' && src[j] != '"') {
						return nil, bad(j-1, "a backslash must be followed by a backslash or a quote")
					}
					v.WriteByte(src[j])
					continue
				}
				v.WriteByte(d)
			}
			out = append(out, tok{k: "str", v: v.String(), at: i})
			i = j + 1
			continue
		}
		if c >= 'a' && c <= 'z' {
			j := i
			for j < len(src) && ((src[j] >= 'a' && src[j] <= 'z') || src[j] == '.') {
				j++
			}
			w := src[i:j]
			switch {
			case w == "in" || w == "true" || w == "false":
				out = append(out, tok{k: w, at: i})
			case isKey(w):
				out = append(out, tok{k: "key", v: w, at: i})
			default:
				return nil, bad(i, "unknown name %q; the names are %s", w, strings.Join(Keys, ", "))
			}
			i = j
			continue
		}
		r := []rune(src[i:])[0]
		return nil, bad(i, "unexpected %q", string(r))
	}
	return out, nil
}

func isKey(w string) bool {
	for _, k := range Keys {
		if k == w {
			return true
		}
	}
	return false
}

type parser struct {
	toks []tok
	p    int
	n    int
}

func (p *parser) at() int {
	if p.p < len(p.toks) {
		return p.toks[p.p].at
	}
	return p.n
}
func (p *parser) eat(k string) *tok {
	if p.p < len(p.toks) && p.toks[p.p].k == k {
		p.p++
		return &p.toks[p.p-1]
	}
	return nil
}
func (p *parser) need(k, what string) (*tok, error) {
	if t := p.eat(k); t != nil {
		return t, nil
	}
	return nil, bad(p.at(), "expected %s", what)
}

func (p *parser) or(d int) (*Node, error) {
	if d > MaxDepth {
		return nil, bad(p.at(), "the condition nests deeper than %d", MaxDepth)
	}
	f, err := p.and(d)
	if err != nil {
		return nil, err
	}
	a := []*Node{f}
	for p.eat("||") != nil {
		x, err := p.and(d)
		if err != nil {
			return nil, err
		}
		a = append(a, x)
	}
	if len(a) == 1 {
		return a[0], nil
	}
	return &Node{t: nOr, a: a}, nil
}

func (p *parser) and(d int) (*Node, error) {
	f, err := p.unary(d)
	if err != nil {
		return nil, err
	}
	a := []*Node{f}
	for p.eat("&&") != nil {
		x, err := p.unary(d)
		if err != nil {
			return nil, err
		}
		a = append(a, x)
	}
	if len(a) == 1 {
		return a[0], nil
	}
	return &Node{t: nAnd, a: a}, nil
}

func (p *parser) unary(d int) (*Node, error) {
	if p.eat("!") != nil {
		if d+1 > MaxDepth {
			return nil, bad(p.at(), "the condition nests deeper than %d", MaxDepth)
		}
		x, err := p.unary(d + 1)
		if err != nil {
			return nil, err
		}
		return &Node{t: nNot, a: []*Node{x}}, nil
	}
	l, err := p.atom(d)
	if err != nil {
		return nil, err
	}
	for _, op := range []struct {
		s string
		t kind
	}{{"==", nEq}, {"!=", nNe}, {"in", nIn}} {
		if p.eat(op.s) != nil {
			r, err := p.atom(d)
			if err != nil {
				return nil, err
			}
			return &Node{t: op.t, l: l, r: r}, nil
		}
	}
	return l, nil
}

func (p *parser) atom(d int) (*Node, error) {
	if p.p >= len(p.toks) {
		return nil, bad(p.n, "expected a value")
	}
	t := p.toks[p.p]
	switch {
	case p.eat("(") != nil:
		n, err := p.or(d + 1)
		if err != nil {
			return nil, err
		}
		if _, err := p.need(")", `")"`); err != nil {
			return nil, err
		}
		return n, nil
	case p.eat("str") != nil:
		return &Node{t: nStr, s: t.v}, nil
	case p.eat("key") != nil:
		return &Node{t: nKey, s: t.v}, nil
	case p.eat("true") != nil:
		return &Node{t: nBool, b: true}, nil
	case p.eat("false") != nil:
		return &Node{t: nBool}, nil
	case p.eat("[") != nil:
		v := []string{}
		if p.eat("]") == nil {
			for {
				s, err := p.need("str", "a text")
				if err != nil {
					return nil, err
				}
				if len(v) >= MaxList {
					return nil, bad(s.at, "a list holds at most %d texts", MaxList)
				}
				v = append(v, s.v)
				if p.eat(",") == nil {
					break
				}
			}
			if _, err := p.need("]", `"]"`); err != nil {
				return nil, err
			}
		}
		return &Node{t: nList, list: v}, nil
	}
	return nil, bad(t.at, "expected a value")
}

// Parse parses a condition. The error is an *Error.
// codePoints turns the byte offset of an error into a count of code points, the unit the TypeScript twin reports too (R169-05): the same text gives the
// same `at` in both, whatever its encoding.
func codePoints(src string, err error) error {
	var e *Error
	if errors.As(err, &e) && e.At >= 0 && e.At <= len(src) {
		return &Error{Msg: e.Msg, At: utf8.RuneCountInString(src[:e.At])}
	}
	return err
}

func Parse(src string) (*Node, error) {
	if len(utf16.Encode([]rune(src))) > MaxLength { // counted in UTF-16 units, as the TypeScript twin does
		return nil, bad(MaxLength, "the condition is longer than %d characters", MaxLength)
	}
	toks, err := lex(src)
	if err != nil {
		return nil, codePoints(src, err)
	}
	if len(toks) == 0 {
		return nil, bad(0, "the condition is empty")
	}
	p := &parser{toks: toks, n: len(src)}
	n, err := p.or(0)
	if err != nil {
		return nil, codePoints(src, err)
	}
	if p.p < len(toks) {
		t := toks[p.p]
		w := t.v
		if w == "" {
			w = t.k
		}
		return nil, codePoints(src, bad(t.at, "unexpected %s", w))
	}
	return n, nil
}

// Check is the manifest validator's syntax check.
func Check(src string) error {
	_, err := Parse(src)
	return err
}

type val struct {
	kind byte // 0 unset, 's' text, 'b' bool, 'l' list
	s    string
	b    bool
	l    []string
}

func (v val) truthy() bool {
	switch v.kind {
	case 's':
		return v.s != ""
	case 'b':
		return v.b
	case 'l':
		return len(v.l) > 0
	}
	return false
}

func same(a, b val) bool {
	switch {
	case a.kind == 's' && b.kind == 's':
		return a.s == b.s
	case a.kind == 'b' && b.kind == 'b':
		return a.b == b.b
	}
	return false
}

func (c Context) get(k string) val {
	str := func(p *string) val {
		if p == nil {
			return val{}
		}
		return val{kind: 's', s: *p}
	}
	switch k {
	case "route":
		return str(c.Route)
	case "datasource.type":
		return str(c.DatasourceTyp)
	case "selection.kind":
		return str(c.SelectionKind)
	case "user.roles":
		if c.Roles == nil {
			return val{}
		}
		return val{kind: 'l', l: c.Roles}
	}
	return val{}
}

func (n *Node) val(c Context) val {
	boolean := func(b bool) val { return val{kind: 'b', b: b} }
	switch n.t {
	case nOr:
		for _, x := range n.a {
			if x.val(c).truthy() {
				return boolean(true)
			}
		}
		return boolean(false)
	case nAnd:
		for _, x := range n.a {
			if !x.val(c).truthy() {
				return boolean(false)
			}
		}
		return boolean(true)
	case nNot:
		return boolean(!n.a[0].val(c).truthy())
	case nEq:
		return boolean(same(n.l.val(c), n.r.val(c)))
	case nNe:
		return boolean(!same(n.l.val(c), n.r.val(c)))
	case nIn:
		l, r := n.l.val(c), n.r.val(c)
		if l.kind == 's' && r.kind == 'l' {
			for _, x := range r.l {
				if x == l.s {
					return boolean(true)
				}
			}
		}
		return boolean(false)
	case nKey:
		return c.get(n.s)
	case nStr:
		return val{kind: 's', s: n.s}
	case nBool:
		return boolean(n.b)
	case nList:
		return val{kind: 'l', l: n.list}
	}
	return val{}
}

// Eval reports whether the condition holds. A key that is not set is false, never an error.
func (n *Node) Eval(c Context) bool { return n.val(c).truthy() }
