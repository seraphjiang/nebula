package builtin

import (
	"nebula.dev/nebula/core/server/query"
	"strings"
)

// PPL is OpenSearch Piped Processing Language: `source=index | where ... | stats count() by field | head 20`.
type ppl struct{}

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

func pplLex(text string) []query.Token { return query.Tokens("ppl", text) }

// pplSplit splits tokens at top level pipes.
func pplSplit(toks []query.Token) [][]query.Token {
	var cmds [][]query.Token
	var cur []query.Token
	depth := 0
	for _, t := range toks {
		if t.Kind == query.TPunct {
			switch t.Text {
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

func (ppl) Validate(text string) []query.Diagnostic {
	if d := query.CheckSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []query.Diagnostic{query.ErrAt(text, 0, 0, "the query is empty")}
	}
	toks := pplLex(text)
	ds := append(query.BadTokens(text, toks), query.Balanced(text, toks)...)
	for _, t := range toks {
		if t.Kind == query.TPunct && t.Text == ";" {
			ds = append(ds, query.ErrAt(text, t.Off, 1, "only one statement is allowed; remove the ';'"))
		}
	}
	cmds := pplSplit(toks)
	for i, c := range cmds {
		if len(c) == 0 {
			off := len(text)
			if i < len(cmds)-1 || len(toks) > 0 {
				if i > 0 && len(cmds[i-1]) > 0 {
					p := cmds[i-1][len(cmds[i-1])-1]
					off = p.Off + len(p.Text)
				} else if len(toks) > 0 {
					off = toks[0].Off
				}
			}
			ds = append(ds, query.ErrAt(text, off, 1, "empty command next to a '|'"))
			continue
		}
		name := strings.ToLower(c[0].Text)
		if c[0].Kind != query.TWord {
			ds = append(ds, query.ErrAt(text, c[0].Off, len(c[0].Text), "expected a command name"))
			continue
		}
		if i == 0 {
			if !pplFirst[name] {
				ds = append(ds, query.ErrAt(text, c[0].Off, len(c[0].Text), "a PPL query starts with source=<index> (or search, describe, show), not %q", c[0].Text))
			} else if name == "source" || name == "search" {
				if !hasSource(c) {
					ds = append(ds, query.ErrAt(text, c[0].Off, len(c[0].Text), "missing the index: write source=<index>"))
				}
			}
			continue
		}
		if _, ok := pplCommands[name]; !ok {
			ds = append(ds, query.ErrAt(text, c[0].Off, len(c[0].Text), "unknown PPL command %q", c[0].Text))
			continue
		}
		if len(c) == 1 && name != "reverse" && name != "flatten" {
			ds = append(ds, query.WarnAt(text, c[0].Off, len(c[0].Text), "command %q has no arguments", c[0].Text))
		}
	}
	return ds
}

func hasSource(c []query.Token) bool { return sourceName(c) != "" }

func (p ppl) Normalize(text string) (string, error) {
	if ds := p.Validate(text); query.HasErrors(ds) {
		return "", &query.ValidationError{Diagnostics: ds}
	}
	toks := pplLex(text)
	cmds := pplSplit(toks)
	var parts []string
	for _, c := range cmds {
		parts = append(parts, query.JoinTokens(text, c))
	}
	return strings.Join(parts, " | "), nil
}

func (ppl) Explain(text string) query.Explanation {
	toks := pplLex(text)
	cmds := pplSplit(toks)
	ex := query.Explanation{}
	var fns, fields []string
	for i, c := range cmds {
		if len(c) == 0 {
			continue
		}
		name := strings.ToLower(c[0].Text)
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
			if t.Kind == query.TWord && j+1 < len(c) && c[j+1].Text == "(" && !isKeyword(t.Text) {
				fns = append(fns, strings.ToLower(t.Text))
			}
			if strings.EqualFold(t.Text, "by") {
				for _, f := range c[j+1:] {
					if f.Kind == query.TWord || f.Kind == query.TQuoted {
						fields = append(fields, strings.Trim(f.Text, "`"))
					}
				}
			}
		}
		if name == "fields" || name == "table" || name == "sort" || name == "dedup" || name == "rename" {
			for _, f := range c[1:] {
				if (f.Kind == query.TWord || f.Kind == query.TQuoted) && !isKeyword(f.Text) && f.Text != "-" && f.Text != "+" {
					fields = append(fields, strings.Trim(f.Text, "`+-"))
				}
			}
		}
	}
	ex.Functions, ex.Fields = query.UniqSorted(fns), query.UniqSorted(fields)
	hasHead := false
	for _, c := range cmds[1:] {
		if len(c) > 0 && (strings.EqualFold(c[0].Text, "head") || strings.EqualFold(c[0].Text, "tail")) {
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

func sourceName(c []query.Token) string {
	for i, t := range c {
		if strings.EqualFold(t.Text, "source") && i+2 < len(c) && c[i+1].Text == "=" {
			return strings.Trim(c[i+2].Text, "`'\"")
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

func (ppl) Complete(text string, pos int, cx query.CompleteContext) []query.Completion {
	pos = max(0, min(pos, len(text)))
	word, start := query.WordBefore(text, pos, func(b byte) bool { return query.IsIdentByte(b) || b == '.' || b == '@' })
	before := strings.TrimRight(text[:start], " \t\n")
	var out []query.Completion
	switch {
	case before == "":
		out = []query.Completion{{Label: "source", Kind: "command", Detail: "source=<index>", Insert: "source="}, {Label: "search", Kind: "command", Detail: "search source=<index>"},
			{Label: "describe", Kind: "command", Detail: "describe <index>"}, {Label: "show", Kind: "command", Detail: "show datasources"}}
	case strings.HasSuffix(before, "|"):
		names := make([]string, 0, len(pplCommands))
		for n := range pplCommands {
			names = append(names, n)
		}
		for _, n := range query.UniqSorted(names) {
			out = append(out, query.Completion{Label: n, Kind: "command", Detail: pplCommands[n]})
		}
	case strings.HasSuffix(strings.ToLower(before), " by") || strings.HasSuffix(before, ",") || endsWithWord(before, "fields", "sort", "dedup", "rename", "where", "and", "or", "eval", "top", "rare"):
		for _, f := range query.UniqSorted(cx.Fields) {
			out = append(out, query.Completion{Label: f, Kind: "field"})
		}
		for _, fn := range pplFunctions {
			out = append(out, query.Completion{Label: fn, Kind: "function", Insert: fn + "("})
		}
	case endsWithWord(before, "stats", "eventstats", "streamstats"):
		for _, fn := range pplFunctions[:12] {
			out = append(out, query.Completion{Label: fn, Kind: "function", Insert: fn + "("})
		}
	default:
		for _, k := range []string{"by", "as", "and", "or", "not", "in", "like", "asc", "desc"} {
			out = append(out, query.Completion{Label: k, Kind: "keyword"})
		}
		for _, f := range query.UniqSorted(cx.Fields) {
			out = append(out, query.Completion{Label: f, Kind: "field"})
		}
	}
	return query.FilterPrefix(out, word)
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
func (ppl) FilterTime(text, field, from, to string) (string, error) {
	return PPLTimeFilter(text, field, from, to)
}

// PPLTimeFilter is the PPL time filter as a function (see FilterTime).
func PPLTimeFilter(text, field, from, to string) (string, error) {
	if field == "" || strings.ContainsAny(field, "`'\"\n|;()") {
		return "", &query.ValidationError{Diagnostics: []query.Diagnostic{{Severity: "error", Message: "timeField must be a plain field name"}}}
	}
	toks := pplLex(text)
	cmds := pplSplit(toks)
	if len(cmds) == 0 || len(cmds[0]) == 0 || !(strings.EqualFold(cmds[0][0].Text, "source") || strings.EqualFold(cmds[0][0].Text, "search")) {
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
	end := first[len(first)-1].Off + len(first[len(first)-1].Text)
	return text[:end] + " | where " + strings.Join(conds, " and ") + text[end:], nil
}
