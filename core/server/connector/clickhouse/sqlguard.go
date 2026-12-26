package clickhouse

import (
	"regexp"
	"strings"
)

// allowedLead are the statement kinds a read-only connector may send.
var allowedLead = map[string]bool{"SELECT": true, "WITH": true, "SHOW": true, "DESCRIBE": true, "DESC": true, "EXPLAIN": true}

var (
	reFormat  = regexp.MustCompile(`(?i)\bFORMAT\s+[A-Za-z]`)
	reOutfile = regexp.MustCompile(`(?i)\bINTO\s+OUTFILE\b`)
	reLead    = regexp.MustCompile(`^[A-Za-z]+`)
	reWith    = regexp.MustCompile(`(?i)\b(INSERT|ALTER|DROP|CREATE|ATTACH|DETACH|RENAME|TRUNCATE|OPTIMIZE|SYSTEM|KILL|GRANT|REVOKE)\b`)
)

// blank returns sql with comments removed and string/identifier literal contents replaced by spaces,
// so keyword and semicolon checks cannot be fooled by quoting. ok is false for unterminated quotes/comments.
func blank(sql string) (out string, ok bool) {
	var b strings.Builder
	n := len(sql)
	for i := 0; i < n; {
		c := sql[i]
		switch {
		case c == '-' && i+1 < n && sql[i+1] == '-', c == '#':
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < n && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return "", false
			}
			i += end + 4
			b.WriteByte(' ')
		case c == '\'' || c == '"' || c == '`':
			q := c
			b.WriteByte(q)
			i++
			closed := false
			for i < n {
				if sql[i] == '\\' && q != '`' && i+1 < n {
					i += 2
					b.WriteString("  ")
					continue
				}
				if sql[i] == q {
					if i+1 < n && sql[i+1] == q { // doubled quote escape
						i += 2
						b.WriteString("  ")
						continue
					}
					closed = true
					i++
					break
				}
				b.WriteByte(' ')
				i++
			}
			if !closed {
				return "", false
			}
			b.WriteByte(q)
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), true
}

// validateReadOnly checks that sql is exactly one read-only statement and returns it without a trailing
// semicolon. The server-side readonly=1 setting is the real enforcement; this gives early, clear errors.
func validateReadOnly(sql string) (string, error) {
	clean, ok := blank(sql)
	if !ok {
		return "", errString("unterminated quote or comment")
	}
	t := strings.TrimSpace(clean)
	t = strings.TrimRight(t, "; \t\r\n")
	if t == "" {
		return "", errString("empty statement")
	}
	if strings.Contains(t, ";") {
		return "", errString("multiple statements are not allowed")
	}
	// Strip leading parentheses: "(SELECT 1) UNION ALL ..."
	lead := strings.TrimLeft(t, "( \t\r\n")
	kw := strings.ToUpper(reLead.FindString(lead))
	if !allowedLead[kw] {
		return "", errString("only SELECT, WITH, SHOW, DESCRIBE and EXPLAIN statements are allowed")
	}
	if kw == "WITH" && reWith.MatchString(t) {
		return "", errString("WITH may only precede a SELECT")
	}
	if reOutfile.MatchString(t) {
		return "", errString("INTO OUTFILE is not allowed")
	}
	if reFormat.MatchString(t) {
		return "", errString("remove the FORMAT clause; the connector chooses the output format")
	}
	// Remove trailing ';' and whitespace from the original while keeping comments intact.
	orig := strings.TrimRight(sql, "; \t\r\n")
	return orig, nil
}

type errString string

func (e errString) Error() string { return string(e) }
