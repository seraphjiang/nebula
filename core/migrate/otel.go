package migrate

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

// NormSeverity maps a source level (text or number) to OTel severity text and number (docs/MIGRATION.md, section 2).
// An unknown level keeps its text (upper case) and number 0.
func NormSeverity(level string) (string, int) {
	l := strings.ToUpper(strings.TrimSpace(level))
	if l == "" {
		return "", 0
	}
	if n, err := strconv.Atoi(l); err == nil {
		if n >= 0 && n <= 7 { // syslog
			switch {
			case n <= 2:
				return "FATAL", 21
			case n == 3:
				return "ERROR", 17
			case n == 4:
				return "WARN", 13
			case n <= 6:
				return "INFO", 9
			default:
				return "DEBUG", 5
			}
		}
		if n >= 1 && n <= 24 { // already an OTel number
			return severityText(n), n
		}
	}
	switch l {
	case "TRACE", "VERBOSE", "FINEST":
		return "TRACE", 1
	case "DEBUG", "FINE", "DBG":
		return "DEBUG", 5
	case "INFO", "INFORMATION", "NOTICE":
		return "INFO", 9
	case "WARN", "WARNING":
		return "WARN", 13
	case "ERROR", "ERR", "SEVERE":
		return "ERROR", 17
	case "CRITICAL", "FATAL", "ALERT", "EMERG", "EMERGENCY", "PANIC":
		return "FATAL", 21
	}
	return l, 0
}

func severityText(n int) string {
	switch {
	case n <= 4:
		return "TRACE"
	case n <= 8:
		return "DEBUG"
	case n <= 12:
		return "INFO"
	case n <= 16:
		return "WARN"
	case n <= 20:
		return "ERROR"
	}
	return "FATAL"
}

// SeverityFromNumber returns the OTel text of a severity number.
func SeverityFromNumber(n int) string {
	if n < 1 || n > 24 {
		return ""
	}
	return severityText(n)
}

func normHex(s string, n int) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "0x")
	s = strings.ReplaceAll(s, "-", "")
	if s == "" || len(s) > n {
		return ""
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ""
		}
	}
	s = strings.Repeat("0", n-len(s)) + s
	if strings.Trim(s, "0") == "" {
		return ""
	}
	return s
}

// NormTraceID returns 32 lower case hex digits, or "" when s is empty, all zero or not hex.
func NormTraceID(s string) string { return normHex(s, 32) }

// NormSpanID returns 16 lower case hex digits, or "" when s is empty, all zero or not hex.
func NormSpanID(s string) string { return normHex(s, 16) }

// NormKind maps span kind spellings (SPAN_KIND_SERVER, Server, 2) to SERVER, CLIENT, PRODUCER, CONSUMER, INTERNAL.
func NormKind(s string) string {
	k := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "SPAN_KIND_"))
	switch k {
	case "SERVER", "CLIENT", "PRODUCER", "CONSUMER", "INTERNAL":
		return k
	case "1":
		return "INTERNAL"
	case "2":
		return "SERVER"
	case "3":
		return "CLIENT"
	case "4":
		return "PRODUCER"
	case "5":
		return "CONSUMER"
	}
	return "INTERNAL"
}

// NormStatus maps status code spellings (STATUS_CODE_ERROR, Ok, 2) to UNSET, OK, ERROR.
func NormStatus(s string) string {
	k := strings.ToUpper(strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "STATUS_CODE_"))
	switch k {
	case "OK", "1":
		return "OK"
	case "ERROR", "2":
		return "ERROR"
	}
	return "UNSET"
}

// Flatten adds the leaves of a decoded JSON value to dst under prefix, joined with dots, values stringified.
func Flatten(dst map[string]string, prefix string, v any) {
	switch x := v.(type) {
	case nil:
	case map[string]any:
		for k, e := range x {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			Flatten(dst, p, e)
		}
	case []any:
		for i, e := range x {
			Flatten(dst, prefix+"."+strconv.Itoa(i), e)
		}
	case string:
		dst[prefix] = x
	case bool:
		dst[prefix] = strconv.FormatBool(x)
	case float64:
		dst[prefix] = strconv.FormatFloat(x, 'f', -1, 64)
	default:
		dst[prefix] = fmt.Sprint(x)
	}
}

// Match reports whether name matches any glob (* and ?). An empty list matches everything.
func Match(globs []string, name string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if ok, _ := path.Match(g, name); ok || g == name {
			return true
		}
	}
	return false
}

// Selected applies Names and Exclude of a selection to a name.
func (s Selection) Selected(name string) bool {
	if !Match(s.Names, name) {
		return false
	}
	for _, g := range s.Exclude {
		if ok, _ := path.Match(g, name); ok || g == name {
			return false
		}
	}
	return true
}

// ParseTime parses an RFC 3339 time (with or without fractional seconds), or "YYYY-MM-DD HH:MM:SS[.fff]" as UTC.
func ParseTime(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999", "2006-01-02T15:04:05.999999999", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("cannot parse time %q", s)
}

// Epoch converts epoch seconds with fraction to a time.
func Epoch(sec float64) time.Time {
	whole := int64(sec)
	return time.Unix(whole, int64((sec-float64(whole))*1e9)).UTC()
}

// Chunk splits [from,to) into windows of at most d. Windows align to multiples of d since the Unix epoch so a
// resumed or repeated job produces the same windows.
func Chunk(from, to time.Time, d time.Duration) []Window {
	if d <= 0 || !from.Before(to) {
		return nil
	}
	var out []Window
	cur := from
	for cur.Before(to) {
		next := cur.Truncate(d).Add(d)
		if next.After(to) {
			next = to
		}
		out = append(out, Window{From: cur, To: next})
		cur = next
	}
	return out
}

// Scrub replaces every non empty secret in msg with ***. Sources and sinks run error text from remote systems and
// the network layer through it before returning it.
func Scrub(msg string, secrets ...string) string {
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return msg
}
