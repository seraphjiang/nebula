package manifest

import (
	"os"
	"path/filepath"
	"testing"
)

func saveReserved(t *testing.T) {
	t.Helper()
	reservedMu.RLock()
	base := map[string]bool{}
	for k, v := range reservedSkeletons {
		base[k] = v
	}
	reservedMu.RUnlock()
	t.Cleanup(func() { reservedMu.Lock(); reservedSkeletons = base; reservedMu.Unlock() })
}

func writeExt(t *testing.T, dir, sub, raw string) string {
	t.Helper()
	d := filepath.Join(dir, sub)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, FileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return d
}

func realmRaw(id, name, title string) string {
	return `{"id":"` + id + `","name":` + jsonStr(name) + `,"version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":` + jsonStr(title) + `,"route":"/mine"}]}}`
}

func framedRaw(id, name, title string) string {
	return `{"id":"` + id + `","name":` + jsonStr(name) + `,"version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js","isolation":"iframe"},"contributes":{"nav":[{"id":"p","title":` + jsonStr(title) + `,"route":"/pages/` + id + `"}]}}`
}

// R171-01: honest names load at install and at restart; impersonation does not load at install; an extension installed before the rule keeps loading.
func TestHonestNamesPassAndSpoofsAreRefusedAtInstall(t *testing.T) {
	honest := []string{"System Monitor", "Security Dashboard", "Admin Tools", "Core Web Vitals", "Settings Sync", "Systems Monitor", "Kubernetes Admin Guide", "Unverified Events", "Trust Fund", "Trustees", "Mistrusted", "Nebulae Atlas", "Staff Rota", "Systemd Units", "Rebuilt inventory", "Rebuilt in Rust"}
	for _, n := range honest {
		if err := NameClaimsAuthority(n); err != nil {
			t.Errorf("honest name %q refused: %v", n, err)
		}
		if _, err := Parse([]byte(realmRaw("acme.honest", n, "Mine"))); err != nil {
			t.Errorf("honest name %q refused at install: %v", n, err)
		}
	}
	spoofs := []string{"Nebula Tools", "Official Nebula", "Nebula", "Nebu la", "Neb ula Tools", "N.e.b.u.l.a", "Verified by Nebula", "Trusted by IT", "Certified Reports", "Verified Publisher", "Verifed Partner"}
	for _, n := range spoofs {
		if err := NameClaimsAuthority(n); err == nil {
			t.Errorf("spoof %q accepted", n)
		}
		if _, err := Parse([]byte(realmRaw("acme.spoof", n, "Mine"))); err == nil {
			t.Errorf("spoof %q installed", n)
		}
	}
}

func TestScanKeepsAnExtensionInstalledBeforeTheNameRule(t *testing.T) {
	saveReserved(t)
	dir := t.TempDir()
	writeExt(t, dir, "legacy", realmRaw("acme.legacy", "System Monitor", "Legacy Mon"))
	writeExt(t, dir, "rebuilt", realmRaw("acme.rebuilt", "Rebuilt inventory", "Inventory x"))
	// installed under an older, looser rule: the name claims Nebula, but it was valid then, so a restart does not remove it
	writeExt(t, dir, "oldnebula", realmRaw("acme.oldnebula", "Nebula Tools", "Old Tools"))
	cat, errs := Scan(dir)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	for _, id := range []string{"acme.legacy", "acme.rebuilt", "acme.oldnebula"} {
		if _, ok := cat.Get(id); !ok {
			t.Errorf("%s dropped by Scan", id)
		}
	}
	if d := cat.Dropped(); len(d) != 0 {
		t.Errorf("dropped %v", d)
	}
	// but a fresh install of the same bytes is still refused
	if _, err := Load(filepath.Join(dir, "oldnebula")); err == nil {
		t.Error("Load (install) must hold the name rule")
	}
}

