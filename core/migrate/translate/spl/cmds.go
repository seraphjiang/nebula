package spl

import (
	"strconv"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

type assign struct {
	name string
	x    *expr
	off  int
}

type agg struct {
	fn    string // lower case SPL function
	arg   *expr
	alias string
	name  string // SPL default output name (the call as written)
	off   int
	end   int
	param string // numeric part of perc95 / p95
}

type sortKey struct {
	field string
	desc  bool
}

// cmd is one parsed pipeline command. Only the fields of its kind are set.
type cmd struct {
	kind   string // search where eval stats timechart top rare sort head tail fields rename dedup rex bin unsupported
	seg    segment
	cond   *expr
	asg    []assign
	aggs   []agg
	by     []string
	span   string // timechart / bin span as written
	limit  int
	hasLim bool
	keys   []sortKey
	names  []string
	remove bool
	pairs  [][2]string
	field  string // rex source field, bin field
	pat    string
	patOff int
	n      int
}

// parser state for one translation
type ctx struct {
	src  string
	col  *translate.Collector
	cmds []cmd
}

func (c *ctx) unsupp(seg segment, name, format string, a ...any) {
	c.col.Unsupp(name, seg.off, seg.end-seg.off, format, a...)
}

func (c *ctx) syntax(seg segment, e *lexErr) {
	c.col.Unsupp("syntax", e.off, 1, "%s", e.msg)
	c.cmds = append(c.cmds, cmd{kind: "unsupported", seg: seg})
}

func (c *ctx) parseAll(segs []segment) {
	for i, s := range segs {
		c.parseOne(i, s)
	}
}

func (c *ctx) add(k cmd) { c.cmds = append(c.cmds, k) }

func (c *ctx) bad(seg segment, name, reason string) {
	c.unsupp(seg, name, "%s", reason)
	c.add(cmd{kind: "unsupported", seg: seg})
}

func (c *ctx) parseOne(i int, s segment) {
	name := s.name
	args := s.args
	if i == 0 && (name == "" || !knownCommands[name]) {
		// implicit search: the whole segment is the search expression
		if name == "" && args == "" {
			return
		}
		c.parseSearch(cmd{kind: "search", seg: s}, s.off, s.end)
		return
	}
	if name == "" {
		c.bad(s, "empty command", "an empty command between pipes")
		return
	}
	switch name {
	case "search":
		c.parseSearch(cmd{kind: "search", seg: s}, s.argsOff, s.end)
	case "where":
		x, ok := c.evalExpr(s, s.argsOff, s.end)
		if ok {
			c.add(cmd{kind: "where", seg: s, cond: x})
		}
	case "eval":
		c.parseEval(s)
	case "stats":
		c.parseStats(s, false)
	case "timechart":
		c.parseStats(s, true)
	case "chart":
		if strings.Contains(strings.ToLower(" "+args+" "), " over ") {
			c.bad(s, "chart", "chart ... over splits results into a matrix of columns; use stats ... by two fields")
			return
		}
		c.parseStats(s, false)
	case "top", "rare":
		c.parseTop(s)
	case "sort":
		c.parseSort(s)
	case "head", "tail":
		c.parseHead(s)
	case "fields", "table":
		c.parseFields(s)
	case "rename":
		c.parseRename(s)
	case "dedup":
		c.parseDedup(s)
	case "rex":
		c.parseRex(s)
	case "bin", "bucket":
		c.parseBin(s)
	case "lookup", "join", "append", "appendcols", "appendpipe", "selfjoin", "multisearch", "set", "union":
		c.bad(s, name, name+" combines another dataset; PPL has no equivalent that preserves the behaviour, translate the other search separately")
	case "tstats", "inputlookup", "makeresults", "rest", "metadata", "datamodel", "pivot", "from", "loadjob":
		c.bad(s, name, name+" is a generating command (reads something other than events from an index)")
	case "transaction":
		c.bad(s, name, "transaction groups events by time and field; no equivalent")
	case "eventstats", "streamstats":
		c.bad(s, name, name+" adds running aggregates to each event; no equivalent in the target engines")
	case "fillnull", "reverse", "regex", "spath", "mvexpand", "makemv", "convert", "xyseries", "untable", "addtotals", "addcoltotals", "iplocation", "kvform", "extract", "foreach", "map", "format", "return", "uniq", "predict", "anomalies", "cluster", "geom", "delete", "collect", "outputlookup", "sendemail", "typeahead":
		c.bad(s, name, name+" is not supported by the translator")
	default:
		c.bad(s, name, "unknown or custom command")
	}
}

func (c *ctx) parseSearch(k cmd, off, end int) {
	if len(c.src[off:end]) == 0 {
		return
	}
	x, err := parseSearchText(c.src, off, end)
	if err != nil {
		c.syntax(k.seg, err)
		return
	}
	k.cond = x
	c.add(k)
}

func (c *ctx) evalExpr(seg segment, off, end int) (*expr, bool) {
	ts, le := lex(c.src[off:end], off)
	if le != nil {
		c.syntax(seg, le)
		return nil, false
	}
	p := &parser{toks: ts, end: end}
	x := p.parseExpr()
	if p.err == nil && p.p < len(p.toks) {
		p.fail(p.peek(), "unexpected "+describe(p.peek()))
	}
	if p.err != nil {
		c.syntax(seg, p.err)
		return nil, false
	}
	return x, true
}

func (c *ctx) parseEval(s segment) {
	ts, le := lex(s.args, s.argsOff)
	if le != nil {
		c.syntax(s, le)
		return
	}
	p := &parser{toks: ts, end: s.end}
	var as []assign
	for p.err == nil && p.p < len(ts) {
		nt := p.next()
		if nt.k != tIdent || !p.isOp("=") {
			p.fail(nt, "expected field=expression")
			break
		}
		p.next()
		x := p.parseExpr()
		as = append(as, assign{name: nt.s, x: x, off: nt.off})
		if p.isOp(",") {
			p.next()
		}
	}
	if p.err != nil {
		c.syntax(s, p.err)
		return
	}
	if len(as) == 0 {
		c.bad(s, "eval", "eval without assignment")
		return
	}
	c.add(cmd{kind: "eval", seg: s, asg: as})
}

var statsFuncs = map[string]bool{"count": true, "c": true, "sum": true, "avg": true, "mean": true, "min": true, "max": true, "dc": true,
	"distinct_count": true, "values": true, "list": true, "median": true, "stdev": true, "stdevp": true, "var": true, "varp": true,
	"first": true, "last": true, "earliest": true, "latest": true, "range": true, "mode": true, "sumsq": true, "rate": true,
	"estdc": true, "earliest_time": true, "latest_time": true}

func (c *ctx) parseStats(s segment, timechart bool) {
	ts, le := lex(s.args, s.argsOff)
	if le != nil {
		c.syntax(s, le)
		return
	}
	k := cmd{kind: "stats", seg: s}
	if timechart {
		k.kind = "timechart"
	}
	p := &parser{toks: ts, end: s.end}
	opt := func() bool { // key=value option
		t := p.peek()
		if t.k == tIdent && p.p+1 < len(ts) && ts[p.p+1].k == tOp && ts[p.p+1].s == "=" {
			return true
		}
		return false
	}
	for p.err == nil && opt() {
		key := strings.ToLower(p.next().s)
		p.next()
		v := p.next()
		switch {
		case key == "span" && timechart:
			k.span = v.s
			for p.peek().k == tIdent && p.peek().off == v.end { // 5 m written without space is lexed as a word already
				break
			}
		case timechart && (key == "limit" || key == "useother" || key == "usenull" || key == "cont" || key == "partial" || key == "fixedrange" || key == "bins" || key == "minspan" || key == "sep" || key == "format" || key == "nullstr" || key == "otherstr" || key == "aligntime"):
			c.col.Warn(v.off-len(key)-1, v.end-v.off+len(key)+1, "timechart option %s is ignored; Splunk's series limiting and padding are not reproduced", key)
		case !timechart && (key == "allnum" || key == "delim" || key == "partitions" || key == "dedup_splitvals"):
			c.col.Warn(v.off-len(key)-1, v.end-v.off+len(key)+1, "stats option %s is ignored", key)
		default:
			c.bad(s, "option "+key, "unsupported option "+key)
			return
		}
	}
	for p.err == nil && p.p < len(ts) {
		t := p.peek()
		if p.isKw(t, "by") {
			break
		}
		if t.k == tOp && t.s == "," {
			p.next()
			continue
		}
		fn := p.next()
		if fn.k != tIdent {
			p.fail(fn, "expected an aggregate function")
			break
		}
		a := agg{fn: strings.ToLower(fn.s), off: fn.off, end: fn.end}
		if n := p.peek(); n.k == tOp && n.s == "(" && n.off == fn.end {
			p.next()
			if !p.isOp(")") {
				a.arg = p.parseExpr()
			}
			cl := p.next()
			if cl.k != tOp || cl.s != ")" {
				p.fail(cl, "expected )")
				break
			}
			a.end = cl.end
		}
		a.name = strings.Join(strings.Fields(c.src[a.off:a.end]), "")
		if strings.HasPrefix(a.fn, "perc") || (strings.HasPrefix(a.fn, "p") && len(a.fn) > 1 && a.fn[1] >= '0' && a.fn[1] <= '9') || strings.HasPrefix(a.fn, "exactperc") || strings.HasPrefix(a.fn, "upperperc") {
			a.param = strings.TrimLeft(a.fn, "abcdefghijklmnopqrstuvwxyz")
			a.fn = "perc"
			if !numRe.MatchString(a.param) {
				a.fn, a.param = "?"+a.fn, ""
			}
		}
		if n := p.peek(); p.isKw(n, "as") {
			p.next()
			al := p.next()
			if al.k != tIdent && al.k != tStr {
				p.fail(al, "expected a name after as")
				break
			}
			a.alias = al.s
		}
		if p.err == nil && a.fn != "perc" && !statsFuncs[a.fn] {
			// not a known function: still recorded so the generator reports it with a position
			a.fn = "?" + a.fn
		}
		k.aggs = append(k.aggs, a)
	}
	if p.err == nil && p.isKw(p.peek(), "by") {
		p.next()
		for p.err == nil && p.p < len(ts) {
			t := p.next()
			if t.k == tOp && t.s == "," {
				continue
			}
			if t.k == tIdent && p.isOp("=") { // span=1h after by (stats only)
				p.next()
				v := p.next()
				if strings.ToLower(t.s) == "span" {
					k.span = v.s
					continue
				}
				c.col.Warn(t.off, v.end-t.off, "option %s after by is ignored", t.s)
				continue
			}
			if t.k != tIdent {
				p.fail(t, "expected a field name")
				break
			}
			k.by = append(k.by, t.s)
		}
	}
	if p.err != nil {
		c.syntax(s, p.err)
		return
	}
	if len(k.aggs) == 0 {
		if timechart {
			c.bad(s, "timechart", "timechart needs an aggregate")
			return
		}
		c.bad(s, "stats", "stats needs an aggregate")
		return
	}
	c.add(k)
}

func (c *ctx) words(s segment) ([]word, bool) {
	ws, err := splitWords(c.src, s.argsOff, s.end)
	if err != nil {
		c.syntax(s, err)
		return nil, false
	}
	return ws, true
}

type word struct {
	s        string
	off, end int
	quoted   bool
}

// splitWords splits on whitespace and commas, keeping quoted strings together.
func splitWords(src string, off, end int) ([]word, *lexErr) {
	var out []word
	i := off
	for i < end {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',':
			i++
		case c == '"' || c == '\'':
			j := i + 1
			var sb strings.Builder
			for j < end && src[j] != c {
				if src[j] == '\\' && j+1 < end {
					if src[j+1] != c { // keep the backslash (regular expressions); only an escaped quote is unescaped
						sb.WriteByte('\\')
					}
					j++
				}
				sb.WriteByte(src[j])
				j++
			}
			if j >= end {
				return out, &lexErr{i, "unterminated string"}
			}
			out = append(out, word{sb.String(), i, j + 1, true})
			i = j + 1
		default:
			j := i
			for j < end && strings.IndexByte(" \t\r\n,\"'", src[j]) < 0 {
				j++
			}
			out = append(out, word{src[i:j], i, j, false})
			i = j
		}
	}
	return out, nil
}

