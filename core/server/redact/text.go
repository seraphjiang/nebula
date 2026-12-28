package redact

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---- text hygiene (log injection, S-070) ----

var reANSI = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)?|[@-Z\\\\-_])")

// Hygiene makes s safe to put into one line of a structured log or into a viewer: ANSI escape sequences, bidirectional
// overrides, zero width and other format characters are removed, invalid UTF-8 and other control characters are escaped
// (\n, \r, \t, \xNN, \uNNNN) so a value can never start a new line or hide content. Idempotent for its output apart from
// the backslashes it adds. It does not cap the length (see Truncate).
func Hygiene(s string) string {
	if s == "" {
		return s
	}
	clean := true
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c >= 0x7f {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	s = reANSI.ReplaceAllString(s, "")
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			b.WriteString(`\x`)
			b.WriteString(hex2(s[i]))
			i++
			continue
		}
		i += n
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			b.WriteString(`\x`)
			b.WriteString(hex2(byte(r)))
		case r == 0x85 || r == 0x2028 || r == 0x2029: // other line separators
			b.WriteString(`\u`)
			b.WriteString(hex4(r))
		case unicode.Is(unicode.Cf, r) || r == 0xFEFF || (r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) || (r >= 0x2060 && r <= 0x2069):
			// zero width, bidi override and isolate characters: removed
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r):
			b.WriteString(`\u`)
			b.WriteString(hex4(r))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hex2(c byte) string { const h = "0123456789abcdef"; return string([]byte{h[c>>4], h[c&15]}) }
func hex4(r rune) string {
	const h = "0123456789abcdef"
	return string([]byte{h[(r>>12)&15], h[(r>>8)&15], h[(r>>4)&15], h[r&15]})
}

// Truncate cuts s to at most max bytes on a rune boundary and marks the cut.
func Truncate(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…[truncated]"
}

// fold maps look alike characters to ASCII for scanning only (full width forms, a few Cyrillic and Greek letters). The result
// has the same number of runes; foldable reports whether anything changed.
func fold(s string) (string, bool) {
	changed := false
	out := strings.Map(func(r rune) rune {
		var m rune
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			m = r - 0xFEE0
		case r == 0x3000:
			m = ' '
		default:
			m = confusable[r]
		}
		if m != 0 {
			changed = true
			return m
		}
		return r
	}, s)
	return out, changed
}

var confusable = map[rune]rune{
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'у': 'y', 'х': 'x', 'і': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd', 'һ': 'h', 'ԛ': 'q', 'ԝ': 'w',
	'А': 'A', 'В': 'B', 'Е': 'E', 'К': 'K', 'М': 'M', 'Н': 'H', 'О': 'O', 'Р': 'P', 'С': 'C', 'Т': 'T', 'Х': 'X', 'І': 'I', 'Ѕ': 'S', 'Ј': 'J',
	'α': 'a', 'ο': 'o', 'ρ': 'p', 'ν': 'v', 'Α': 'A', 'Β': 'B', 'Ε': 'E', 'Ζ': 'Z', 'Η': 'H', 'Ι': 'I', 'Κ': 'K', 'Μ': 'M', 'Ν': 'N', 'Ο': 'O', 'Ρ': 'P', 'Τ': 'T', 'Υ': 'Y', 'Χ': 'X',
	'ⅼ': 'l', 'ⅰ': 'i', '０': '0',
}
