package translate

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var simpleIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// PPLIdent quotes a field name for PPL when it needs it.
func PPLIdent(name string) string {
	if simpleIdent.MatchString(name) {
		return name
	}
	return "`" + strings.NewReplacer("`", "", `\`, "").Replace(name) + "`"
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

// Quote styles for QuoteString.
const (
	QuotePPL        = "ppl"            // OpenSearch PPL
	QuoteOpenSearch = "opensearch-sql" // OpenSearch SQL
	QuoteClickHouse = "clickhouse"
)

// ErrUnquotable is returned when a value cannot be written as a string literal safely.
var ErrUnquotable = errors.New("value cannot be written as a string literal")

// QuoteString writes s as a single quoted string literal for the target. The rules are those of the engines:
//
//   - OpenSearch PPL and SQL: a quote is doubled (”); a backslash is an ordinary character, but a backslash
//     before a quote is consumed together with it by the lexer, so a value with a backslash directly before a
//     quote (or at its end) cannot be written safely and is refused.
//   - ClickHouse: backslash and quote are escaped with a backslash; \n \r \t use their escapes.
//
// Control characters (including NUL and newlines on OpenSearch) are refused instead of escaped.
func QuoteString(style, s string) (string, error) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 && !(style == QuoteClickHouse && (c == '\n' || c == '\r' || c == '\t')) && c != '\t' || c == 0x7f {
			return "", fmt.Errorf("%w: it contains the control character 0x%02x", ErrUnquotable, c)
		}
	}
	if style == QuoteClickHouse {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s) + "'", nil
	}
	body := strings.ReplaceAll(s, `'`, `''`)
	if strings.Contains(body+"'", `\'`) {
		return "", fmt.Errorf("%w: a backslash directly before a quote is ambiguous on this target", ErrUnquotable)
	}
	return "'" + body + "'", nil
}