func isNumber(s string) bool { _, err := strconv.Atoi(s); return err == nil }

func (c *ctx) parseTop(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: s.name, seg: s, limit: 10}
	by := false
	for _, w := range ws {
		lw := strings.ToLower(w.s)
		switch {
		case lw == "by" && !w.quoted:
			by = true
		case strings.Contains(w.s, "=") && !w.quoted:
			kv := strings.SplitN(w.s, "=", 2)
			switch strings.ToLower(kv[0]) {
			case "limit":
				n, err := strconv.Atoi(kv[1])
				if err != nil {
					c.bad(s, s.name, "limit must be a number")
					return
				}
				k.limit, k.hasLim = n, true
			case "showperc", "showcount", "countfield", "percentfield", "otherstr", "useother":
				c.col.Warn(w.off, w.end-w.off, "option %s is ignored: PPL %s always returns the count and no percent column", kv[0], s.name)
			default:
				c.bad(s, s.name+" option "+kv[0], "unsupported option")
				return
			}
		case isNumber(w.s) && len(k.names) == 0 && !by:
			k.limit, _ = strconv.Atoi(w.s)
			k.hasLim = true
		case by:
			k.by = append(k.by, w.s)
		default:
			k.names = append(k.names, w.s)
		}
	}
	if len(k.names) == 0 {
		c.bad(s, s.name, "needs a field")
		return
	}
	c.col.Warn(s.off, s.end-s.off, "Splunk %s also returns a percent column; the translation returns only the count", s.name)
	c.add(k)
}

