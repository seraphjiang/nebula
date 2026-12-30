package clickhouse

import (
	"fmt"
	"strings"
)

// placeholderTypes lists the {name:Type} placeholders of a statement: only those outside string literals, quoted identifiers and comments count, because
// only those are read by the database as parameters (R133-03). A name used with two different types is refused: the database binds one parameter text
// to both, and which escaping applies would depend on which use was looked at. The type is returned without spaces.
func placeholderTypes(stmt string) (map[string]string, error) {
	out := map[string]string{}
	n := len(stmt)
	for i := 0; i < n; {
		c := stmt[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			i = skipQuoted(stmt, i)
		case c == '-' && i+1 < n && stmt[i+1] == '-', c == '#':
			for i < n && stmt[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < n && stmt[i+1] == '*':
			if k := strings.Index(stmt[i+2:], "*/"); k >= 0 {
				i += k + 4
			} else {
				i = n
			}
		case c == '{':
			name, typ, end, ok := readPlaceholder(stmt, i)
			if !ok {
				i++
				continue
			}
			if prev, dup := out[name]; dup && prev != typ {
				return nil, fmt.Errorf("parameter %q is used with two different types (%s and %s)", name, prev, typ)
			}
			out[name] = typ
			i = end
		default:
			i++
		}
	}
	return out, nil
}

// skipQuoted returns the index after the quoted run that starts at i (backslash escapes and doubled quotes both continue the run).
func skipQuoted(s string, i int) int {
	q := s[i]
	for i++; i < len(s); i++ {
		switch {
		case s[i] == '\\' && q != '`':
			i++
		case s[i] == q:
			if i+1 < len(s) && s[i+1] == q {
				i++
				continue
			}
			return i + 1
		}
	}
	return len(s)
}

// readPlaceholder reads {name:Type} at i. Type may hold parentheses and quoted names (Enum8('a' = 1)); it ends at the closing brace.
func readPlaceholder(s string, i int) (name, typ string, end int, ok bool) {
	j := i + 1
	for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || j > i+1 && s[j] >= '0' && s[j] <= '9') {
		j++
	}
	if j == i+1 || j >= len(s) || s[j] != ':' {
		return "", "", 0, false
	}
	name = s[i+1 : j]
	depth := 0
	var b strings.Builder
	for k := j + 1; k < len(s); k++ {
		switch c := s[k]; {
		case c == '\'' || c == '"' || c == '`':
			e := skipQuoted(s, k)
			b.WriteString(s[k:e])
			k = e - 1
		case c == '(':
			depth++
			b.WriteByte(c)
		case c == ')':
			depth--
			b.WriteByte(c)
		case c == '}' && depth <= 0:
			if b.Len() == 0 {
				return "", "", 0, false
			}
			return name, b.String(), k + 1, true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
		default:
			b.WriteByte(c)
		}
	}
	return "", "", 0, false
}
