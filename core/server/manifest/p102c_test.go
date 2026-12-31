package manifest

import "testing"

func framedCmds(t *testing.T, cmds string) error {
	t.Helper()
	nav := `"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}]`
	_, err := Parse(mkPage(webFrame, `{`+nav+`,"commands":`+cmds+`}`, ""))
	return err
}

// R173-01: a framed command id is never a first-party one and holds no character the shell uses to join extension and command.
func TestFramedCommandIDsAreNotFirstPartyOnesAndCarryNoSeparator(t *testing.T) {
	for _, id := range []string{"nebula.alerting.open", "nebula.feedback.send", "core.nav.go", "nebula", "core", "nebula.x", "a/b", "a::b", "a b", "a\u2215b", "A", ".x", "-x"} {
		if err := framedCmds(t, `[{"id":`+jsonStr(id)+`,"title":"Sync now"}]`); err == nil {
			t.Errorf("command id %q accepted", id)
		}
	}
	for _, id := range []string{"open", "refresh", "export.csv", "acme.cmd.ok", "sync-now", "a_b", "nebulae", "corex", "core-x", "n"} {
		if err := framedCmds(t, `[{"id":`+jsonStr(id)+`,"title":"Sync now"}]`); err != nil {
			t.Errorf("command id %q refused: %v", id, err)
		}
	}
}

// R173-02: the category of a drop does not depend on how the schema validator words or orders its findings.
func TestDropCategoryIsStableAcrossRepeatedScans(t *testing.T) {
	saveReserved(t)
	dir := t.TempDir()
	writeExt(t, dir, "multi", `{"id":"acme.multi","name":5,"version":3,"engines":7,"web":{"entry":1},"contributes":{"nav":5},"permissions":"x"}`)
	reasons, cats := map[string]bool{}, map[string]bool{}
	for i := 0; i < 40; i++ {
		cat, _ := Scan(dir)
		for _, d := range cat.Dropped() {
			reasons[d.Reason] = true
			cats[d.Category] = true
			if d.ID != "acme.multi" {
				t.Fatalf("id %q", d.ID)
			}
		}
	}
	if len(cats) != 1 || !cats["schema"] {
		t.Errorf("categories %v", cats)
	}
	t.Logf("%d distinct reason texts, %d categories", len(reasons), len(cats))
}

func TestDropCategoryNamesTheKindOfProblem(t *testing.T) {
	cases := map[string]string{
		"manifest invalid: name: a name may not claim":                    "name",
		"manifest invalid: contributes.nav[0].title: it must not read as": "title",
		"contributes.nav[0].route \"/x\": a framed page owns":             "route",
		"jsonschema validation failed with 'nebula://manifest.json#'":     "schema",
		"manifest is not valid JSON: x":                                   "schema",
		"package acme.x@1.0.0 is missing from the package store":          "package",
		"something else": "manifest",
	}
	for msg, want := range cases {
		if got := DropCategory(errString(msg)); got != want {
			t.Errorf("%q: %s, want %s", msg, got, want)
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }

// R173-05: a brand word split into pieces with one letter wrong is a near miss of the joined pieces; a run of marks counts as one.
func TestBrandNearMissAcrossTokensAndMarkRuns(t *testing.T) {
	saveReserved(t)
	for _, n := range []string{"Neb ulo", "N e b u l o", "N e b u l", "Off icial Tools", "Verif ied Co", "Tru sted", "Nebu lq", "Certif ied", "Ver ifed"} {
		if NameClaimsAuthority(n) == nil || TitleClaimsAuthority(n) == nil {
			t.Errorf("%q accepted", n)
		}
	}
	for _, n := range []string{"Tru stee", "Veri fier", "Nebu lae", "Test Tools", "Verify Tools", "Ne w Tools", "Tested", "A B C D E F G H"} {
		if err := TitleClaimsAuthority(n); err != nil {
			t.Errorf("%q refused: %v", n, err)
		}
	}
	ReserveTitles("Settings", "Audit")
	for _, ti := range []string{"Sett--ngs", "Sett-.ngs", "Aud--t", "Se..tt..ngs"} {
		if !ReservedNavTitle(ti) {
			t.Errorf("%q must read as a first-party title", ti)
		}
	}
	for _, ti := range []string{"Wi--Fi Map", "Dash -- board", "Auto-tune"} {
		if ReservedNavTitle(ti) {
			t.Errorf("%q must not", ti)
		}
	}
}

// R173-05: a third party command may not be worded as a deletion; ordinary titles pass.
func TestFramedCommandTitlesMayNotBeWordedAsDeletions(t *testing.T) {
	for _, ti := range []string{"Delete all dashboards", "Remove everything", "Wipe data", "Purge cache", "Drop tables", "Destroy it", "Reset workspace", "Uninstall extension", "Clear history", "De lete all", "DELETE", "Deleting", "Revoke tokens", "Erase logs", "Truncate"} {
		if err := framedCmds(t, `[{"id":"a","title":`+jsonStr(ti)+`}]`); err == nil {
			t.Errorf("command title %q accepted", ti)
		}
		if !DestructiveCommandTitle(ti) {
			t.Errorf("%q not flagged", ti)
		}
	}
	for _, ti := range []string{"Sync now", "Clear filters", "Reset view", "Format JSON", "Format code", "Drop zone", "Disable dark mode", "Remove tag", "Export CSV", "Open report", "Refresh", "Droplet stats", "Formal review", "Clearance sale", "Reseat cable", "Delta report", "Removal guide"} {
		if err := framedCmds(t, `[{"id":"a","title":`+jsonStr(ti)+`}]`); err != nil {
			t.Errorf("command title %q refused: %v", ti, err)
		}
	}
}

// R174-01: the list is advice, not protection: synonyms and other languages pass (the shell's first-run confirm is the guard), and honest UI commands are not refused.
func TestDestructiveTitleListIsShortAndHonest(t *testing.T) {
	for _, ti := range []string{"Nuke", "Zap data", "Trash it", "Flush cache", "Archive", "Revert", "Löschen"} {
		if DestructiveCommandTitle(ti) {
			t.Errorf("%q is not on the short list; the list is not protection", ti)
		}
	}
	for _, ti := range []string{"Remove all", "Clear everything", "Drop table", "Reset all data", "Disable all"} {
		if !DestructiveCommandTitle(ti) {
			t.Errorf("%q is one of the clearest destructive phrases", ti)
		}
	}
}
