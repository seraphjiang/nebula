package translate

import (
	"regexp"
	"strings"
)

var simpleIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// PPLIdent quotes a field name for PPL when it needs it.
func PPLIdent(name string) string {
	if simpleIdent.MatchString(name) {
		return name
	}
	return "`" + strings.ReplaceAll(name, "`", "") + "`"
}

// PPLString writes a PPL string literal.
func PPLString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`).Replace(s) + "'"
}

// LikePattern converts a wildcard pattern (* and ?) to a LIKE pattern, escaping % and _.
func LikePattern(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '*':
			sb.WriteByte('%')
		case '?':
			sb.WriteByte('_')
		case '%', '_':
			sb.WriteByte('\\')
			sb.WriteByte(s[i])
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// SafeSource reports whether name is acceptable as an index list in `source=`.
var SafeSource = regexp.MustCompile(`^[A-Za-z0-9_.*:,-]+$`)

// DateMath renders an Elasticsearch/OpenSearch date math expression (now, now-15m, now-1d/d) as a PPL
// timestamp expression. approx is true when rounding (/d) was ignored.
func DateMath(s string) (expr string, approx bool, ok bool) {
	if !strings.HasPrefix(s, "now") {
		return "", false, false
	}
	rest := s[3:]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
		approx = true
	}
	if rest == "" {
		return "now()", approx, true
	}
	units := map[byte]string{'s': "second", 'm': "minute", 'h': "hour", 'H': "hour", 'd': "day", 'w': "week", 'M': "month", 'y': "year"}
	if len(rest) < 3 || (rest[0] != '-' && rest[0] != '+') {
		return "", false, false
	}
	u, ok2 := units[rest[len(rest)-1]]
	n := rest[1 : len(rest)-1]
	if !ok2 || n == "" || strings.Trim(n, "0123456789") != "" {
		return "", false, false
	}
	fn := "date_sub"
	if rest[0] == '+' {
		fn = "date_add"
	}
	return fn + "(now(), interval " + n + " " + u + ")", approx, true
}
