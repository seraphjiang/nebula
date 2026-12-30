// Package textsafe cleans text that came from a remote system or a person before it is shown or handed to a model (M8.11, R133-04).
package textsafe

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Clean returns s as valid UTF-8 without anything that can hide or reorder text: control characters (Cc) and line and paragraph separators
// (Zl, Zp, which include U+2028 and U+2029) become a space, and format characters (Cf: bidi overrides and isolates, zero width characters, the byte
// order mark, soft hyphen) are dropped. The result is at most max bytes (then "..." follows); max <= 0 means no cap.
func Clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.IsControl(r), unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
			return ' '
		}
		return r
	}, s)
	if max > 0 && len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "..."
	}
	return s
}
