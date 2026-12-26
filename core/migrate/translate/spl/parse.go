package spl

import (
	"strings"
)

// segment is one command of the pipeline: name plus the argument text, with offsets into the whole source.
type segment struct {
	name    string
	args    string
	off     int // offset of the command name
	argsOff int
	end     int
}

// splitPipeline splits on top level pipes, honouring quotes and ( ) [ ] nesting. It also returns the offsets
// of subsearch brackets found anywhere.
func splitPipeline(text string) (segs []segment, subs [][2]int, err *lexErr) {
	start, depthP, depthB := 0, 0, 0
	var subStart []int
	flush := func(end int) {
		raw := text[start:end]
		lead := len(raw) - len(strings.TrimLeft(raw, " \t\r\n"))
		segs = append(segs, mkSegment(strings.TrimSpace(raw), start+lead))
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch c {
		case '"', '\'', '`':
			j := i + 1
			for j < len(text) && text[j] != c {
				if text[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(text) {
				return segs, subs, &lexErr{i, "unterminated quoted string"}
			}
			i = j
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			if depthB == 0 {
				subStart = append(subStart, i)
			}
			depthB++
		case ']':
			depthB--
			if depthB == 0 && len(subStart) > 0 {
				subs = append(subs, [2]int{subStart[len(subStart)-1], i + 1})
				subStart = subStart[:len(subStart)-1]
			}
		case '|':
			if depthP == 0 && depthB == 0 {
				flush(i)
				start = i + 1
			}
		}
	}
	if depthB != 0 {
		return segs, subs, &lexErr{len(text), "unbalanced [ ] in query"}
	}
	if depthP != 0 {
		return segs, subs, &lexErr{len(text), "unbalanced ( ) in query"}
	}
	flush(len(text))
	return segs, subs, nil
}

func mkSegment(trim string, off int) segment {
	s := segment{off: off, end: off + len(trim)}
	i := 0
	for i < len(trim) && (trim[i] >= 'a' && trim[i] <= 'z' || trim[i] >= 'A' && trim[i] <= 'Z' || trim[i] == '_' || i > 0 && trim[i] >= '0' && trim[i] <= '9') {
		i++
	}
	s.name = strings.ToLower(trim[:i])
	rest := trim[i:]
	lead := len(rest) - len(strings.TrimLeft(rest, " \t\r\n"))
	s.args = strings.TrimSpace(rest)
	s.argsOff = off + i + lead
	return s
}

var knownCommands = map[string]bool{
	"search": true, "where": true, "eval": true, "stats": true, "timechart": true, "chart": true, "top": true, "rare": true,
	"sort": true, "head": true, "tail": true, "table": true, "fields": true, "rename": true, "dedup": true, "rex": true,
	"lookup": true, "join": true, "append": true, "appendcols": true, "appendpipe": true, "transaction": true, "bin": true,
	"bucket": true, "eventstats": true, "streamstats": true, "fillnull": true, "reverse": true, "regex": true, "spath": true,
	"mvexpand": true, "makemv": true, "convert": true, "format": true, "tstats": true, "inputlookup": true, "outputlookup": true,
	"makeresults": true, "rest": true, "multisearch": true, "map": true, "foreach": true, "geom": true, "iplocation": true,
	"delete": true, "collect": true, "sendemail": true, "kvform": true, "extract": true, "xyseries": true, "untable": true,
	"addtotals": true, "addcoltotals": true, "predict": true, "anomalies": true, "cluster": true, "metadata": true, "from": true,
	"loadjob": true, "set": true, "selfjoin": true, "return": true, "uniq": true, "typeahead": true, "datamodel": true, "pivot": true,
}

// ---- search expressions ----

type sparser struct {
	text  string // the whole source; scanning is bounded to [i, end)
	i     int
	end   int
	err   *lexErr
	depth int
	terms int
}

func (p *sparser) skip() {
	for p.i < p.end && strings.IndexByte(" \t\r\n", p.text[p.i]) >= 0 {
		p.i++
	}
}

func (p *sparser) kw(k string) bool {
	p.skip()
	if p.i+len(k) <= p.end && p.text[p.i:p.i+len(k)] == k {
		n := p.i + len(k)
		return n == p.end || strings.IndexByte(" \t\r\n(", p.text[n]) >= 0
	}
	return false
}

func (p *sparser) more() bool {
	p.skip()
	return p.i < p.end && p.text[p.i] != ')' && p.err == nil
}

// parseAnd: implicit and explicit AND of OR groups (in Splunk's search command OR binds tighter than AND).
func (p *sparser) parseAnd() *expr {
	var l *expr
	for p.more() {
		if p.kw("AND") {
			p.i += 3
			continue
		}
		r := p.parseOr()
		if r == nil {
			break
		}
		if l == nil {
			l = r
		} else {
			l = &expr{k: kBin, s: "and", args: []*expr{l, r}, off: l.off, end: r.end}
		}
	}
	return l
}

func (p *sparser) parseOr() *expr {
	l := p.parseNot()
	for l != nil && p.err == nil && p.kw("OR") {
		p.i += 2
		r := p.parseNot()
		if r == nil {
			if p.err == nil {
				p.err = &lexErr{p.i, "expected a term after OR"}
			}
			break
		}
		l = &expr{k: kBin, s: "or", args: []*expr{l, r}, off: l.off, end: r.end}
	}
	return l
}

func (p *sparser) parseNot() *expr {
	p.skip()
	if p.kw("NOT") {
		off := p.i
		p.i += 3
		p.depth++
		defer func() { p.depth-- }()
		if p.depth > maxDepth {
			p.err = &lexErr{off, "search expression is nested too deeply"}
			return nil
		}
		x := p.parseAtom()
		if x == nil {
			if p.err == nil {
				p.err = &lexErr{p.i, "expected a term after NOT"}
			}
			return nil
		}
		return &expr{k: kNot, args: []*expr{x}, off: off, end: x.end}
	}
	return p.parseAtom()
}

func (p *sparser) quoted() (string, bool) {
	q := p.text[p.i]
	j := p.i + 1
	var sb strings.Builder
	for j < p.end {
		if p.text[j] == '\\' && j+1 < p.end {
			sb.WriteByte(p.text[j+1])
			j += 2
			continue
		}
		if p.text[j] == q {
			p.i = j + 1
			return sb.String(), true
		}
		sb.WriteByte(p.text[j])
		j++
	}
	p.err = &lexErr{p.i, "unterminated quoted string"}
	return "", false
}

func isWordEnd(c byte) bool { return strings.IndexByte(" \t\r\n()=<>,", c) >= 0 }

func (p *sparser) word() string {
	st := p.i
	for p.i < p.end {
		c := p.text[p.i]
		if isWordEnd(c) || c == '!' && p.i+1 < p.end && p.text[p.i+1] == '=' {
			break
		}
		p.i++
	}
	return p.text[st:p.i]
}

func mkValue(s string, quoted bool, off, end int) *expr {
	if !quoted {
		if _, ok := parseNum(s); ok && !strings.HasPrefix(s, "+") && !strings.HasSuffix(s, ".") {
			return &expr{k: kNum, s: s, off: off, end: end}
		}
	}
	return &expr{k: kStr, s: s, off: off, end: end, wild: strings.Contains(s, "*"), quoted: quoted}
}

func (p *sparser) value() *expr {
	p.skip()
	st := p.i
	if p.i >= p.end {
		p.err = &lexErr{p.i, "expected a value"}
		return nil
	}
	if c := p.text[p.i]; c == '"' || c == '\'' {
		s, ok := p.quoted()
		if !ok {
			return nil
		}
		return mkValue(s, true, st, p.i)
	}
	for p.i < p.end && strings.IndexByte(" \t\r\n),", p.text[p.i]) < 0 {
		p.i++
	}
	if p.i == st {
		p.err = &lexErr{p.i, "expected a value"}
		return nil
	}
	return mkValue(p.text[st:p.i], false, st, p.i)
}

func (p *sparser) op() string {
	for _, o := range []string{"!=", "<=", ">=", "=", "<", ">"} {
		if p.i < p.end && strings.HasPrefix(p.text[p.i:p.end], o) {
			return o
		}
	}
	return ""
}

func (p *sparser) parseAtom() *expr {
	p.skip()
	if p.i >= p.end || p.err != nil {
		return nil
	}
	st := p.i
	c := p.text[p.i]
	if p.terms++; p.terms > maxTerms {
		p.err = &lexErr{st, "search has too many terms"}
		return nil
	}
	switch {
	case c == '(':
		p.i++
		p.depth++
		defer func() { p.depth-- }()
		if p.depth > maxDepth {
			p.err = &lexErr{st, "search expression is nested too deeply"}
			return nil
		}
		x := p.parseAnd()
		p.skip()
		if p.err == nil && (p.i >= p.end || p.text[p.i] != ')') {
			p.err = &lexErr{p.i, "expected )"}
		}
		if p.err != nil {
			return nil
		}
		p.i++
		if x == nil {
			p.err = &lexErr{st, "empty parentheses"}
			return nil
		}
		x.off, x.end = st, p.i
		return x
	case c == '"' || c == '\'':
		s, ok := p.quoted()
		if !ok {
			return nil
		}
		return &expr{k: kTerm, s: s, off: st, end: p.i, quoted: true, wild: strings.Contains(s, "*")}
	case c == ')' || c == '=' || c == '<' || c == '>' || c == ',':
		p.err = &lexErr{p.i, "unexpected \"" + string(c) + "\""}
		return nil
	}
	w := p.word()
	if w == "" {
		p.err = &lexErr{p.i, "unexpected character"}
		return nil
	}
	save := p.i
	p.skip()
	// field IN (a, b, c)
	if p.i+2 <= p.end && strings.EqualFold(p.text[p.i:p.i+2], "IN") {
		j := p.i + 2
		for j < p.end && p.text[j] == ' ' {
			j++
		}
		if j < p.end && p.text[j] == '(' {
			p.i = j + 1
			in := &expr{k: kIn, off: st, args: []*expr{{k: kField, s: w, off: st, end: save}}}
			for {
				p.skip()
				if p.i < p.end && p.text[p.i] == ')' {
					p.i++
					break
				}
				if p.i >= p.end {
					p.err = &lexErr{p.i, "expected )"}
					return nil
				}
				v := p.value()
				if v == nil {
					return nil
				}
				in.args = append(in.args, v)
				p.skip()
				if p.i < p.end && p.text[p.i] == ',' {
					p.i++
				}
			}
			in.end = p.i
			return in
		}
	}
	// field op value (Splunk also tolerates `field = value`)
	if o := p.op(); o != "" {
		p.i += len(o)
		v := p.value()
		if v == nil {
			return nil
		}
		lw := strings.ToLower(w)
		if o == "=" && (lw == "earliest" || lw == "latest") {
			return &expr{k: kTime, s: lw, args: []*expr{v}, off: st, end: v.end}
		}
		return &expr{k: kBin, s: o, args: []*expr{{k: kField, s: w, off: st, end: save}, v}, off: st, end: v.end}
	}
	p.i = save
	if w == "AND" || w == "OR" {
		p.err = &lexErr{st, "unexpected " + w}
		return nil
	}
	return &expr{k: kTerm, s: w, off: st, end: save, wild: strings.Contains(w, "*")}
}

// parseSearchText parses src[off:end] as a search expression (nil when empty).
func parseSearchText(src string, off, end int) (*expr, *lexErr) {
	p := &sparser{text: src, i: off, end: end}
	x := p.parseAnd()
	if p.err == nil {
		p.skip()
		if p.i < p.end {
			p.err = &lexErr{p.i, "unexpected \"" + string(p.text[p.i]) + "\""}
		}
	}
	return x, p.err
}
