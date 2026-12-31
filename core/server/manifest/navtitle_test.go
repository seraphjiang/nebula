package manifest

import (
	"encoding/json"
	"strings"
	"testing"
)

// R168-04: the titles the review walked around the denylist with are all refused, and honest titles are not.
func TestFramePageTitlesCannotPassForFirstPartyNames(t *testing.T) {
	bad := map[string]string{
		"Cyrillic S":                  "\u0405ettings",
		"Cyrillic i":                  "Sett\u0456ngs",
		"fullwidth":                   "\uff33ettings",
		"all Cyrillic look-alikes":    "\u0405\u0435tt\u0456ng\u0455", // Ѕеttіngѕ would be mixed; this one is mixed too
		"all Cyrillic Home":           "\u041d\u043e\u043c\u0435",     // Номе
		"all Greek capitals Home":     "\u0397\u039f\u039c\u0395",
		"ascii and native digits":     "Q 1\u0661",
		"capital I for l":             "AIerting",
		"capital I in Audit log":      "Audit Iog",
		"rn for m":                    "Adrnin",
		"vv for w":                    "Workflovvs",
		"click letter for l":          "A\u01c0erting",
		"click letter in Jobs":        "Jo\u01c3s",
		"small capitals":              "\ua731\u1d07\u1d1b\u1d1b\u026a\u0274\u0262\ua731",
		"cl for d":                    "Clashboards",
		"pipe":                        "A|erting",
		"digit one for l":             "A1erting",
		"mixed case I":                "SIGN IN",
		"29 stacked marks":            "\u0627" + strings.Repeat("\u064b", 29),
		"three marks":                 "\u0627\u064b\u064c\u064d",
		"a mark with no base":         "\u064bMine",
		"Search":                      "Search",
		"Migration":                   "Migration",
		"Sample data":                 "Sample data",
		"Send feedback":               "Send feedback",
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
	for _, ok := range []string{"B\u1ea3ng \u0111i\u1ec1u khi\u1ec3n", "Docker\u955c\u50cf", "iOS\u8bbe\u7f6e", "Sales, EU", "Plan: Q3", "Notes/ideas", "C++ tips", "Issue #12", "100% done", "Why?", "Howdy!", "\u0627\u0644\u0644\u063a\u0629 \u0661\u0662", "\u0926\u093f\u0928 \u0967\u0968", "\u0e44\u0e17\u0e22 \u0e51", "My board", "Sales (EU)", "Q3 report", "R&D", "Jean-Luc's list", "v2.1 notes", "Caf\u00e9 menu", "\u6211\u7684\u770b\u677f", "\u0414\u0430\u0448\u0431\u043e\u0440\u0434", "\u03a0\u03af\u03bd\u03b1\u03ba\u03b1\u03c2", "\u30c0\u30c3\u30b7\u30e5\u30dc\u30fc\u30c9", "Metrics board"} {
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
	} {
		if err := ValidFrameTitle(title); err == nil {
			t.Errorf("%s (%q) must be refused by the allowlist", name, title)
		}
	}
}

// R169-02: no first-party navigation or topbar title can be copied by a framed page. The static list alone covers every non sample first-party
// manifest in the tree (so the list cannot drift unnoticed), and loading the extensions directory reserves all of them, samples included.
func TestEveryFirstPartyTitleIsReserved(t *testing.T) {
	dir := "../../../extensions"
	type nav struct{ Title, Label string }
	var titles []string
	var sample = map[string]bool{}
	cat, errs := Scan(dir)
	if len(errs) > 0 {
		t.Fatalf("scan: %v", errs)
	}
	for _, e := range cat.All() {
		if !IsReservedID(e.Manifest.ID) {
			continue
		}
		var v struct {
			Contributes struct {
				Nav    []nav `json:"nav"`
				Topbar []nav `json:"topbar"`
			} `json:"contributes"`
			Categories []string `json:"categories"`
		}
		if err := json.Unmarshal(e.Manifest.Raw, &v); err != nil {
			t.Fatal(err)
		}
		isSample := false
		for _, c := range v.Categories {
			isSample = isSample || c == "sample"
		}
		for _, n := range append(v.Contributes.Nav, v.Contributes.Topbar...) {
			for _, ti := range []string{n.Title, n.Label} {
				if ti == "" {
					continue
				}
				titles = append(titles, ti)
				if isSample {
					sample[ti] = true
				}
			}
		}
	}
	if len(titles) < 15 {
		t.Fatalf("found only %d first-party titles: is the extensions directory in the tree?", len(titles))
	}
	for _, ti := range titles {
		if !ReservedNavTitle(ti) {
			t.Errorf("the first-party title %q can be copied by a framed page", ti)
		}
		if !sample[ti] && !reservedNavTitles[strings.ToLower(ti)] {
			t.Errorf("the first-party title %q is not in the static list (add it, the list is what protects a server that scans no directory)", ti)
		}
	}
}

// R169-03: the name a framed page gives itself is shown in the shell's third-party bar.
func TestFramePageNameIsHeldToTheSameRules(t *testing.T) {
	page := func(name string) []byte {
		return []byte(`{"id":"acme.page","name":` + jsonStr(name) + `,"version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js","isolation":"iframe"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/pages/acme.page"}]}}`)
	}
	for name, n := range map[string]string{
		"a claim of authority": "Nebula Security Team (official, verified)",
		"official":             "Official Reports",
		"verified":             "Verified by IT",
		"trusted":              "Trusted Tools",
		"look-alike Nebula":    "N\u0435bula tools",
		"I for l":              "NebuIa tools",
		"bidi override":        "\u202eSettings",
		"30,000 characters":    strings.Repeat("N", 30000),
		"61 characters":        strings.Repeat("a", 61),
		"a first-party name":   "Settings",
		"a skeleton of a name": "Aud1t Iog",
		"zero width":           "My\u200bboard",
		"leading space":        " Mine",
		"a newline":            "My\nboard",
		"markup":               "<b>Mine</b>",
	} {
		if _, err := Parse(page(n)); err == nil {
			t.Errorf("%s: the name %q must be refused", name, truncate(n, 40))
		}
	}
	for _, ok := range []string{"Acme Reports", "Sales (EU) board, Q3", "Docker\u955c\u50cf tools", "R&D"} {
		if _, err := Parse(page(ok)); err != nil {
			t.Errorf("%q must be accepted: %v", ok, err)
		}
	}
	// a name is not checked for an extension that is not a framed page (the realm tier is trusted with its own name; the bar is for frames)
	if _, err := Parse([]byte(`{"id":"acme.page","name":"Nebula official","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/mine"}]}}`)); err != nil {
		t.Errorf("a realm extension keeps its name: %v", err)
	}
}