// R171-01: a drop is never silent: the catalog lists it so the server can tell an administrator.
func TestScanRecordsEveryDrop(t *testing.T) {
	saveReserved(t)
	dir := t.TempDir()
	writeExt(t, dir, "good", realmRaw("acme.good", "Good", "Goodies"))
	writeExt(t, dir, "broken", `{"id":"acme.broken"}`)
	writeExt(t, dir, "a1", framedRaw("acme.a1", "Zorb tools", "Zorblax Hub"))
	writeExt(t, dir, "fp", framedRaw("nebula.zorb", "Zorb tools", "Zorblax Hub"))
	cat, errs := Scan(dir)
	if len(errs) != 2 {
		t.Fatalf("errors: %v", errs)
	}
	got := map[string]bool{}
	for _, d := range cat.Dropped() {
		got[d.ID] = true
		if d.Reason == "" || d.Dir == "" || !d.Local || d.Category == "" {
			t.Errorf("incomplete record %+v", d)
		}
	}
	if len(got) != 2 || !got["acme.broken"] || !got["acme.a1"] { // the id comes from the manifest, never the directory name (R172-03)
		t.Errorf("dropped %v", got)
	}
}

// R171-02: titles are held to the brand words too, including a split word.
func TestTitlesAreHeldToTheBrandWords(t *testing.T) {
	saveReserved(t)
	refuse := []string{"Nebula Security", "Official Nebula Settings", "Verified by Nebula", "Trusted", "Nebula", "Neb ula", "Sec Nebu la", "Certified", "Off icial", "Verifed"}
	for _, ti := range refuse {
		if _, err := Parse([]byte(framedRaw("acme.t", "Acme", ti))); err == nil {
			t.Errorf("title %q accepted", ti)
		}
	}
	accept := []string{"Straße", "Œuvres", "Łódź", "Đà Nẵng", "Hà Nội", "Ørsted", "Café", "Привет мир", "日本語", "Docker镜像", "iOS设置", "C++", "C#", "Q4/2026", "12:30 Report", "Nebulae Atlas", "Trust Fund", "Core Web Vitals", "Admin Tools", "Rebuilt inventory"}
	for _, ti := range accept {
		if _, err := Parse([]byte(framedRaw("acme.t", "Acme", ti))); err != nil {
			t.Errorf("title %q refused: %v", ti, err)
		}
	}
}

// R171-03: q reads as g; a mark inside a word is one edit away from the first-party word it imitates.
func TestSkeletonFoldsQAndInWordMarks(t *testing.T) {
	saveReserved(t)
	ReserveTitles("Alerting", "Settings", "Audit", "Logs")
	for _, ti := range []string{"Alertinq", "Settinqs", "Loqs", "Sett.ngs", "Aud.t", "Sett'ngs", "Sett_ngs", "Aud,t", "Alert&ng"} {
		if !ReservedNavTitle(ti) {
			t.Errorf("%q must read as a first-party title", ti)
		}
	}
	ReserveTitles("Jobs")
	if ReservedNavTitle("Jo.s") { // the near-miss rule covers first-party titles of five or more letters; a four letter one would catch honest words
		t.Error("a four letter first-party title is compared whole only")
	}
	for _, ti := range []string{"Straße", "St. Louis", "Q4/2026", "v1.2 Notes", "R&D", "Sett", "Corey's Tools", "Auto-tune", "Dr. Who"} {
		if ReservedNavTitle(ti) {
			t.Errorf("%q must not read as a first-party title", ti)
		}
	}
}

