package query

import (
	"strings"
)

// PPL is OpenSearch Piped Processing Language: `source=index | where ... | stats count() by field | head 20`.
type ppl struct{}

func init() { Default.Register(ppl{}) }

func (ppl) ID() string    { return "ppl" }
func (ppl) Label() string { return "PPL (Piped Processing Language)" }

var pplFirst = map[string]bool{"source": true, "search": true, "describe": true, "show": true}

var pplCommands = map[string]string{
	"where": "keep rows matching a condition", "fields": "keep or remove columns", "table": "keep columns",
	"stats": "aggregate, optionally grouped with by", "eventstats": "aggregate and add the result to every row",
	"streamstats": "running aggregate", "eval": "compute a new field", "sort": "order rows",
	"head": "keep the first N rows", "tail": "keep the last N rows", "top": "most common values",
	"rare": "least common values", "dedup": "remove duplicates", "rename": "rename columns",
	"parse": "extract fields with a regular expression", "grok": "extract fields with a grok pattern",
	"patterns": "extract log patterns", "lookup": "enrich from another index", "join": "join with another source",
	"trendline": "moving average", "fillnull": "replace nulls", "expand": "one row per array element",
	"flatten": "flatten an object field", "bin": "bucket a field", "timechart": "aggregate over time",
	"append": "append another search", "appendcol": "append columns of another search", "reverse": "reverse row order",
	"kmeans": "cluster", "ad": "anomaly detection", "ml": "machine learning command", "subquery": "subquery",
}

var pplFunctions = []string{"count", "sum", "avg", "min", "max", "dc", "distinct_count", "stddev_pop", "stddev_samp",
	"var_pop", "var_samp", "percentile", "percentile_approx", "earliest", "latest", "first", "last", "take", "values",
	"span", "now", "date_format", "date_add", "date_sub", "datediff", "timestampadd", "unix_timestamp", "from_unixtime",
	"if", "ifnull", "isnull", "isnotnull", "case", "coalesce", "length", "lower", "upper", "trim", "substring", "concat",
	"replace", "regexp", "like", "match", "match_phrase", "query_string", "abs", "ceil", "floor", "round", "sqrt", "pow",
	"cast", "json_extract", "cidrmatch", "geoip"}

func pplLex(text string) []token {
	return lex(text, lexOpts{backtick: true, word: func(b byte) bool {
		return isIdentByte(b) || b == '.' || b == '@' || b == '*' || b == ':' || b == '-' || b == '$' || b == '?'
	}})
}

// pplSplit splits tokens at top level pipes.
func pplSplit(toks []token) [][]token {
	var cmds [][]token
	var cur []token
	depth := 0
	for _, t := range toks {
		if t.kind == tPunct {
			switch t.text {
			case "(", "[":
				depth++
			case ")", "]":
				depth--
			case "|":
				if depth == 0 {
					cmds = append(cmds, cur)
					cur = nil
					continue
				}
			}
		}
		cur = append(cur, t)
	}
	return append(cmds, cur)
}

func (ppl) Validate(text string) []Diagnostic {
	if d := checkSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []Diagnostic{errAt(text, 0, 0, "the query is empty")}
	}
	toks := pplLex(text)
	ds := append(badTokens(text, toks), balanced(text, toks)...)
	for _, t := range toks {
		if t.kind == tPunct && t.text == ";" {
			ds = append(ds, errAt(text, t.off, 1, "only one statement is allowed; remove the ';'"))
		}
	}
	cmds := pplSplit(toks)
	for i, c := range cmds {
		if len(c) == 0 {
			off := len(text)
			if i < len(cmds)-1 || len(toks) > 0 {
				if i > 0 && len(cmds[i-1]) > 0 {
					p := cmds[i-1][len(cmds[i-1])-1]
					off = p.off + len(p.text)
				} else if len(toks) > 0 {
					off = toks[0].off
				}
			}
			ds = append(ds, errAt(text, off, 1, "empty command next to a '|'"))
			continue
		}
		name := strings.ToLower(c[0].text)
		if c[0].kind != tWord {
			ds = append(ds, errAt(text, c[0].off, len(c[0].text), "expected a command name"))
			continue
		}
		if i == 0 {
			if !pplFirst[name] {
				ds = append(ds, errAt(text, c[0].off, len(c[0].text), "a PPL query starts with source=<index> (or search, describe, show), not %q", c[0].text))
			} else if name == "source" || name == "search" {
				if !hasSource(c) {
					ds = append(ds, errAt(text, c[0].off, len(c[0].text), "missing the index: write source=<index>"))
				}
			}
			continue
		}
		if _, ok := pplCommands[name]; !ok {
			ds = append(ds, errAt(text, c[0].off, len(c[0].text), "unknown PPL command %q", c[0].text))
			continue
		}
		if len(c) == 1 && name != "reverse" && name != "flatten" {
			ds = append(ds, warnAt(text, c[0].off, len(c[0].text), "command %q has no arguments", c[0].text))
		}
	}
	return ds
}

