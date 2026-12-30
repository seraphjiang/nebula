package query

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/apierr"
)

// Variables (M8.10). A dashboard names `$name` or `${name}` in query text and sends the values apart from the text in
// Request.Vars. The router binds them here, per language, so a value is always data and never query syntax:
//
//   - ClickHouse SQL: the reference becomes a typed placeholder, {nbl_v_name:String} (or Array(String) for a multi
//     value variable), and the value travels in params. The database parses it as a value of that type.
//   - PPL, PromQL, OpenSearch SQL (no parameter protocol): the value is rendered as one string literal of the language
//     with every quote, backslash and line break escaped; inside an existing literal only the escaped content is
//     inserted. A control character is refused. The bound text is lexed again and must keep each value inside exactly
//     one literal, otherwise the query is refused (defense in depth, not the primary guard).
//
// A reference to a name that is not in Vars stays as written (`$__rate_interval`, `$1`). A reference inside a comment,
// a quoted identifier or a ClickHouse string literal that holds more than the reference is refused: there is no safe way
// to bind it.

// VarValue is one variable: a single value or the selected values of a multi value variable.
type VarValue struct {
	Values []string
	Multi  bool
}

// ParseVars reads the JSON form of Request.Vars: a string, or an array of strings.
func ParseVars(in map[string]any) (map[string]VarValue, error) {
	out := make(map[string]VarValue, len(in))
	for k, v := range in {
		if !varName.MatchString(k) {
			return nil, fmt.Errorf("variable name %q must be a letter or underscore followed by letters, digits or underscores", k)
		}
		switch x := v.(type) {
		case string:
			out[k] = VarValue{Values: []string{x}}
		case []string:
			out[k] = VarValue{Values: x, Multi: true}
		case []any:
			vs := make([]string, 0, len(x))
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("variable %s: every value must be a string", k)
				}
				vs = append(vs, s)
			}
			out[k] = VarValue{Values: vs, Multi: true}
		default:
			return nil, fmt.Errorf("variable %s must be a string or an array of strings", k)
		}
		if len(out[k].Values) > 200 {
			return nil, fmt.Errorf("variable %s has more than 200 values", k)
		}
		for _, s := range out[k].Values {
			if len(s) > 4096 {
				return nil, fmt.Errorf("variable %s has a value longer than 4096 bytes", k)
			}
		}
	}
	return out, nil
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

type varStyle struct {
	lineComments []string
	blockComment bool
	dquoteIdent  bool // "x" is an identifier (SQL), else a string
	bind         bool // ClickHouse placeholders
	sqlQuote     bool // double the quote and the backslash instead of backslash escapes
	bare         byte // quote used for a reference outside any literal
}

func styleOf(lang, dsType string) (varStyle, bool) {
	switch lang {
	case "ppl":
		return varStyle{bare: '"'}, true
	case "promql":
		return varStyle{lineComments: []string{"#"}, bare: '"'}, true
	case "sql":
		return varStyle{lineComments: []string{"--"}, blockComment: true, dquoteIdent: true, bind: dsType == "clickhouse", sqlQuote: true, bare: '\''}, true
	}
	return varStyle{}, false
}

func badVal(name string) error {
	return fmt.Errorf("variable %s holds a control character that cannot be put in a query", name)
}

