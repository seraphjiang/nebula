// Package textsafe cleans text that came from a remote system or a person before it is shown or handed to a model (M8.11, R133-04, R134-01).
package textsafe

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxErrorText bounds the message, hint and details of an error that reaches a tool result.
const MaxErrorText = 600

// Clean returns s as valid UTF-8 without anything that can hide or reorder text: control characters (Cc) and line and paragraph separators
// (Zl, Zp, which include U+2028 and U+2029) become a space, and format characters (Cf) are dropped: bidi overrides, embeddings and isolates, the
// left to right and right to left marks, the Arabic letter mark, zero width space, word joiner, invisible operators, the byte order mark, soft
// hyphen and the tag characters. Two format characters stay because writing needs them: the zero width non joiner (U+200C) and the zero width joiner
// (U+200D), but only inside a word or a sequence, that is between two letters, marks or symbols (Persian "می‌خواهم", Indic conjuncts, emoji
// sequences). A joiner at the start or end of the text or next to a space, digit, punctuation or another joiner is dropped. Variation selectors are
// marks, not format characters, and stay. The result is at most max bytes (then "..." follows); max <= 0 means no cap.
func Clean(s string, max int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s))
	for i, r := range rs {
		switch {
		case r == 0x200C || r == 0x200D:
			if i > 0 && i+1 < len(rs) && joinable(rs[i-1]) && joinable(rs[i+1]) {
				b.WriteRune(r)
			}
		case unicode.Is(unicode.Cf, r):
		case unicode.IsControl(r), unicode.Is(unicode.Zl, r), unicode.Is(unicode.Zp, r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	s = b.String()
	if max > 0 && len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "..."
	}
	return s
}

// joinable reports whether a joiner may sit next to r: a letter, a mark or a symbol (emoji are symbols).
func joinable(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsSymbol(r)
}
