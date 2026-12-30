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
		"gpj.\u202etxt":                         "gpj.txt", // right to left override
		"a\u202d\u202c\u2066\u2069b":            "ab",      // other overrides and isolates
		"zero\u200bwidth\u200d\u200c\ufeffjoin": "zerowidthjoin",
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
