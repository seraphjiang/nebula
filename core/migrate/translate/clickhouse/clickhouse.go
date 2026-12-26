// Package clickhouse validates ClickHouse SQL (read-only statements) and passes it through, rewriting table and
// column names to the target OpenTelemetry schema through the TableMap and FieldMap hints. Anything that is not a
// reading statement, and clauses the Nebula connector cannot take (FORMAT, INTO OUTFILE), is reported.
package clickhouse

import (
	"context"
	"sort"
	"strings"

	"nebula.dev/nebula/core/migrate/translate"
)

func init() { translate.RegisterBuiltin(Translator{}) }

// Translator implements translate.Translator for ClickHouse SQL.
type Translator struct{}

func (Translator) ID() string     { return "clickhouse" }
func (Translator) From() []string { return []string{translate.ClickHouse} }
func (Translator) To() []string   { return []string{translate.SQL} }

type tk struct {
	kind     byte // w word, q quoted identifier, s string, n number, p punct
	s        string
	off, end int
}

func lex(src string) ([]tk, int) {
	var out []tk
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '-' && i+1 < len(src) && src[i+1] == '-' || c == '#' && i+1 < len(src) && src[i+1] == ' ':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return out, i
			}
			i += j + 4
		case c == '\'' || c == '`' || c == '"':
			j := i + 1
			for j < len(src) && src[j] != c {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) {
				return out, i
			}
			k := byte('q')
			if c == '\'' {
				k = 's'
			}
			out = append(out, tk{k, src[i : j+1], i, j + 1})
			i = j + 1
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '.' || src[j] == 'e' || src[j] == 'E') {
				j++
			}
			out = append(out, tk{'n', src[i:j], i, j})
			i = j
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80:
			j := i + 1
			for j < len(src) && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9' || src[j] >= 0x80) {
				j++
			}
			out = append(out, tk{'w', src[i:j], i, j})
			i = j
		default:
			n := 1
			if i+1 < len(src) {
				switch src[i : i+2] {
				case "<=", ">=", "!=", "<>", "||", "::", "->":
					n = 2
				}
			}
			out = append(out, tk{'p', src[i : i+n], i, i + n})
			i += n
		}
	}
	return out, -1
}

var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`select from where group by order limit offset having join on using inner left right full outer cross semi anti
	any all asof union intersect except distinct as asc desc with over partition rows range between and or not in is null like ilike case when then else
	end interval true false array tuple settings format prewhere sample final global fetch first next only ties totals rollup cube exists
	cast extract second minute hour day week month quarter year nulls last values lambda
	show describe desc explain table tables databases columns into outfile truncate`) {
		keywords[k] = true
	}
}

var writeWords = map[string]bool{"insert": true, "update": true, "delete": true, "drop": true, "alter": true, "create": true, "truncate": true,
	"attach": true, "detach": true, "grant": true, "revoke": true, "rename": true, "optimize": true, "kill": true, "system": true, "set": true,
	"use": true, "exchange": true, "undrop": true, "check": true}

type edit struct {
	off, end int
	text     string
}