// escapeLit escapes v for the inside of a literal delimited by q.
func escapeLit(name, v string, q byte, st varStyle) (string, error) {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case c == q:
			if st.sqlQuote {
				b.WriteByte(q)
				b.WriteByte(q)
			} else {
				b.WriteByte('\\')
				b.WriteByte(q)
			}
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20 || c == 0x7f:
			return "", badVal(name)
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

type span struct {
	from, to int // in the output
	inLit    bool
	multi    bool
}

// BindVars substitutes the variables in text for the language and datasource type. It returns the bound text and the
// extra parameters (ClickHouse only) to merge into the request's params.
func BindVars(lang, dsType, text string, vars map[string]VarValue) (string, map[string]any, error) {
	st, ok := styleOf(lang, dsType)
	if !ok {
		return "", nil, fmt.Errorf("variables are not supported for %s", lang)
	}
	var out strings.Builder
	var spans []span
	params := map[string]any{}
	used := map[string]bool{}
	i := 0
	var lit byte // open literal delimiter
	litStart := 0
	// ref reads $name or ${name} at i; returns name, length.
	ref := func(i int) (string, int) {
		if text[i] != '$' || i+1 >= len(text) {
			return "", 0
		}
		if text[i+1] == '{' {
			j := strings.IndexByte(text[i+2:], '}')
			if j < 0 || !varName.MatchString(text[i+2:i+2+j]) {
				return "", 0
			}
			return text[i+2 : i+2+j], j + 3
		}
		j := i + 1
		for j < len(text) && (text[j] == '_' || (text[j] >= 'a' && text[j] <= 'z') || (text[j] >= 'A' && text[j] <= 'Z') || (text[j] >= '0' && text[j] <= '9')) {
			j++
		}
		if j == i+1 || !varName.MatchString(text[i+1:j]) {
			return "", 0
		}
		return text[i+1 : j], j - i
	}
	for i < len(text) {
		c := text[i]
		if lit != 0 {
			switch {
			case c == '\\':
				out.WriteString(text[i:min(i+2, len(text))])
				i += 2
				continue
			case c == lit:
				if i+1 < len(text) && text[i+1] == lit {
					out.WriteString(text[i : i+2])
					i += 2
					continue
				}
				lit = 0
				out.WriteByte(c)
				i++
				continue
			case c == '$':
				name, n := ref(i)
				if n > 0 {
					if v, ok := vars[name]; ok {
						// ClickHouse: a literal that is exactly the reference becomes the placeholder; anything else cannot be bound.
						if st.bind {
							if i == litStart+1 && i+n < len(text) && text[i+n] == lit && lit == '\'' {
								// rewrite the output: drop the opening quote already written
								s := out.String()
								out.Reset()
								out.WriteString(s[:len(s)-1])
								ph, err := placeholder(name, v, params)
								if err != nil {
									return "", nil, err
								}
								out.WriteString(ph)
								used[name] = true
								i += n + 1
								lit = 0
								continue
							}
							return "", nil, fmt.Errorf("variable %s is inside a quoted string with other text; write %s as a value on its own (without quotes) so the database binds it", name, "$"+name)
						}
						if v.Multi {
							return "", nil, fmt.Errorf("variable %s selects several values and is inside a quoted string; use it outside quotes", name)
						}
						e, err := escapeLit(name, first(v), lit, st)
						if err != nil {
							return "", nil, err
						}
						s := out.Len()
						out.WriteString(e)
						spans = append(spans, span{s, out.Len(), true, false})
						used[name] = true
						i += n
						continue
					}
				}
			}
			out.WriteByte(c)
			i++
			continue
		}
		// outside literals
		matched := false
		for _, lc := range st.lineComments {
			if strings.HasPrefix(text[i:], lc) {
				j := strings.IndexByte(text[i:], '\n')
				end := len(text)
				if j >= 0 {
					end = i + j
				}
				if err := noRefs(text[i:end], vars, ref0); err != nil {
					return "", nil, err
				}
				out.WriteString(text[i:end])
				i = end
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if st.blockComment && strings.HasPrefix(text[i:], "/*") {
			j := strings.Index(text[i+2:], "*/")
			end := len(text)
			if j >= 0 {
				end = i + 2 + j + 2
			}
			if err := noRefs(text[i:end], vars, ref0); err != nil {
				return "", nil, err
			}
			out.WriteString(text[i:end])
			i = end
			continue
		}
		switch {
		case c == '`' || (c == '"' && st.dquoteIdent):
			j := i + 1
			for j < len(text) && text[j] != c {
				if text[j] == '\\' && c != '`' {
					j++
				}
				j++
			}
			end := min(j+1, len(text))
			if err := noRefs(text[i:end], vars, ref0); err != nil {
				return "", nil, err
			}
			out.WriteString(text[i:end])
			i = end
		case c == '\'' || c == '"':
			lit, litStart = c, i
			out.WriteByte(c)
			i++
		case c == '$':
			name, n := ref(i)
			v, known := vars[name]
			if n == 0 || !known {
				out.WriteByte(c)
				i++
				continue
			}
			used[name] = true
			s := out.Len()
			if st.bind {
				ph, err := placeholder(name, v, params)
				if err != nil {
					return "", nil, err
				}
				out.WriteString(ph)
			} else {
				if len(v.Values) == 0 {
					return "", nil, fmt.Errorf("variable %s has no value selected", name)
				}
				for k, one := range v.Values {
					e, err := escapeLit(name, one, st.bare, st)
					if err != nil {
						return "", nil, err
					}
					if k > 0 {
						out.WriteString(", ")
					}
					out.WriteByte(st.bare)
					out.WriteString(e)
					out.WriteByte(st.bare)
				}
			}
			spans = append(spans, span{s, out.Len(), false, v.Multi})
			i += n
		default:
			out.WriteByte(c)
			i++
		}
	}
	bound := out.String()
	if !st.bind {
		if err := checkBound(lang, bound, spans); err != nil {
			return "", nil, err
		}
	}
	return bound, params, nil
}

func first(v VarValue) string {
	if len(v.Values) == 0 {
		return ""
	}
	return v.Values[0]
}

func ref0(string) {}

// noRefs refuses a known variable reference in a place where it cannot be bound (a comment or a quoted identifier).
func noRefs(seg string, vars map[string]VarValue, _ func(string)) error {
	for i := 0; i < len(seg); i++ {
		if seg[i] != '$' {
			continue
		}
		rest := seg[i+1:]
		rest = strings.TrimPrefix(rest, "{")
		j := 0
		for j < len(rest) && (rest[j] == '_' || (rest[j] >= 'a' && rest[j] <= 'z') || (rest[j] >= 'A' && rest[j] <= 'Z') || (rest[j] >= '0' && rest[j] <= '9')) {
			j++
		}
		if _, ok := vars[rest[:j]]; ok && j > 0 {
			return fmt.Errorf("variable %s is used inside a comment or a quoted name, where it cannot be bound", rest[:j])
		}
	}
	return nil
}

func placeholder(name string, v VarValue, params map[string]any) (string, error) {
	pn := "nbl_v_" + name
	if !v.Multi {
		for _, c := range first(v) {
			if c < 0x20 && c != '\n' && c != '\t' && c != '\r' || c == 0x7f {
				return "", badVal(name)
			}
		}
		params[pn] = first(v)
		return "{" + pn + ":String}", nil
	}
	if len(v.Values) == 0 {
		return "", fmt.Errorf("variable %s has no value selected", name)
	}
	var b strings.Builder
	b.WriteByte('[')
	for k, s := range v.Values {
		if k > 0 {
			b.WriteByte(',')
		}
		e, err := escapeLit(name, s, '\'', varStyle{})
		if err != nil {
			return "", err
		}
		b.WriteString("'" + e + "'")
	}
	b.WriteByte(']')
	params[pn] = b.String()
	return "{" + pn + ":Array(String)}", nil
}

// checkBound lexes the bound text again: every substituted value must sit inside one literal token (a single value outside
// literals is exactly one literal token; several are literal tokens separated by commas; inside a literal the span
// stays within the literal).
func checkBound(lang, text string, spans []span) error {
	var toks []token
	switch lang {
	case "ppl":
		toks = pplLex(text)
	case "promql":
		toks = promLex(text)
	default:
		toks = sqlLex(text)
	}
	for _, t := range toks {
		if t.kind == tBad {
			return fmt.Errorf("a variable value would leave a string open; refused")
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	for _, sp := range spans {
		ok := false
		for _, t := range toks {
			end := t.off + len(t.text)
			if t.kind != tStr {
				continue
			}
			if sp.inLit && t.off < sp.from && sp.to < end {
				ok = true
			}
			if !sp.inLit && !sp.multi && t.off == sp.from && end == sp.to {
				ok = true
			}
		}
		if sp.multi && !sp.inLit {
			ok = true
			for _, t := range toks {
				end := t.off + len(t.text)
				if t.off >= sp.to || end <= sp.from {
					continue
				}
				if t.off < sp.from || end > sp.to || !(t.kind == tStr || (t.kind == tPunct && t.text == ",")) {
					ok = false
				}
			}
		}
		if !ok {
			return fmt.Errorf("a variable value would change the structure of the query; refused")
		}
	}
	return nil
}

// varsError wraps a binding problem as a validation error.
func varsError(err error) error {
	return apierr.Validation(err.Error(), "Variable values are data: they are put into the query as quoted values. Keep a variable out of comments and quoted names.", apierr.Detail{Path: "vars", Issue: err.Error()})
}