// R171-04: a first-party extension installed later takes the title from an installed third-party one, which is removed and recorded.
func TestPutOfFirstPartyReclaimsInstalledTitle(t *testing.T) {
	saveReserved(t)
	dir := t.TempDir()
	writeExt(t, dir, "upd", framedRaw("acme.upd", "Acme", "Frobnitz Panel"))
	cat, errs := Scan(dir)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	var gone []Dropped
	cat.OnDrop(func(d Dropped) { gone = append(gone, d) })
	m, err := Parse([]byte(framedRaw("nebula.f", "Frob", "Frobnitz Panel")))
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.Put(&Entry{Manifest: m, Dir: dir, Rev: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cat.Get("acme.upd"); ok {
		t.Error("the third-party entry keeps the title")
	}
	if len(gone) != 1 || gone[0].ID != "acme.upd" {
		t.Errorf("drop handler got %v", gone)
	}
	if d := cat.Dropped(); len(d) != 1 || d[0].ID != "acme.upd" || !d[0].Local || len(d[0].Tenants) != 0 {
		t.Errorf("Dropped %v", d)
	}
}

func TestPutOfFirstPartyReclaimsStoreInstalledTitleAndAssignment(t *testing.T) {
	saveReserved(t)
	cat := NewCatalog()
	m, err := Parse([]byte(framedRaw("acme.store", "Acme", "Gizmo Board")))
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.Put(&Entry{Manifest: m, Dir: t.TempDir(), Rev: "1.0.0-abc"}); err != nil {
		t.Fatal(err)
	}
	cat.Assign("t1", "acme.store", "1.0.0-abc")
	fp, err := Parse([]byte(framedRaw("nebula.g", "Gizmo", "Gizmo Board")))
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.Put(&Entry{Manifest: fp, Dir: t.TempDir(), Rev: "1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := cat.Content("acme.store", "1.0.0-abc"); ok {
		t.Error("store content keeps the title")
	}
	cat.mu.RLock()
	left := cat.tenants["t1"]["acme.store"]
	cat.mu.RUnlock()
	if left != "" {
		t.Error("the tenant assignment survives")
	}
	if d := cat.Dropped(); len(d) != 1 || d[0].ID != "acme.store" || len(d[0].Tenants) != 1 || d[0].Tenants[0] != "t1" || d[0].Local {
		t.Errorf("Dropped %+v (only the workspace that ran it, R172-03)", d)
	}
}

// R172-04: a typo at the end of a brand word is refused like one in the middle; the honest near words stay.
func TestBrandNearMissAnywhereInTheWord(t *testing.T) {
	saveReserved(t)
	typos := []string{"Nebulo", "Nebuls", "Nebulq", "Nebul", "Officiak", "Officiaj", "Verifiad", "Verifiec", "Trustd", "Trustec", "Certifiec", "Nebulas Tools", "Verifed", "Trvsted", "Nebulo Tools", "Certifed Tools"}
	honest := []string{"Trustees", "Trustee Portal", "Verifier", "Verify", "Certify", "Certifies", "Unofficial", "Officially", "Officials Rota", "Nebulae", "Nebulae Atlas", "Rusted Gear", "Crusted Pies", "Versified"}
	for _, n := range typos {
		if NameClaimsAuthority(n) == nil {
			t.Errorf("name %q accepted", n)
		}
		if TitleClaimsAuthority(n) == nil {
			t.Errorf("title %q accepted", n)
		}
		if _, err := Parse([]byte(framedRaw("acme.t", n, "Mine"))); err == nil {
			t.Errorf("framed name %q accepted", n)
		}
		if _, err := Parse([]byte(framedRaw("acme.t", "Acme", n))); err == nil {
			t.Errorf("framed title %q accepted", n)
		}
	}
	for _, n := range honest {
		if err := NameClaimsAuthority(n); err != nil {
			t.Errorf("name %q refused: %v", n, err)
		}
		if err := TitleClaimsAuthority(n); err != nil {
			t.Errorf("title %q refused: %v", n, err)
		}
	}
}

// R172-05: more than one mark, and a hyphen, inside a word are still one edit from a first-party title.
func TestInWordMarksTwoAndHyphen(t *testing.T) {
	saveReserved(t)
	ReserveTitles("Settings", "Audit")
	for _, ti := range []string{"Se.tt.ngs", "Sett-ngs", "Aud-t", "S.e.t.t.ngs"} {
		if !ReservedNavTitle(ti) {
			t.Errorf("%q must read as a first-party title", ti)
		}
	}
	for _, ti := range []string{"Auto-tune", "Node.js", "Vue.js Metrics", "ASP.NET", "Wi-Fi Map"} {
		if ReservedNavTitle(ti) {
			t.Errorf("%q must not", ti)
		}
	}
}

func TestDroppedCarriesTheRealIDAndTenants(t *testing.T) {
	saveReserved(t)
	dir := t.TempDir()
	writeExt(t, dir, "dirname-with-words", `{"id":"acme.real","name":"x"}`) // broken manifest, readable id
	writeExt(t, dir, "junk", `not json`)
	writeExt(t, dir, "z1", realmRaw("acme.dup", "Dup", "Dup one"))
	writeExt(t, dir, "z2", realmRaw("acme.dup", "Dup", "Dup two"))
	cat, _ := Scan(dir)
	byDir := map[string]Dropped{}
	for _, d := range cat.Dropped() {
		byDir[filepath.Base(d.Dir)] = d
	}
	if byDir["dirname-with-words"].ID != "acme.real" || byDir["junk"].ID != "" {
		t.Errorf("ids %+v", byDir)
	}
	if d := byDir["z2"]; !d.Duplicate || d.ID != "acme.dup" {
		t.Errorf("duplicate %+v", d)
	}
	for _, d := range byDir {
		if !d.Local {
			t.Errorf("a scanned drop is local: %+v", d)
		}
	}
}