func (Translator) Translate(ctx context.Context, req translate.TranslateRequest) (translate.TranslateResult, error) {
	if translate.Canonical(req.ToLanguage) != translate.SQL {
		return translate.TranslateResult{}, translate.ErrNoTranslator
	}
	src := req.Text
	col := translate.NewCollector(src)
	toks, bad := lex(src)
	if bad >= 0 {
		col.Unsupp("syntax", bad, 1, "unterminated string, identifier or comment")
		return col.Result("", translate.SQL), nil
	}
	if len(toks) == 0 {
		col.Unsupp("syntax", 0, 0, "empty statement")
		return col.Result("", translate.SQL), nil
	}
	// balance and single statement
	depth := 0
	var stack []tk
	for i, t := range toks {
		if t.kind != 'p' {
			continue
		}
		switch t.s {
		case "(", "[", "{":
			stack = append(stack, t)
			depth++
		case ")", "]", "}":
			want := map[string]string{")": "(", "]": "[", "}": "{"}[t.s]
			if len(stack) == 0 || stack[len(stack)-1].s != want {
				col.Unsupp("syntax", t.off, 1, "unexpected %q", t.s)
				return col.Result("", translate.SQL), nil
			}
			stack = stack[:len(stack)-1]
		case ";":
			if i != len(toks)-1 {
				col.Unsupp("statement", t.off, 1, "only one statement is allowed")
			}
		}
	}
	for _, t := range stack {
		col.Unsupp("syntax", t.off, 1, "%q is never closed", t.s)
	}
	first := strings.ToLower(toks[0].s)
	switch first {
	case "select", "with", "show", "describe", "desc", "explain":
	default:
		col.Unsupp("statement", toks[0].off, len(toks[0].s), "only reading statements (select, with, show, describe, explain) can be migrated, not %q", toks[0].s)
	}
	for i, t := range toks {
		if t.kind == 'w' && i > 0 && writeWords[strings.ToLower(t.s)] && !(i+1 < len(toks) && toks[i+1].s == "(") {
			col.Unsupp("statement", t.off, len(t.s), "%q is not allowed in a read-only query", t.s)
		}
		if t.kind == 'w' && strings.EqualFold(t.s, "into") && i+1 < len(toks) && strings.EqualFold(toks[i+1].s, "outfile") {
			col.Unsupp("INTO OUTFILE", t.off, len(t.s)+len(toks[i+1].s)+1, "INTO OUTFILE writes files and is not allowed")
		}
	}
	if len(col.Unsupported) > 0 {
		return col.Result("", translate.SQL), nil
	}
	mp := translate.NewMapper(translate.ClickHouse, req.Hints)
	h := req.Hints
	var edits []edit
	cut := len(src) // position where a trailing FORMAT clause starts
	// FORMAT clause at top level
	d := 0
	for _, t := range toks {
		if t.kind == 'p' && (t.s == "(" || t.s == "[" || t.s == "{") {
			d++
		} else if t.kind == 'p' && (t.s == ")" || t.s == "]" || t.s == "}") {
			d--
		} else if d == 0 && t.kind == 'w' && strings.EqualFold(t.s, "format") {
			cut = t.off
			col.Warn(t.off, len(src)-t.off, "the FORMAT clause is removed: the Nebula ClickHouse connector chooses the output format")
			break
		}
	}
	// aliases defined in the statement
	aliases := map[string]bool{}
	for i, t := range toks {
		if t.kind == 'w' && strings.EqualFold(t.s, "as") && i+1 < len(toks) && (toks[i+1].kind == 'w' || toks[i+1].kind == 'q') {
			aliases[strings.Trim(toks[i+1].s, "`\"")] = true
		}
	}
	tableAlias := map[string]bool{}
	ident := func(s string) string {
		simple := s != "" && !strings.ContainsAny(s, " .-`\"'()")
		if simple {
			return s
		}
		return "`" + strings.NewReplacer("`", "", `\`, "").Replace(s) + "`"
	}
	name := func(t tk) string { return strings.Trim(t.s, "`\"") }
	skip := map[int]bool{}
	// pass 1: table references
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind != 'w' || !(strings.EqualFold(t.s, "from") || strings.EqualFold(t.s, "join")) || t.off >= cut {
			continue
		}
		j := i + 1
		if j >= len(toks) || (toks[j].kind != 'w' && toks[j].kind != 'q') {
			continue
		}
		if toks[j].kind == 'w' && keywords[strings.ToLower(toks[j].s)] {
			continue
		}
		full, last := name(toks[j]), j
		if j+2 < len(toks) && toks[j+1].s == "." && (toks[j+2].kind == 'w' || toks[j+2].kind == 'q') {
			full = name(toks[j]) + "." + name(toks[j+2])
			last = j + 2
		}
		if last+1 < len(toks) && toks[last+1].s == "(" { // table function
			continue
		}
		bare := full
		if k := strings.LastIndexByte(full, '.'); k >= 0 {
			bare = full[k+1:]
		}
		to, ok := h.TableMap[full]
		if !ok {
			to, ok = h.TableMap[bare]
		}
		if ok && to != full {
			edits = append(edits, edit{toks[j].off, toks[last].end, safeTable(to)})
		}
		for k := j; k <= last; k++ {
			skip[k] = true
		}
		tableAlias[bare] = true
		tableAlias[full] = true
		if last+1 < len(toks) {
			n := toks[last+1]
			if strings.EqualFold(n.s, "as") && last+2 < len(toks) {
				tableAlias[name(toks[last+2])] = true
				skip[last+2] = true
			} else if (n.kind == 'w' && !keywords[strings.ToLower(n.s)]) || n.kind == 'q' {
				tableAlias[name(n)] = true
				skip[last+1] = true
			}
		}
	}
	// pass 2: columns
	inBrace := 0
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.off >= cut {
			break
		}
		if t.kind == 'p' {
			switch t.s {
			case "{":
				inBrace++
			case "}":
				inBrace--
			}
			continue
		}
		if inBrace > 0 || skip[i] || (t.kind != 'w' && t.kind != 'q') {
			continue
		}
		low := strings.ToLower(t.s)
		if t.kind == 'w' && keywords[low] {
			continue
		}
		if i+1 < len(toks) && toks[i+1].s == "(" && t.kind == 'w' {
			continue // function call
		}
		if i > 0 && toks[i-1].s == "::" {
			continue // a type
		}
		if i > 0 && strings.EqualFold(toks[i-1].s, "as") {
			continue // alias definition
		}
		if i > 0 && toks[i-1].s == "." {
			continue // handled with its qualifier
		}
		nm := name(t)
		colTok, colName := t, nm
		if i+2 < len(toks) && toks[i+1].s == "." && (toks[i+2].kind == 'w' || toks[i+2].kind == 'q') && tableAlias[nm] {
			colTok, colName = toks[i+2], name(toks[i+2])
			skip[i+2] = true
			i += 2
		} else if tableAlias[nm] {
			continue
		}
		to, changed := mp.Field(colName)
		if !changed {
			continue
		}
		if aliases[colName] {
			col.Warn(colTok.off, colTok.end-colTok.off, "%q is also an alias defined in the query; it was mapped as a column, check the result", colName)
		}
		edits = append(edits, edit{colTok.off, colTok.end, ident(to)})
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].off < edits[j].off })
	var sb strings.Builder
	last := 0
	for _, e := range edits {
		if e.off < last {
			continue
		}
		sb.WriteString(src[last:e.off])
		sb.WriteString(e.text)
		last = e.end
	}
	sb.WriteString(src[last:cut])
	text := strings.TrimRight(sb.String(), " \t\r\n;") + ""
	return col.Result(text, translate.SQL), nil
}

func safeTable(s string) string {
	if strings.ContainsAny(s, " `\"'();") {
		return "`" + strings.NewReplacer("`", "").Replace(s) + "`"
	}
	return s
}
