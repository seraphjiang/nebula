package textsafe

import (
	"strings"
	"testing"
	"unicode"
)

// R133-04: control, bidi, zero width, separator and format characters do not survive; plain text and ordinary Unicode do.
func TestCleanStripsWhatCanHideOrReorderText(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                                 "plain",
		"caf\u00e9 \u65e5\u672c":                "caf\u00e9 \u65e5\u672c",
		"a\x1b[2Jb":                             "a [2Jb",
		"a\nb\tc\x00d":                          "a b c d",
		"gpj.\u202etxt":                         "gpj.txt",       // right to left override
		"a\u202d\u202c\u2066\u2069b":            "ab",            // other overrides and isolates
		"zero\u200bwidth\u200d\u200c\ufeffjoin": "zerowidthjoin", // a joiner between two joiners or next to a format character has no letters to join
		"line\u2028sep\u2029para":               "line sep para",
		"soft\u00adhyphen":                      "softhyphen",
		"bad\xffutf":                            "bad\uFFFDutf",
	} {
		if got := Clean(in, 0); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	long := Clean(strings.Repeat("\u00e9", 400), 100)
	if len(long) > 103 || !strings.HasSuffix(long, "...") {
		t.Errorf("cap: %d bytes", len(long))
	}
	for _, r := range Clean("x\u202e\u2028\u200by", 0) {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) {
			t.Errorf("%U survived", r)
		}
	}
}

// R134-01: the joiners that writing needs stay; the characters that hide or reorder text still go.
func TestCleanKeepsJoinersInsideWords(t *testing.T) {
	for _, keep := range []string{
		"\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645",                                                                                     // Persian: می‌خواهم (ZWNJ between letters)
		"\u0915\u094d\u200d\u0937",                                                                                                             // Indic conjunct: क्‍ष (virama, ZWJ, letter)
		"\U0001F468\u200d\U0001F469\u200d\U0001F467",                                                                                           // family emoji (man ZWJ woman ZWJ girl)
		"\U0001F3F3\ufe0f\u200d\U0001F308",                                                                                                     // rainbow flag (variation selector, ZWJ, rainbow)
		"\u2764\ufe0f\u200d\U0001F525",                                                                                                         // heart on fire
		"\u65e5\u672c\u8a9e\u306e\u30c6\u30fc\u30d6\u30eb", "\ud55c\uad6d\uc5b4", "caf\u00e9 na\u00efve \u00dcn\u00ef e\u0301", "\u0644\u0627", // CJK, Hangul, accents, combining acute, Arabic
	} {
		if got := Clean(keep, 600); got != keep {
			t.Errorf("Clean(%q) = %q, want it unchanged", keep, got)
		}
	}
	for in, want := range map[string]string{
		"a\u200d":                      "a",   // a joiner at the end joins nothing
		"\u200dabc":                    "abc", // or at the start
		"a \u200d b":                   "a  b",
		"1\u200c2":                     "12",
		"ab\u202ecd\u202a\u202b\u202c": "abcd", // bidi overrides and embeddings
		"ab\u200e\u200f\u061c\u2066\u2067\u2068\u2069cd": "abcd", // marks and isolates
		"ab\U000E0041\U000E0042\U000E007Fcd":             "abcd", // tag characters (a hidden message in tags)
		"a\u2061\u2062\u2063\u2064b":                     "ab",   // invisible operators
		"x\u2028y\u2029z\x00w":                           "x y z w",
	} {
		if got := Clean(in, 600); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Clean("\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645", 600); len([]rune(got)) != 8 {
		t.Errorf("the Persian word lost a character: %d", len([]rune(got)))
	}
}