func (c *ctx) parseSort(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "sort", seg: s}
	for _, w := range ws {
		t := w.s
		switch {
		case !w.quoted && isNumber(t) && len(k.keys) == 0:
			k.limit, _ = strconv.Atoi(t)
			k.hasLim = true
		case !w.quoted && strings.HasPrefix(strings.ToLower(t), "limit="):
			n, err := strconv.Atoi(t[6:])
			if err != nil {
				c.bad(s, "sort", "limit must be a number")
				return
			}
			k.limit, k.hasLim = n, true
		case !w.quoted && (strings.EqualFold(t, "d") || strings.EqualFold(t, "desc")) && len(k.keys) > 0:
			k.keys[len(k.keys)-1].desc = true
		case !w.quoted && (strings.EqualFold(t, "asc") || strings.EqualFold(t, "a")) && len(k.keys) > 0:
		case strings.HasPrefix(t, "-"):
			if t == "-" {
				continue
			}
			k.keys = append(k.keys, sortKey{t[1:], true})
		case strings.HasPrefix(t, "+"):
			if t == "+" {
				continue
			}
			k.keys = append(k.keys, sortKey{t[1:], false})
		case strings.Contains(t, "(") || strings.Contains(t, ")"):
			c.bad(s, "sort "+t, "sort field functions (num(), str(), ip(), auto()) have no equivalent")
			return
		default:
			k.keys = append(k.keys, sortKey{t, false})
		}
	}
	// a lone "-" or "+" before a field is a separate word
	if strings.Contains(" "+s.args, " - ") || strings.Contains(" "+s.args, " + ") {
		k.keys = nil
		toks := strings.Fields(strings.ReplaceAll(s.args, ",", " "))
		desc := false
		for _, t := range toks {
			switch {
			case t == "-":
				desc = true
			case t == "+":
				desc = false
			case isNumber(t) || strings.HasPrefix(strings.ToLower(t), "limit="):
			default:
				k.keys = append(k.keys, sortKey{strings.TrimLeft(t, "+-"), desc || strings.HasPrefix(t, "-")})
				desc = false
			}
		}
	}
	if len(k.keys) == 0 {
		c.bad(s, "sort", "needs a field")
		return
	}
	c.add(k)
}

