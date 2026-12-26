package query

import (
	"strings"
)

// SQL covers the read-only SQL dialects of the datasource types that accept it (ClickHouse, OpenSearch SQL).
// It rejects anything but a single reading statement; connectors enforce the same again on their side.
type sqlLang struct{}

func init() { Default.Register(sqlLang{}) }

func (sqlLang) ID() string    { return "sql" }
func (sqlLang) Label() string { return "SQL" }

var sqlReadFirst = map[string]bool{"select": true, "with": true, "show": true, "describe": true, "desc": true, "explain": true}

var sqlWriteWords = map[string]bool{"insert": true, "update": true, "delete": true, "drop": true, "alter": true, "create": true,
	"truncate": true, "attach": true, "detach": true, "grant": true, "revoke": true, "rename": true, "optimize": true, "kill": true,
	"system": true, "set": true, "use": true, "replace": true, "merge": true, "call": true, "exec": true, "execute": true, "into": true}

var sqlKeywords = []string{"select", "from", "where", "group by", "order by", "limit", "offset", "having", "join", "left join",
	"inner join", "on", "as", "and", "or", "not", "in", "like", "between", "is null", "is not null", "distinct", "union all",
	"with", "case when", "asc", "desc", "count(", "sum(", "avg(", "min(", "max("}

func sqlLex(text string) []token {
	return lex(text, lexOpts{backtick: true, dquoteIdent: true, lineComment: []string{"--"}, blockComm: true, word: func(b byte) bool {
		return isIdentByte(b) || b == '.' || b == '$'
	}})
}

func (sqlLang) Validate(text string) []Diagnostic {
	if d := checkSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []Diagnostic{errAt(text, 0, 0, "the statement is empty")}
	}
	toks := sqlLex(text)
	ds := append(badTokens(text, toks), balanced(text, toks)...)
	if len(toks) == 0 {
		return append(ds, errAt(text, 0, 0, "the statement is empty"))
	}
	if first := strings.ToLower(toks[0].text); toks[0].kind != tWord || !sqlReadFirst[first] {
		ds = append(ds, errAt(text, toks[0].off, len(toks[0].text), "only reading statements are allowed (select, with, show, describe, explain), not %q", toks[0].text))
	}
	for i, t := range toks {
		if t.kind == tPunct && t.text == ";" && i != len(toks)-1 {
			ds = append(ds, errAt(text, t.off, 1, "only one statement is allowed"))
		}
		if t.kind == tWord && i > 0 && sqlWriteWords[strings.ToLower(t.text)] {
			if strings.EqualFold(t.text, "replace") && i+1 < len(toks) && toks[i+1].text == "(" {
				continue // the replace() string function
			}
			ds = append(ds, errAt(text, t.off, len(t.text), "%q is not allowed in a read-only query", t.text))
		}
	}
	return ds
}

func (s sqlLang) Normalize(text string) (string, error) {
	if ds := s.Validate(text); HasErrors(ds) {
		return "", &ValidationError{Diagnostics: ds}
	}
	toks := sqlLex(text)
	for len(toks) > 0 && toks[len(toks)-1].text == ";" {
		toks = toks[:len(toks)-1]
	}
	return joinTokens(text, toks), nil
}

func (sqlLang) Explain(text string) Explanation {
	toks := sqlLex(text)
	ex := Explanation{}
	var tables, fns []string
	hasLimit, hasWhere, hasGroup := false, false, false
	for i, t := range toks {
		if t.kind != tWord {
			continue
		}
		low := strings.ToLower(t.text)
		switch low {
		case "from", "join":
			if i+1 < len(toks) && (toks[i+1].kind == tWord || toks[i+1].kind == tQuoted) {
				tables = append(tables, strings.Trim(toks[i+1].text, "`\""))
			}
		case "limit":
			hasLimit = true
		case "where":
			hasWhere = true
		case "group":
			hasGroup = true
		}
		if i+1 < len(toks) && toks[i+1].text == "(" && !sqlReadFirst[low] && low != "in" && low != "and" && low != "or" && low != "from" && low != "join" {
			fns = append(fns, low)
		}
	}
	ex.Sources, ex.Functions = uniqSorted(tables), uniqSorted(fns)
	if len(ex.Sources) > 0 {
		ex.Steps = append(ex.Steps, "read "+strings.Join(ex.Sources, ", "))
	}
	if hasWhere {
		ex.Steps = append(ex.Steps, "filter rows (where)")
	}
	if hasGroup {
		ex.Steps = append(ex.Steps, "group and aggregate")
	}
	if !hasLimit {
		ex.Notes = append(ex.Notes, "no LIMIT: the result is cut at the row limit of the request")
	}
	ex.Summary = "SQL statement"
	if len(ex.Sources) > 0 {
		ex.Summary += " over " + strings.Join(ex.Sources, ", ")
	}
	return ex
}

func (sqlLang) Complete(text string, pos int, cx CompleteContext) []Completion {
	pos = max(0, min(pos, len(text)))
	word, start := wordBefore(text, pos, func(b byte) bool { return isIdentByte(b) || b == '.' })
	before := strings.ToLower(strings.TrimRight(text[:start], " \t\n"))
	var out []Completion
	switch {
	case strings.HasSuffix(before, " from") || strings.HasSuffix(before, " join") || before == "from":
		for _, t := range uniqSorted(cx.Tables) {
			out = append(out, Completion{Label: t, Kind: "table"})
		}
	case before == "":
		for _, k := range []string{"select", "with", "show", "describe", "explain"} {
			out = append(out, Completion{Label: k, Kind: "keyword"})
		}
	default:
		for _, f := range uniqSorted(cx.Fields) {
			out = append(out, Completion{Label: f, Kind: "field"})
		}
		for _, k := range sqlKeywords {
			out = append(out, Completion{Label: k, Kind: "keyword"})
		}
	}
	return filterPrefix(out, word)
}
