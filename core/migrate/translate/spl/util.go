package spl

import (
	"fmt"
	"strconv"
	"strings"
)

func sscanFloat(s string, f *float64, rest *string) (int, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*rest = s
		return 0, fmt.Errorf("not a number")
	}
	*f = v
	return 1, nil
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c == '_' || c == '.' || c == '@' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func quoteStr(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`)
	return "'" + r.Replace(s) + "'"
}

// likePattern converts a Splunk wildcard (*) value into a SQL/PPL LIKE pattern, escaping % and _.
func likePattern(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '*':
			sb.WriteByte('%')
		case '%', '_':
			sb.WriteByte('\\')
			sb.WriteByte(s[i])
		default:
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

func itoa(n int) string { return strconv.Itoa(n) }
