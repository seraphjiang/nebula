package spl

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

type dialect int

const (
	dPPL dialect = iota
	dSQL         // OpenSearch SQL
	dCH          // ClickHouse SQL
)

func (d dialect) sql() bool { return d != dPPL }

// gen renders expressions for one target dialect.
type gen struct {
	c       *ctx
	m       *translate.Mapper
	d       dialect
	h       translate.Hints
	failed  bool
	evals   map[string]string // SQL: eval name -> rendered expression
	cased   bool
	partial bool
	curOff  int
}

func (g *gen) fail(e *expr, name, format string, a ...any) string {
	g.failed = true
	g.c.col.Unsupp(name, e.off, e.end-e.off, format, a...)
	return "?"
}

// ---- identifiers and literals ----

func (g *gen) fieldName(name string) string {
	if v, ok := g.evals[name]; ok && g.d.sql() {
		return "(" + v + ")"
	}
	t, changed := g.m.Field(name)
	if !changed {
		switch name {
		case "_time":
			t = g.m.Time
		case "_raw":
			t = g.m.Body
		}
	}
	return g.ident(t)
}

func (g *gen) ident(t string) string {
	if t == "*" {
		return t
	}
	simple := isSimpleIdent(t) && !strings.HasPrefix(t, "@")
	if g.d == dCH {
		simple = simple && !strings.Contains(t, ".")
	}
	if simple {
		return t
	}
	return "`" + strings.NewReplacer("`", "", `\`, "").Replace(t) + "`"
}

func (g *gen) quoteStyle() string {
	switch g.d {
	case dPPL:
		return translate.QuotePPL
	case dCH:
		return translate.QuoteClickHouse
	}
	return translate.QuoteOpenSearch
}

// str writes a string literal for the target, or fails the command when the value cannot be quoted safely.
func (g *gen) str(s string) string {
	q, err := translate.QuoteString(g.quoteStyle(), s)
	if err != nil {
		g.failed = true
		g.c.col.Unsupp("string literal", g.curOff, 1, "%v", err)
		return "?"
	}
	return q
}

func (g *gen) num(s string) string { return s }

func isNum(e *expr) bool { return e.k == kNum || e.k == kNeg && e.args[0].k == kNum }

// ---- boolean structure ----

type bnode = translate.Bool

func leaf(t string) *bnode      { return translate.Leaf(t) }
func and2(a, b *bnode) *bnode   { return translate.And(a, b) }
func or2(a, b *bnode) *bnode    { return translate.Or(a, b) }
func not1(a *bnode) *bnode      { return translate.Not(a) }
func andAll(bs []*bnode) *bnode { return translate.AndAll(bs) }

// renderBool writes the tree. PPL without parenthesis support gets disjunctive normal form.
func (g *gen) renderBool(b *bnode, at *expr) string {
	if g.d == dPPL && !g.h.PPLParens {
		s, ok := b.RenderFlat()
		if !ok {
			g.fail(at, "boolean expression", "the condition is too complex to write without parentheses, which OpenSearch 2.x PPL does not accept; set hint pplParens for 3.x targets")
			return "?"
		}
		return s
	}
	return b.RenderGrouped()
}

// boolOf lowers an eval expression to a bnode: and/or/not recurse, everything else is a rendered leaf.
func (g *gen) boolOf(e *expr) *bnode {
	switch {
	case e.k == kBin && (e.s == "and" || e.s == "or"):
		l, r := g.boolOf(e.args[0]), g.boolOf(e.args[1])
		if e.s == "and" {
			return and2(l, r)
		}
		return or2(l, r)
	case e.k == kNot:
		return not1(g.boolOf(e.args[0]))
	}
	return leaf(g.expr(e))
}

// ---- eval expressions ----

func (g *gen) expr(e *expr) string {
	switch e.k {
	case kNum:
		return g.num(e.s)
	case kStr:
		return g.str(e.s)
	case kField:
		return g.fieldName(e.s)
	case kNeg:
		return "-" + g.paren(e.args[0])
	case kNot:
		return "not " + g.paren(e.args[0])
	case kIn:
		return g.fieldName(e.args[0].s) + " in (" + g.list(e.args[1:]) + ")"
	case kBin:
		return g.bin(e)
	case kCall:
		return g.call(e)
	}
	return g.fail(e, "expression", "unsupported expression")
}

func (g *gen) list(es []*expr) string {
	var p []string
	for _, a := range es {
		p = append(p, g.expr(a))
	}
	return strings.Join(p, ", ")
}

func (g *gen) paren(e *expr) string {
	s := g.expr(e)
	if e.k == kBin || e.k == kNot {
		return "(" + s + ")"
	}
	return s
}

func isConcat(e *expr) bool {
	if e.k != kBin {
		return false
	}
	if e.s == "." {
		return true
	}
	return e.s == "+" && (e.args[0].k == kStr || e.args[1].k == kStr || isConcat(e.args[0]) || isConcat(e.args[1]))
}

func (g *gen) flatConcat(e *expr, out *[]string) {
	if isConcat(e) {
		g.flatConcat(e.args[0], out)
		g.flatConcat(e.args[1], out)
		return
	}
	*out = append(*out, g.expr(e))
}

func (g *gen) bin(e *expr) string {
	if isConcat(e) {
		var parts []string
		g.flatConcat(e, &parts)
		g.c.col.Warn(e.off, e.end-e.off, "string concatenation written as concat(); SPL converts numbers to text implicitly, the target may need an explicit cast")
		return "concat(" + strings.Join(parts, ", ") + ")"
	}
	switch e.s {
	case "and", "or":
		b := g.boolOf(e)
		return g.renderBool(b, e)
	case "xor":
		return g.fail(e, "xor", "xor has no equivalent")
	case "like":
		if g.d == dPPL {
			return "like(" + g.expr(e.args[0]) + ", " + g.expr(e.args[1]) + ")"
		}
		return g.arith(e.args[0]) + " LIKE " + g.expr(e.args[1])
	case "=", "!=", "<", ">", "<=", ">=":
		op := e.s
		if g.d.sql() && op == "!=" {
			op = "<>"
		}
		return g.arith(e.args[0]) + " " + op + " " + g.arith(e.args[1])
	}
	if e.s == "+" || e.s == "-" || e.s == "*" || e.s == "/" || e.s == "%" {
		return g.arith(e.args[0]) + " " + e.s + " " + g.arith(e.args[1])
	}
	return g.arith(e)
}

func (g *gen) arith(e *expr) string {
	if e.k != kBin || e.s == "and" || e.s == "or" {
		if e.k == kBin {
			return "(" + g.expr(e) + ")"
		}
		return g.expr(e)
	}
	switch e.s {
	case "+", "-", "*", "/", "%":
		if isConcat(e) {
			return g.bin(e)
		}
		l, r := g.arith(e.args[0]), g.arith(e.args[1])
		s := l + " " + e.s + " " + r
		return "(" + s + ")"
	}
	return "(" + g.expr(e) + ")"
}

// strftime conversion (Splunk to MySQL style, which OpenSearch and ClickHouse share).
func (g *gen) timeFormat(e *expr, f string) (string, bool) {
	var sb strings.Builder
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			sb.WriteByte(f[i])
			continue
		}
		i++
		if i >= len(f) {
			g.fail(e, "strftime", "format ends with %%")
			return "", false
		}
		switch f[i] {
		case 'Y', 'y', 'm', 'd', 'H', 'S', 'b', 'B', 'a', 'A', 'j', 'p', 'e', '%', 'I':
			sb.WriteString("%" + string(f[i]))
		case 'M':
			sb.WriteString("%i")
		case 'F':
			sb.WriteString("%Y-%m-%d")
		case 'T':
			sb.WriteString("%H:%i:%S")
		case 'D':
			sb.WriteString("%m/%d/%y")
		default:
			g.fail(e, "strftime", "format specifier %%%c has no equivalent", f[i])
			return "", false
		}
	}
	return sb.String(), true
}

