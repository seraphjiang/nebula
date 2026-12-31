package builtin

import (
	"nebula.dev/nebula/core/server/query"
	"strings"
)

// SQL covers the read-only SQL dialects of the datasource types that accept it (ClickHouse, OpenSearch SQL).
// It rejects anything but a single reading statement; connectors enforce the same again on their side.
type sqlLang struct{}

func (sqlLang) ID() string    { return "sql" }
func (sqlLang) Label() string { return "SQL" }

var sqlReadFirst = map[string]bool{"select": true, "with": true, "show": true, "describe": true, "desc": true, "explain": true}

var sqlWriteWords = map[string]bool{"insert": true, "update": true, "delete": true, "drop": true, "alter": true, "create": true,
	"truncate": true, "attach": true, "detach": true, "grant": true, "revoke": true, "rename": true, "optimize": true, "kill": true,
	"system": true, "set": true, "use": true, "replace": true, "merge": true, "call": true, "exec": true, "execute": true, "into": true}

var sqlKeywords = []string{"select", "from", "where", "group by", "order by", "limit", "offset", "having", "join", "left join",
	"inner join", "on", "as", "and", "or", "not", "in", "like", "between", "is null", "is not null", "distinct", "union all",
	"with", "case when", "asc", "desc", "count(", "sum(", "avg(", "min(", "max("}

func sqlLex(text string) []query.Token { return query.Tokens("sql", text) }

func (sqlLang) Validate(text string) []query.Diagnostic {
	if d := query.CheckSize(text); d != nil {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return []query.Diagnostic{query.ErrAt(text, 0, 0, "the statement is empty")}
	}
	toks := sqlLex(text)
	ds := append(query.BadTokens(text, toks), query.Balanced(text, toks)...)
	if len(toks) == 0 {
		return append(ds, query.ErrAt(text, 0, 0, "the statement is empty"))
	}
	if first := strings.ToLower(toks[0].Text); toks[0].Kind != query.TWord || !sqlReadFirst[first] {
		ds = append(ds, query.ErrAt(text, toks[0].Off, len(toks[0].Text), "only reading statements are allowed (select, with, show, describe, explain), not %q", toks[0].Text))
	}
	for i, t := range toks {
		if t.Kind == query.TPunct && t.Text == ";" && i != len(toks)-1 {
			ds = append(ds, query.ErrAt(text, t.Off, 1, "only one statement is allowed"))
		}
		if t.Kind == query.TWord && i > 0 && sqlWriteWords[strings.ToLower(t.Text)] {
			if strings.EqualFold(t.Text, "replace") && i+1 < len(toks) && toks[i+1].Text == "(" {
				continue // the replace() string function
			}
			ds = append(ds, query.ErrAt(text, t.Off, len(t.Text), "%q is not allowed in a read-only query", t.Text))
		}
	}
	return ds
}

func (s sqlLang) Normalize(text string) (string, error) {
	if ds := s.Validate(text); query.HasErrors(ds) {
		return "", &query.ValidationError{Diagnostics: ds}
	}
	toks := sqlLex(text)
	for len(toks) > 0 && toks[len(toks)-1].Text == ";" {
		toks = toks[:len(toks)-1]
	}
	return query.JoinTokens(text, toks), nil
}

func (sqlLang) Explain(text string) query.Explanation {
	toks := sqlLex(text)
	ex := query.Explanation{}
	var tables, fns []string
	hasLimit, hasWhere, hasGroup := false, false, false
	for i, t := range toks {
		if t.Kind != query.TWord {
			continue
		}
		low := strings.ToLower(t.Text)
		switch low {
		case "from", "join":
			if i+1 < len(toks) && (toks[i+1].Kind == query.TWord || toks[i+1].Kind == query.TQuoted) {
				tables = append(tables, strings.Trim(toks[i+1].Text, "`\""))
			}
		case "limit":
			hasLimit = true
		case "where":
			hasWhere = true
		case "group":
			hasGroup = true
		}
		if i+1 < len(toks) && toks[i+1].Text == "(" && !sqlReadFirst[low] && low != "in" && low != "and" && low != "or" && low != "from" && low != "join" {
			fns = append(fns, low)
		}
	}
	ex.Sources, ex.Functions = query.UniqSorted(tables), query.UniqSorted(fns)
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

func (sqlLang) Complete(text string, pos int, cx query.CompleteContext) []query.Completion {
	pos = max(0, min(pos, len(text)))
	word, start := query.WordBefore(text, pos, func(b byte) bool { return query.IsIdentByte(b) || b == '.' })
	before := strings.ToLower(strings.TrimRight(text[:start], " \t\n"))
	var out []query.Completion
	switch {
	case strings.HasSuffix(before, " from") || strings.HasSuffix(before, " join") || before == "from":
		for _, t := range query.UniqSorted(cx.Tables) {
			out = append(out, query.Completion{Label: t, Kind: "table"})
		}
	case before == "":
		for _, k := range []string{"select", "with", "show", "describe", "explain"} {
			out = append(out, query.Completion{Label: k, Kind: "keyword"})
		}
	default:
		for _, f := range query.UniqSorted(cx.Fields) {
			out = append(out, query.Completion{Label: f, Kind: "field"})
		}
		for _, k := range sqlKeywords {
			out = append(out, query.Completion{Label: k, Kind: "keyword"})
		}
	}
	return query.FilterPrefix(out, word)
}
