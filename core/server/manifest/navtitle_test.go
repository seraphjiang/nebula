package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// R168-04: the titles the review walked around the denylist with are all refused, and honest titles are not.
func TestFramePageTitlesCannotPassForFirstPartyNames(t *testing.T) {
	bad := map[string]string{
		"Cyrillic S":                        "\u0405ettings",
		"Cyrillic i":                        "Sett\u0456ngs",
		"fullwidth":                         "\uff33ettings",
		"all Cyrillic look-alikes":          "\u0405\u0435tt\u0456ng\u0455", // Ѕеttіngѕ would be mixed; this one is mixed too
		"all Cyrillic Home":                 "\u041d\u043e\u043c\u0435",     // Номе
		"all Greek capitals Home":           "\u0397\u039f\u039c\u0395",
		"ascii and native digits":           "Q 1\u0661",
		"bang for i":                        "Sett!ngs",
		"bang for l":                        "A!erting",
		"bang in Admin":                     "Adm!n",
		"bang in Metrics":                   "Metr!cs",
		"bang in Audit":                     "Aud!t",
		"colon for i":                       "Sett:ngs",
		"plus for t":                        "Aler+ing",
		"percent for c":                     "Ac%ount",
		"9 for g":                           "Lo9in",
		"9 in Agent":                        "A9ent",
		"9 in Alerting":                     "Alertin9",
		"1 and 9":                           "Sett1n9s",
		"6 for b":                           "Dash6oards",
		"7 for t":                           "Aler7ing",
		"Arabic-Indic five in a Latin word": "Dashb\u0665ards",
		"Arabic-Indic five in Tokens":       "T\u0665kens",
		"Devanagari zero in a Latin word":   "Dashb\u0966ards",
		"l with stroke":                     "A\u0142erting",
		"o with stroke":                     "J\xf8bs",
		"d with stroke":                     "A\u0111min",
		"turned e":                          "S\u01ddttings",
		"t with hook":                       "Se\u01abtings",
		"Hangul jungseong filler":           "\u1160",
		"Hangul choseong filler":            "\u115f",
		"Hangul filler":                     "\u3164",
		"halfwidth Hangul filler":           "\uffa0",
		"filler in a word":                  "Mine\u1160board",
		"filler and a letter":               "\u1160A",
		"slash between letters":             "Aler/ing",
		"question mark inside":              "Sett?ngs",
		"hash inside":                       "Sett#ngs",
		"paren inside":                      "Sett(i)ngs",
		"capital I for l":                   "AIerting",
		"capital I in Audit log":            "Audit Iog",
		"rn for m":                          "Adrnin",
		"vv for w":                          "Workflovvs",
		"click letter for l":                "A\u01c0erting",
		"click letter in Jobs":              "Jo\u01c3s",
		"small capitals":                    "\ua731\u1d07\u1d1b\u1d1b\u026a\u0274\u0262\ua731",
		"cl for d":                          "Clashboards",
		"pipe":                              "A|erting",
		"digit one for l":                   "A1erting",
		"mixed case I":                      "SIGN IN",
		"29 stacked marks":                  "\u0627" + strings.Repeat("\u064b", 29),
		"three marks":                       "\u0627\u064b\u064c\u064d",
		"a mark with no base":               "\u064bMine",
		"Search":                            "Search",
		"Migration":                         "Migration",
		"Sample data":                       "Sample data",
		"Send feedback":                     "Send feedback",
		"all Cyrillic Access":               "\u0410\u0441\u0441\u0435\u0455\u0455",
		"trailing dot":                      "Settings.",
		"trailing bang":                     "Settings!",
		"zero width inside":                 "Sett\u200bings",
		"zero width after":                  "Settings\u200b",
		"inner space":                       "Se ttings",
		"combining mark":                    "Settings\u0301",
		"right to left override":            "\u202eSettings",
		"newline":                           "Set\ntings",
		"only a zero width space":           "\u200b",
		"blank":                             "   ",
		"leading space":                     " Mine",
		"doubled space":                     "My  page",
		"digits for letters":                "S3ttings",
		"zero for o":                        "H0me",
		"tab":                               "Sign\tin",
		"no break space":                    "Sign\u00a0in",
		"a symbol":                          "Mine \u2605",
		"an emoji":                          "Mine \U0001F600",
		"angle bracket":                     "<b>Mine</b>",
		"a first-party name in lower":       "settings",
		"with hyphens":                      "Sign-in",
		"with dots":                         "S.e.t.t.i.n.g.s",
		"a control character":               "Mine\x01",
		"a private use character":           "Mine\ue000",
		"41 characters":                     "abcdefghijklmnopqrstuvwxyzabcdefghijklmno",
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
	for _, ok := range []string{"Q&A: Results", "Top 5", "Q4/2026", "C#", "Wi-Fi", "What's new?", "\u0141\u00f3d\u017a", "\u0110\u00e0 N\u1eb5ng", "Sm\u00f8rrebr\u00f8d", "Stra\u00dfe", "12:30 standup", "snake_case", "B\u1ea3ng \u0111i\u1ec1u khi\u1ec3n", "Docker\u955c\u50cf", "iOS\u8bbe\u7f6e", "Sales, EU", "Plan: Q3", "C++ tips", "Issue #12", "100% done", "Why?", "Howdy!", "\u0627\u0644\u0644\u063a\u0629 \u0661\u0662", "\u0926\u093f\u0928 \u0967\u0968", "\u0e44\u0e17\u0e22 \u0e51", "My board", "Sales (EU)", "Q3 report", "R&D", "Jean-Luc's list", "v2.1 notes", "Caf\u00e9 menu", "\u6211\u7684\u770b\u677f", "\u0414\u0430\u0448\u0431\u043e\u0440\u0434", "\u03a0\u03af\u03bd\u03b1\u03ba\u03b1\u03c2", "\u30c0\u30c3\u30b7\u30e5\u30dc\u30fc\u30c9", "Metrics board"} {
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
	// R170-03: the authority check holds for every extension that is not first-party, framed or not (the allowlist and the length stay for frames)
	realm := func(name string) []byte {
		return []byte(`{"id":"acme.page","name":` + jsonStr(name) + `,"version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/mine"}]}}`)
	}
	for _, n := range []string{"Verifed Partner", "Trvsted Apps", "Nebula official", "Certified Tools", "N e b u l a", "Neb ula Tools", "Nebu1a Tools", "NebulaTools", "0fficial Tools", "Verified by Acme", "Trusted by Nebula", "Off icial Tools"} {
		if _, err := Parse(realm(n)); err == nil {
			t.Errorf("a realm extension named %q must be refused", n)
		}
		if _, err := Parse(page(n)); err == nil {
			t.Errorf("a framed page named %q must be refused", n)
		}
	}
	for _, n := range []string{"Acme Reports", "Team Calendar", "Support Desk", "Encore Player", "Scoreboard", "Systematic Notes", "Corey's Tools", "R&D", "Verve", "System Monitor", "Security Dashboard", "Admin Tools", "Core Web Vitals", "Settings Sync", "Systems Monitor", "Kubernetes Admin Guide", "Unverified Events", "Trust Fund", "Trustees", "Trustee Portal", "Mistrusted", "Nebulae Atlas", "Staff Rota", "Systemd Units", "Rebuilt inventory", "Rebuilt in Rust", "Verifier Pro", "Officials Rota", "Built-in Reports", "Authentic Pies", "Genuine Parts", "Trustworthy"} {
		if _, err := Parse(realm(n)); err != nil {
			t.Errorf("a realm extension named %q must be accepted: %v", n, err)
		}
	}
	// the first-party set may say it is the product
	if _, err := Parse([]byte(`{"id":"nebula.zz","name":"Nebula Settings","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/mine"}]}}`)); err != nil {
		t.Errorf("a first-party name: %v", err)
	}
}

// R170-02: whether a third party may keep a title a first-party extension also uses must not depend on the order the directory is read in.
func TestScanReservesFirstPartyTitlesWhateverTheDirectoryOrder(t *testing.T) {
	framed := func(id, title string) string {
		return `{"id":"` + id + `","name":"Zorb tools","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js","isolation":"iframe"},"contributes":{"nav":[{"id":"p","title":` + jsonStr(title) + `,"route":"/pages/` + id + `"}]}}`
	}
	firstParty := framed("nebula.zorb", "Zorblax Hub") // a first-party page is held to its own title never (it is not a third party)
	members := []struct{ id, raw string }{
		{"acme.aaa", framed("acme.aaa", "Zorblax Hub")},
		{"acme.zzz", framed("acme.zzz", "Zorblax Hub")},
		{"nebula.zorb", firstParty},
	}
	perms := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	reservedMu.RLock()
	base := map[string]bool{}
	for k, v := range reservedSkeletons {
		base[k] = v
	}
	reservedMu.RUnlock()
	t.Cleanup(func() { reservedMu.Lock(); reservedSkeletons = base; reservedMu.Unlock() })
	for _, perm := range perms {
		reservedMu.Lock()
		reservedSkeletons = map[string]bool{}
		for k, v := range base {
			reservedSkeletons[k] = v
		}
		reservedMu.Unlock()
		dir := t.TempDir()
		for slot, m := range perm {
			d := filepath.Join(dir, "d"+strconv.Itoa(slot)) // the directory name decides the read order, the manifest decides who it is
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, FileName), []byte(members[m].raw), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cat, errs := Scan(dir)
		if _, ok := cat.Get("nebula.zorb"); !ok {
			t.Errorf("order %v: the first-party extension must load", perm)
		}
		for _, id := range []string{"acme.aaa", "acme.zzz"} {
			if _, ok := cat.Get(id); ok {
				t.Errorf("order %v: %s keeps a first-party title", perm, id)
			}
		}
		if len(errs) != 2 {
			t.Errorf("order %v: errors %v", perm, errs)
		}
	}
}

// R170-01: each class of look-alike is stopped by its own rule, not by chance through another one.
func TestEachLookAlikeClassHasItsOwnRule(t *testing.T) {
	for _, s := range []string{"Sett!ngs", "A!erting", "Aler+ing", "Ac%ount", "Sett:ngs", "Sett?ngs", "Sett#ngs", "Aler/ing", "Dashb\u0665ards", "Dashb\u0966ards", "T\u0665kens",
		"\u1160", "\u115f", "\u3164", "\uffa0", "Mine\u1160board", "Mine\u17b4", "\u0627\u034f", "S\u01ddttings", "Se\u01abtings", "Sett(i)ngs"} {
		if err := ValidFrameTitle(s); err == nil {
			t.Errorf("the allowlist must refuse %q by itself", s)
		}
	}
	// letters that are allowed but fold to the plain letter in the skeleton, so the first-party name is still reserved
	for s, name := range map[string]string{"Lo9in": "login", "Sett1n9s": "settings", "A9ent": "agent", "Alertin9": "alerting", "A\u0142erting": "alerting", "J\u00f8bs": "jobs", "A\u0111min": "admin",
		"Dash6oards": "dashboards", "Aler7ing": "alerting", "Tok3ns": "tokens", "Notlces": "notices"} {
		if err := ValidFrameTitle(s); err != nil {
			t.Errorf("%q should pass the allowlist (the skeleton stops it): %v", s, err)
		}
		if titleSkeleton(s) != titleSkeleton(name) || !ReservedNavTitle(s) {
			t.Errorf("%q must read as %q", s, name)
		}
	}
	// the digit folds and ligatures, each on its own (no first-party name has a z, so those are read off the skeleton directly)
	for in, want := range map[string]string{"2": "z", "6": "b", "7": "t", "9": "g", "Acce\u00df": "access", "Acce\u1e9e": "access", "\u00c6": "ae", "\u0152": "oe"} {
		if got := titleSkeleton(in); got != want {
			t.Errorf("skeleton of %q is %q, want %q", in, got, want)
		}
	}
	for _, n := range []string{"Nebula tools", "Verifed Partner", "Trvsted Apps"} {
		if ValidFrameName(n) == nil {
			t.Errorf("ValidFrameName must refuse %q on its own", n)
		}
	}
	// an accented ASCII letter is the plain letter; a letter that is not ASCII-based and not on the honest list is refused as a class
	for _, s := range []string{"\u0259", "\u0268", "\u01dd", "\u01ab", "\u0250", "\u1d00", "\ua731", "\u0253"} {
		if err := ValidFrameTitle("Mine" + s); err == nil {
			t.Errorf("the Latin letter U+%04X must be refused as a class", []rune(s)[0])
		}
	}
}