func (g *gen) call(e *expr) string {
	n := e.s
	a := e.args
	argc := func(min, max int) bool {
		if len(a) < min || len(a) > max {
			g.fail(e, n, "%s takes %d..%d arguments, got %d", n, min, max, len(a))
			return false
		}
		return true
	}
	ex := func(i int) string { return g.expr(a[i]) }
	sql, ch := g.d.sql(), g.d == dCH
	fn := func(name string, lo, hi int) string {
		if !argc(lo, hi) {
			return "?"
		}
		return name + "(" + g.list(a) + ")"
	}
	switch n {
	case "true", "false":
		return n
	case "null":
		return "null"
	case "lower":
		if ch {
			return fn("lowerUTF8", 1, 1)
		}
		return fn("lower", 1, 1)
	case "upper":
		if ch {
			return fn("upperUTF8", 1, 1)
		}
		return fn("upper", 1, 1)
	case "len":
		if ch {
			return fn("lengthUTF8", 1, 1)
		}
		return fn("length", 1, 1)
	case "trim", "ltrim", "rtrim":
		if len(a) == 2 {
			return g.fail(e, n, "%s with a character set is not supported", n)
		}
		if ch {
			m := map[string]string{"trim": "trimBoth", "ltrim": "trimLeft", "rtrim": "trimRight"}
			return fn(m[n], 1, 1)
		}
		return fn(n, 1, 1)
	case "abs", "ceil", "floor", "sqrt", "exp", "pow", "sin", "cos", "tan", "atan", "coalesce", "nullif":
		lo, hi := 1, 1
		switch n {
		case "pow", "nullif":
			lo, hi = 2, 2
		case "coalesce":
			lo, hi = 1, 99
		}
		return fn(n, lo, hi)
	case "ceiling":
		return fn("ceil", 1, 1)
	case "round":
		return fn("round", 1, 2)
	case "ln":
		if ch {
			return fn("log", 1, 1)
		}
		return fn("ln", 1, 1)
	case "log":
		if !argc(1, 2) {
			return "?"
		}
		if len(a) == 1 {
			return "log10(" + ex(0) + ")"
		}
		if ch {
			return "(log(" + ex(0) + ") / log(" + ex(1) + "))"
		}
		return "log(" + ex(1) + ", " + ex(0) + ")"
	case "substr":
		return fn("substring", 2, 3)
	case "replace":
		if !argc(3, 3) {
			return "?"
		}
		if ch {
			g.c.col.Warn(e.off, e.end-e.off, "replace() takes a PCRE regular expression in SPL and an RE2 expression in ClickHouse")
			return "replaceRegexpAll(" + g.list(a) + ")"
		}
		g.c.col.Warn(e.off, e.end-e.off, "replace() takes a regular expression in SPL; the target replaces the literal text only")
		return "replace(" + g.list(a) + ")"
	case "tostring":
		if !argc(1, 2) {
			return "?"
		}
		if len(a) == 2 {
			return g.fail(e, n, "tostring with a format (%s) is not supported", a[1].s)
		}
		if ch {
			return "toString(" + ex(0) + ")"
		}
		if sql {
			return "CAST(" + ex(0) + " AS STRING)"
		}
		return "cast(" + ex(0) + " as string)"
	case "tonumber":
		if !argc(1, 2) {
			return "?"
		}
		if len(a) == 2 {
			return g.fail(e, n, "tonumber with a base is not supported")
		}
		if ch {
			return "toFloat64OrNull(" + ex(0) + ")"
		}
		if sql {
			return "CAST(" + ex(0) + " AS DOUBLE)"
		}
		return "cast(" + ex(0) + " as double)"
	case "isnull":
		if ch {
			return fn("isNull", 1, 1)
		}
		return fn("isnull", 1, 1)
	case "isnotnull":
		if ch {
			return fn("isNotNull", 1, 1)
		}
		return fn("isnotnull", 1, 1)
	case "if":
		return fn("if", 3, 3)
	case "case":
		if len(a) < 2 || len(a)%2 != 0 {
			return g.fail(e, n, "case() needs condition/value pairs")
		}
		if !sql {
			return g.fail(e, n, "PPL on OpenSearch 2.x has no case expression")
		}
		var sb strings.Builder
		sb.WriteString("CASE")
		for i := 0; i < len(a); i += 2 {
			if a[i].k == kNum && a[i].s == "true" || a[i].k == kCall && a[i].s == "true" {
				sb.WriteString(" ELSE " + ex(i+1))
				sb.WriteString(" END")
				return sb.String()
			}
			sb.WriteString(" WHEN " + g.renderBool(g.boolOf(a[i]), a[i]) + " THEN " + ex(i+1))
		}
		sb.WriteString(" END")
		g.c.col.Warn(e.off, e.end-e.off, "case() without a final true() default returns null in SPL; the SQL CASE also returns null")
		return sb.String()
	case "now":
		return "now()"
	case "like":
		if !argc(2, 2) {
			return "?"
		}
		if g.d == dPPL {
			return "like(" + g.list(a) + ")"
		}
		return ex(0) + " LIKE " + ex(1)
	case "match":
		if !argc(2, 2) {
			return "?"
		}
		if ch {
			return "match(" + g.list(a) + ")"
		}
		return g.fail(e, n, "regular expression matching in a condition is not available on this target (PPL/SQL on OpenSearch)")
	case "cidrmatch":
		if !argc(2, 2) {
			return "?"
		}
		if ch {
			return "isIPAddressInRange(toString(" + ex(1) + "), " + ex(0) + ")"
		}
		return "cidrmatch(" + ex(1) + ", " + ex(0) + ")"
	case "in":
		if len(a) < 2 {
			return g.fail(e, n, "in() needs a value list")
		}
		return ex(0) + " in (" + g.list(a[1:]) + ")"
	case "strftime":
		if !argc(2, 2) {
			return "?"
		}
		if a[1].k != kStr {
			return g.fail(e, n, "the format must be a string literal")
		}
		f, ok := g.timeFormat(e, a[1].s)
		if !ok {
			return "?"
		}
		fnm := "date_format"
		if ch {
			fnm = "formatDateTime"
		}
		g.c.col.Warn(e.off, e.end-e.off, "strftime is rendered in the server time zone (UTC) of the target")
		return fnm + "(" + ex(0) + ", " + g.str(f) + ")"
	case "json_extract":
		if g.d == dPPL || sql && !ch {
			return fn("json_extract", 2, 2)
		}
		return g.fail(e, n, "json_extract is not translated for this target")
	case "min", "max":
		return g.fail(e, n, "%s() of several values is not supported", n)
	}
	return g.fail(e, n, "function %s() has no equivalent", n)
}