func (c *ctx) parseHead(s segment) {
	k := cmd{kind: s.name, seg: s, n: 10}
	a := strings.TrimSpace(s.args)
	if a != "" {
		if strings.HasPrefix(strings.ToLower(a), "limit=") {
			a = a[6:]
		}
		n, err := strconv.Atoi(a)
		if err != nil {
			c.bad(s, s.name, s.name+" with a condition or options is not supported; use a count")
			return
		}
		k.n = n
	}
	c.add(k)
}

func (c *ctx) parseFields(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "fields", seg: s}
	for _, w := range ws {
		t := w.s
		switch {
		case t == "-" || t == "+":
			k.remove = t == "-"
			continue
		case strings.HasPrefix(t, "-") && len(t) > 1:
			k.remove = true
			t = t[1:]
		case strings.HasPrefix(t, "+") && len(t) > 1:
			t = t[1:]
		}
		if strings.Contains(t, "*") {
			c.bad(s, s.name, "wildcard field names are not supported by the target")
			return
		}
		k.names = append(k.names, t)
	}
	if len(k.names) == 0 {
		c.bad(s, s.name, "needs field names")
		return
	}
	c.add(k)
}

func (c *ctx) parseRename(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "rename", seg: s}
	for i := 0; i < len(ws); {
		if i+2 >= len(ws) {
			c.bad(s, "rename", "expected: old AS new")
			return
		}
		if !strings.EqualFold(ws[i+1].s, "as") {
			c.bad(s, "rename", "expected: old AS new")
			return
		}
		if strings.Contains(ws[i].s, "*") || strings.Contains(ws[i+2].s, "*") {
			c.bad(s, "rename", "wildcard rename is not supported")
			return
		}
		k.pairs = append(k.pairs, [2]string{ws[i].s, ws[i+2].s})
		i += 3
	}
	if len(k.pairs) == 0 {
		c.bad(s, "rename", "expected: old AS new")
		return
	}
	c.add(k)
}