func hasSource(c []token) bool { return sourceName(c) != "" }

func (p ppl) Normalize(text string) (string, error) {
	if ds := p.Validate(text); HasErrors(ds) {
		return "", &ValidationError{Diagnostics: ds}
	}
	toks := pplLex(text)
	cmds := pplSplit(toks)
	var parts []string
	for _, c := range cmds {
		parts = append(parts, joinTokens(text, c))
	}
	return strings.Join(parts, " | "), nil
}

// joinTokens rebuilds text from tokens, keeping one space where the original had any whitespace.
func joinTokens(text string, c []token) string {
	var sb strings.Builder
	for i, t := range c {
		if i > 0 {
			prev := c[i-1]
			if prev.off+len(prev.text) < t.off {
				sb.WriteByte(' ')
			}
		}
		sb.WriteString(t.text)
	}
	return sb.String()
}

func (ppl) Explain(text string) Explanation {
	toks := pplLex(text)
	cmds := pplSplit(toks)
	ex := Explanation{}
	var fns, fields []string
	for i, c := range cmds {
		if len(c) == 0 {
			continue
		}
		name := strings.ToLower(c[0].text)
		if i == 0 {
			if idx := sourceName(c); idx != "" {
				ex.Sources = append(ex.Sources, idx)
				ex.Steps = append(ex.Steps, "read from "+idx)
			} else {
				ex.Steps = append(ex.Steps, name)
			}
			continue
		}
		desc := pplCommands[name]
		if desc == "" {
			desc = "unknown command"
		}
		ex.Steps = append(ex.Steps, name+": "+desc)
		for j, t := range c {
			if t.kind == tWord && j+1 < len(c) && c[j+1].text == "(" && !isKeyword(t.text) {
				fns = append(fns, strings.ToLower(t.text))
			}
			if strings.EqualFold(t.text, "by") {
				for _, f := range c[j+1:] {
					if f.kind == tWord || f.kind == tQuoted {
						fields = append(fields, strings.Trim(f.text, "`"))
					}
				}
			}
		}
		if name == "fields" || name == "table" || name == "sort" || name == "dedup" || name == "rename" {
			for _, f := range c[1:] {
				if (f.kind == tWord || f.kind == tQuoted) && !isKeyword(f.text) && f.text != "-" && f.text != "+" {
					fields = append(fields, strings.Trim(f.text, "`+-"))
				}
			}
		}
	}
	ex.Functions, ex.Fields = uniqSorted(fns), uniqSorted(fields)
	hasHead := false
	for _, c := range cmds[1:] {
		if len(c) > 0 && (strings.EqualFold(c[0].text, "head") || strings.EqualFold(c[0].text, "tail")) {
			hasHead = true
		}
	}
	if !hasHead {
		ex.Notes = append(ex.Notes, "no head command: the result is cut at the row limit of the request")
	}
	ex.Summary = "PPL query with " + itoa(len(cmds)) + " command(s)"
	if len(ex.Sources) > 0 {
		ex.Summary += " over " + strings.Join(ex.Sources, ", ")
	}
	return ex
}

func isKeyword(s string) bool {
	switch strings.ToLower(s) {
	case "by", "as", "and", "or", "not", "in", "like", "asc", "desc", "true", "false", "null", "is", "span":
		return true
	}
	return false
}