// ---- time modifiers ----

var timeUnits = map[string]string{"s": "SECOND", "sec": "SECOND", "secs": "SECOND", "second": "SECOND", "seconds": "SECOND",
	"m": "MINUTE", "min": "MINUTE", "mins": "MINUTE", "minute": "MINUTE", "minutes": "MINUTE",
	"h": "HOUR", "hr": "HOUR", "hrs": "HOUR", "hour": "HOUR", "hours": "HOUR",
	"d": "DAY", "day": "DAY", "days": "DAY", "w": "WEEK", "week": "WEEK", "weeks": "WEEK",
	"mon": "MONTH", "month": "MONTH", "months": "MONTH", "q": "QUARTER", "quarter": "QUARTER", "quarters": "QUARTER",
	"y": "YEAR", "yr": "YEAR", "yrs": "YEAR", "year": "YEAR", "years": "YEAR"}

// timeValue renders an earliest/latest modifier as a timestamp expression.
func (g *gen) timeValue(v *expr) string {
	s := strings.TrimSpace(v.s)
	now := "now()"
	if s == "now" || s == "" {
		return now
	}
	if s == "0" {
		if g.d == dCH {
			return "toDateTime(0)"
		}
		return "from_unixtime(0)"
	}
	if f, ok := parseNum(s); ok && f > 1e8 { // epoch seconds
		if g.d == dCH {
			return "toDateTime(" + s + ")"
		}
		return "from_unixtime(" + s + ")"
	}
	if t, ok := parseAbs(s); ok {
		g.c.col.Warn(v.off, v.end-v.off, "absolute time %q is taken as UTC", s)
		if g.d == dCH {
			return "toDateTime(" + g.str(t) + ")"
		}
		return "timestamp(" + g.str(t) + ")"
	}
	snap := ""
	if i := strings.IndexByte(s, '@'); i >= 0 {
		snap = s[i:]
		s = s[:i]
	}
	if s == "" { // a bare snap such as @d
		g.c.col.Warn(v.off, v.end-v.off, "snap-to %q is ignored: the boundary is now instead of aligned to the snapped unit", snap)
		return now
	}
	sign := byte('-')
	if s[0] == '-' || s[0] == '+' {
		sign = s[0]
		s = s[1:]
	}
	j := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	n, unit := s[:j], strings.ToLower(s[j:])
	if n == "" {
		n = "1"
	}
	u, ok := timeUnits[unit]
	if !ok || strings.ContainsAny(unit, "+-") {
		return g.fail(v, "time modifier", "cannot read the time modifier %q", v.s)
	}
	if snap != "" {
		g.c.col.Warn(v.off, v.end-v.off, "snap-to %q is ignored: the boundary is a rolling offset from now instead of aligned to the snapped unit", snap)
	}
	if g.d == dCH {
		op := "-"
		if sign == '+' {
			op = "+"
		}
		return "now() " + op + " INTERVAL " + n + " " + u
	}
	fnm := "date_sub"
	if sign == '+' {
		fnm = "date_add"
	}
	return fnm + "(now(), interval " + n + " " + strings.ToLower(u) + ")"
}

