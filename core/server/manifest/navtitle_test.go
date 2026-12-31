package manifest

import "testing"

// R168-04: the titles the review walked around the denylist with are all refused, and honest titles are not.
func TestFramePageTitlesCannotPassForFirstPartyNames(t *testing.T) {
	bad := map[string]string{
		"Cyrillic S":                  "\u0405ettings",
		"Cyrillic i":                  "Sett\u0456ngs",
		"fullwidth":                   "\uff33ettings",
		"all Cyrillic look-alikes":    "\u0405\u0435tt\u0456ng\u0455", // Ѕеttіngѕ would be mixed; this one is mixed too
		"all Cyrillic Home":           "\u041d\u043e\u043c\u0435",     // Номе
		"all Greek capitals Home":     "\u0397\u039f\u039c\u0395",
		"all Cyrillic Access":         "\u0410\u0441\u0441\u0435\u0455\u0455",
		"trailing dot":                "Settings.",
		"trailing bang":               "Settings!",
		"zero width inside":           "Sett\u200bings",
		"zero width after":            "Settings\u200b",
		"inner space":                 "Se ttings",
		"combining mark":              "Settings\u0301",
		"right to left override":      "\u202eSettings",
		"newline":                     "Set\ntings",
		"only a zero width space":     "\u200b",
		"blank":                       "   ",
		"leading space":               " Mine",
		"doubled space":               "My  page",
		"digits for letters":          "S3ttings",
		"zero for o":                  "H0me",
		"tab":                         "Sign\tin",
		"no break space":              "Sign\u00a0in",
		"a symbol":                    "Mine \u2605",
		"an emoji":                    "Mine \U0001F600",
		"angle bracket":               "<b>Mine</b>",
		"a slash":                     "Mine/Yours",
		"colon":                       "Mine: now",
		"arabic indic digit":          "Mine \u0661",
		"a first-party name in lower": "settings",
		"with hyphens":                "Sign-in",
		"with dots":                   "S.e.t.t.i.n.g.s",
		"a control character":         "Mine\x01",
		"a private use character":     "Mine\ue000",
		"41 characters":               "abcdefghijklmnopqrstuvwxyzabcdefghijklmno",
	}
	for name, title := range bad {
		if ValidFrameTitle(title) == nil && !ReservedNavTitle(title) && titleSkeleton(title) != "" {
			t.Errorf("%s (%q) must be refused", name, title)
		}
	}
	// every refusal also holds through Parse
	for name, title := range bad {
		raw := mkPage(webFrame, `{"nav":[{"id":"p","title":`+jsonStr(title)+`,"route":"/pages/acme.page"}]}`, "")
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s (%q): install must refuse", name, title)
		}
	}
	for _, ok := range []string{"My board", "Sales (EU)", "Q3 report", "R&D", "Jean-Luc's list", "v2.1 notes", "Caf\u00e9 menu", "\u6211\u7684\u770b\u677f", "\u0414\u0430\u0448\u0431\u043e\u0440\u0434", "\u03a0\u03af\u03bd\u03b1\u03ba\u03b1\u03c2", "\u30c0\u30c3\u30b7\u30e5\u30dc\u30fc\u30c9", "Metrics board"} {
		if err := ValidFrameTitle(ok); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
		if ReservedNavTitle(ok) {
			t.Errorf("%q is not a first-party name", ok)
		}
	}
}

// the allowlist itself, not only the skeleton: each of these is refused by ValidFrameTitle although none is a first-party name
func TestFrameTitleAllowlistRefusesLookAlikesThatAreNotReserved(t *testing.T) {
	for name, title := range map[string]string{
		"fullwidth letters":                 "\uff2d\uff59 board",
		"a Cyrillic letter in a Latin word": "M\u0456ne",
		"a Greek letter in a Latin word":    "Mi\u03bfne",
		"combining acute":                   "Cafe\u0301",
		"combining on Cyrillic":             "\u043c\u0438\u0301",
		"zero width joiner":                 "My\u200dboard",
		"bidi isolate":                      "My \u2066board",
		"line separator":                    "My\u2028board",
		"a unicode digit":                   "Mine \u0e51",
	} {
		if err := ValidFrameTitle(title); err == nil {
			t.Errorf("%s (%q) must be refused by the allowlist", name, title)
		}
	}
}