func sourceName(c []token) string {
	for i, t := range c {
		if strings.EqualFold(t.text, "source") && i+2 < len(c) && c[i+1].text == "=" {
			return strings.Trim(c[i+2].text, "`'\"")
		}
	}
	return ""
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

func (ppl) Complete(text string, pos int, cx CompleteContext) []Completion {
	pos = max(0, min(pos, len(text)))
	word, start := wordBefore(text, pos, func(b byte) bool { return isIdentByte(b) || b == '.' || b == '@' })
	before := strings.TrimRight(text[:start], " \t\n")
	var out []Completion
	switch {
	case before == "":
		out = []Completion{{Label: "source", Kind: "command", Detail: "source=<index>", Insert: "source="}, {Label: "search", Kind: "command", Detail: "search source=<index>"},
			{Label: "describe", Kind: "command", Detail: "describe <index>"}, {Label: "show", Kind: "command", Detail: "show datasources"}}
	case strings.HasSuffix(before, "|"):
		names := make([]string, 0, len(pplCommands))
		for n := range pplCommands {
			names = append(names, n)
		}
		for _, n := range uniqSorted(names) {
			out = append(out, Completion{Label: n, Kind: "command", Detail: pplCommands[n]})
		}
	case strings.HasSuffix(strings.ToLower(before), " by") || strings.HasSuffix(before, ",") || endsWithWord(before, "fields", "sort", "dedup", "rename", "where", "and", "or", "eval", "top", "rare"):
		for _, f := range uniqSorted(cx.Fields) {
			out = append(out, Completion{Label: f, Kind: "field"})
		}
		for _, fn := range pplFunctions {
			out = append(out, Completion{Label: fn, Kind: "function", Insert: fn + "("})
		}
	case endsWithWord(before, "stats", "eventstats", "streamstats"):
		for _, fn := range pplFunctions[:12] {
			out = append(out, Completion{Label: fn, Kind: "function", Insert: fn + "("})
		}
	default:
		for _, k := range []string{"by", "as", "and", "or", "not", "in", "like", "asc", "desc"} {
			out = append(out, Completion{Label: k, Kind: "keyword"})
		}
		for _, f := range uniqSorted(cx.Fields) {
			out = append(out, Completion{Label: f, Kind: "field"})
		}
	}
	return filterPrefix(out, word)
}

func endsWithWord(s string, words ...string) bool {
	last := s
	if i := strings.LastIndexAny(s, " \t\n|,(="); i >= 0 {
		last = s[i+1:]
	}
	for _, w := range words {
		if strings.EqualFold(last, w) {
			return true
		}
	}
	return false
}

// PPLTimeFilter returns a copy of a PPL query with a time range condition inserted right after the source
// command: `source=x | where `ts` >= '2026-...' and `ts` < '...' | ...`. Both bounds are optional ("" skips it).
// field must be a plain field name; it is backtick quoted. Bounds use PPL's timestamp literal format.
func PPLTimeFilter(text, field, from, to string) (string, error) {
	if field == "" || strings.ContainsAny(field, "`'\"\n|;()") {
		return "", &ValidationError{Diagnostics: []Diagnostic{{Severity: "error", Message: "timeField must be a plain field name"}}}
	}
	toks := pplLex(text)
	cmds := pplSplit(toks)
	if len(cmds) == 0 || len(cmds[0]) == 0 || !(strings.EqualFold(cmds[0][0].text, "source") || strings.EqualFold(cmds[0][0].text, "search")) {
		return text, nil // describe / show: nothing to filter
	}
	var conds []string
	if from != "" {
		conds = append(conds, "`"+field+"` >= '"+from+"'")
	}
	if to != "" {
		conds = append(conds, "`"+field+"` < '"+to+"'")
	}
	if len(conds) == 0 {
		return text, nil
	}
	first := cmds[0]
	end := first[len(first)-1].off + len(first[len(first)-1].text)
	return text[:end] + " | where " + strings.Join(conds, " and ") + text[end:], nil
}