func (c *ctx) parseDedup(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "dedup", seg: s, n: 1}
	for i, w := range ws {
		lw := strings.ToLower(w.s)
		switch {
		case i == 0 && isNumber(w.s):
			k.n, _ = strconv.Atoi(w.s)
		case lw == "sortby" || strings.HasPrefix(lw, "keepevents") || strings.HasPrefix(lw, "keepempty") || strings.HasPrefix(lw, "consecutive"):
			c.bad(s, "dedup "+w.s, "dedup options keepevents, keepempty, consecutive and sortby change which events remain and have no equivalent")
			return
		default:
			k.names = append(k.names, w.s)
		}
	}
	if len(k.names) == 0 {
		c.bad(s, "dedup", "needs field names")
		return
	}
	c.add(k)
}

func (c *ctx) parseRex(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "rex", seg: s, field: "_raw"}
	for _, w := range ws {
		switch {
		case !w.quoted && strings.HasPrefix(strings.ToLower(w.s), "field="):
			k.field = w.s[6:]
		case !w.quoted && strings.HasPrefix(strings.ToLower(w.s), "mode="):
			c.bad(s, "rex mode", "rex mode=sed rewrites text; only extraction is supported")
			return
		case !w.quoted && (strings.HasPrefix(strings.ToLower(w.s), "max_match=") || strings.HasPrefix(strings.ToLower(w.s), "offset_field=")):
			c.bad(s, "rex "+w.s, "rex options max_match and offset_field are not supported (PPL parse takes the first match only)")
			return
		case w.quoted && k.pat == "":
			k.pat, k.patOff = w.s, w.off
		default:
			c.bad(s, "rex", "unexpected argument "+w.s)
			return
		}
	}
	if k.pat == "" {
		c.bad(s, "rex", "needs a quoted regular expression")
		return
	}
	if !strings.Contains(k.pat, "(?<") && !strings.Contains(k.pat, "(?P<") {
		c.bad(s, "rex", "the regular expression has no named capture group, so it extracts nothing the target can name")
		return
	}
	c.add(k)
}

func (c *ctx) parseBin(s segment) {
	ws, ok := c.words(s)
	if !ok {
		return
	}
	k := cmd{kind: "bin", seg: s}
	for _, w := range ws {
		switch {
		case strings.HasPrefix(strings.ToLower(w.s), "span="):
			k.span = w.s[5:]
		case strings.Contains(w.s, "="):
			c.bad(s, "bin option", "bin option "+w.s+" is not supported")
			return
		case strings.EqualFold(w.s, "as"):
			c.bad(s, "bin as", "bin ... as is not supported")
			return
		default:
			k.field = w.s
		}
	}
	if k.span == "" || k.field == "" {
		c.bad(s, "bin", "only bin <field> span=<interval> is supported")
		return
	}
	c.add(k)
}