func parseAbs(s string) (string, bool) {
	// MM/DD/YYYY:HH:MM:SS
	if len(s) == 19 && s[2] == '/' && s[5] == '/' && s[10] == ':' {
		return s[6:10] + "-" + s[0:2] + "-" + s[3:5] + " " + s[11:], true
	}
	return "", false
}

func (g *gen) timeCol() string { return g.ident(g.m.Time) }

func (g *gen) timePred(e *expr) string {
	op := ">="
	if e.s == "latest" {
		op = "<"
	}
	return g.timeCol() + " " + op + " " + g.timeValue(e.args[0])
}

// spanParts splits "5m" into (5, unit).
func spanParts(s string) (int, string, bool) {
	j := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	n, err := strconv.Atoi(s[:j])
	if err != nil || n <= 0 {
		if j == 0 {
			n = 1
		} else {
			return 0, "", false
		}
	}
	u, ok := timeUnits[strings.ToLower(s[j:])]
	if !ok {
		return 0, "", false
	}
	return n, u, true
}

// spanText renders a time bucket expression.
func (g *gen) spanText(span string, at *expr) string {
	n, u, ok := spanParts(span)
	if !ok {
		return g.fail(at, "span", "cannot read span %q", span)
	}
	switch g.d {
	case dPPL:
		abbr := map[string]string{"SECOND": "s", "MINUTE": "m", "HOUR": "h", "DAY": "d", "WEEK": "w", "MONTH": "M", "QUARTER": "q", "YEAR": "y"}[u]
		return fmt.Sprintf("span(%s, %d%s)", g.timeCol(), n, abbr)
	case dCH:
		return fmt.Sprintf("toStartOfInterval(%s, INTERVAL %d %s)", g.timeCol(), n, u)
	}
	secs := map[string]int{"SECOND": 1, "MINUTE": 60, "HOUR": 3600, "DAY": 86400, "WEEK": 604800}[u]
	if secs == 0 {
		return g.fail(at, "span", "month, quarter and year spans are not supported in OpenSearch SQL")
	}
	w := n * secs
	return fmt.Sprintf("from_unixtime(floor(unix_timestamp(%s) / %d) * %d)", g.timeCol(), w, w)
}

var _ = math.Pi
