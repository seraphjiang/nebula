package extensions

import (
	"errors"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
)

// R184-01: a second extension that declares a command id or a page route another installed one declares is refused; an update of the same extension passes.
func TestASecondExtensionCannotDeclareTheSameCommandOrPage(t *testing.T) {
	dir := t.TempDir()
	mk := func(id, cmd, route string) string {
		return `{"id":"` + id + `","name":"N","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"commands":[{"id":"` + cmd + `","title":"T"}],"nav":[{"id":"` + id + `.home","title":"N","route":"` + route + `"}]}}`
	}
	write(t, dir, "b", mk("t.b", "t.b.go", "/b"))
	write(t, dir, "a-cmd", mk("nebula.a1", "t.b.go", "/a1")) // claims b's command id
	write(t, dir, "a-route", mk("t.a2", "t.a2.go", "/B/"))   // claims b's page
	write(t, dir, "a-ok", mk("t.a3", "t.a3.go", "/a3"))
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	s := New(store.NewMemory(), cat, Config{AllowUnsigned: true, BasePath: "/base"})
	if _, err := s.Install(admin(), InstallRequest{ID: "t.b"}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"nebula.a1", "t.a2"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); code(err) != "surface_clash" {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.a3"}, false); err != nil {
		t.Errorf("an extension with its own command and page: %v", err)
	}
	m, _ := cat.Get("t.b")
	if err := s.CheckSurfaceClash(admin(), m.Manifest); err != nil {
		t.Errorf("the installed extension itself must pass (an update): %v", err)
	}
}

func surfaceCat(t *testing.T, mans map[string]string) *Service {
	t.Helper()
	dir := t.TempDir()
	for name, m := range mans {
		write(t, dir, name, m)
	}
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return New(store.NewMemory(), cat, Config{AllowUnsigned: true, BasePath: "/base"})
}

func surfMan(id, cmds, nav, extra string) string {
	return `{"id":"` + id + `","name":"N","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"commands":[` + cmds + `],"nav":[` + nav + `]}` + extra + `}`
}

func cmd(id string) string { return `{"id":"` + id + `","title":"T"}` }
func nav(route string) string {
	return `{"id":"n-` + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(route)) + `","title":"N","route":"` + route + `"}`
}

// R185-01: the routes the shell reads as the same page (slashes, parameter names, case) clash; a dot segment or a query is refused as not plain.
func TestSurfaceRoutesClashInTheirCanonicalForm(t *testing.T) {
	m := map[string]string{"b": surfMan("acme.reports", cmd("acme.reports.go"), nav("/reports/:id"), "")}
	probes := map[string]string{"acme.p1": "/reports/:id/", "acme.p2": "//reports/:id", "acme.p3": "/reports/:a", "acme.p4": "/Reports/:id"}
	for id, r := range probes {
		m[id] = surfMan(id, cmd(id+".x"), nav(r), "")
	}
	m["acme.p5"] = surfMan("acme.p5", cmd("acme.p5.x"), nav("/x/../reports/:id"), "")
	s := surfaceCat(t, m)
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.reports"}, false); err != nil {
		t.Fatal(err)
	}
	for id := range probes {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); code(err) != "surface_clash" {
			t.Errorf("%s (%s): %v", id, probes[id], err)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.p5"}, false); err == nil || code(err) == "surface_clash" {
		t.Errorf("a dot segment must be refused as not plain: %v", err)
	}
}

// R185-02a/b: an id that is only a string prefix of another extension's id owns nothing of it, and no third party declares a command outside its own namespace.
func TestSurfaceNamespaceHasABoundary(t *testing.T) {
	s := surfaceCat(t, map[string]string{
		"b":   surfMan("acme.reports", cmd("acme.reports.export"), nav("/reports"), ""),
		"rep": surfMan("acme.rep", cmd("acme.reports.export2"), nav("/rep"), `,"activationEvents":["onCommand:acme.reports.export2"]`),
		"pa":  surfMan("acme.pa", cmd("acme.reports.other"), nav("/pa"), ""),
		"nb":  surfMan("nebula.future", cmd("nebula.dashboards.new"), nav("/future"), ""),
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.reports"}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"acme.rep", "acme.pa"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); err == nil || code(err) == "surface_clash" {
			t.Errorf("%s: %v (want a validation refusal: not its own namespace)", id, err)
		}
	}
}

// R185-04 / R186-04: two real installs that start together and declare the same page do not both pass; a plain check or a dry run holds nothing; the claim is
// released when the install ends (also a failed one); an installed extension that cannot load as installed still counts.
func TestSurfaceCheckHoldsTheClaimAndCountsTheUnloadable(t *testing.T) {
	s := surfaceCat(t, map[string]string{
		"a": surfMan("acme.a", cmd("acme.a.x"), nav("/same"), ""),
		"b": surfMan("acme.b", cmd("acme.b.x"), nav("/Same/"), ""),
	})
	ma, _ := s.cat.Get("acme.a")
	mb, _ := s.cat.Get("acme.b")
	if err := s.CheckSurfaceClash(admin(), ma.Manifest); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckSurfaceClash(admin(), mb.Manifest); err != nil {
		t.Errorf("a check (a dry run is one) holds nothing: %v", err)
	}
	release, err := s.ClaimSurfaces(admin(), ma.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimSurfaces(admin(), mb.Manifest); code(err) != "surface_clash" {
		t.Errorf("the second real install, before the first wrote anything: %v", err)
	}
	if err := s.CheckSurfaceClash(admin(), mb.Manifest); code(err) != "surface_clash" {
		t.Errorf("a check sees the claim too: %v", err)
	}
	release() // the first install ended (failed or written)
	if r2, err := s.ClaimSurfaces(admin(), mb.Manifest); err != nil {
		t.Errorf("after the claim was released: %v", err)
	} else {
		r2()
	}
	r3, err := s.ClaimSurfaces(admin(), ma.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	s.surf.now = func() time.Time { return time.Now().Add(time.Minute) } // the backstop: a claim nobody released lapses
	if err := s.CheckSurfaceClash(admin(), mb.Manifest); err != nil {
		t.Errorf("after the claim lapsed: %v", err)
	}
	r3()
	s.surf.now = nil
	// installed but its version is not in the catalog any more: it cannot load, its claim stays
	s2 := surfaceCat(t, map[string]string{"a": surfMan("acme.a", cmd("acme.a.x"), nav("/same"), ""), "b": surfMan("acme.b", cmd("acme.b.x"), nav("/same"), "")})
	if err := s2.st.PutExt(admin(), store.TenantExt{ID: "acme.a", Version: "9.9.9", Policy: "enabled"}); err != nil {
		t.Fatal(err)
	}
	mb2, _ := s2.cat.Get("acme.b")
	if err := s2.CheckSurfaceClash(admin(), mb2.Manifest); code(err) != "surface_clash" {
		t.Errorf("an installed extension that cannot load still owns its page: %v", err)
	}
}

// R186-02: a page that overlaps another installed page is refused: a literal under a parameter page, the parent, the child, a root page, pattern characters.
func TestSurfaceRoutesThatOverlapAreRefused(t *testing.T) {
	m := map[string]string{"b": surfMan("acme.reports", cmd("acme.reports.go"), nav("/reports/:id"), "")}
	probes := map[string]string{"acme.lit": "/reports/new", "acme.parent": "/reports", "acme.child": "/reports/:id/edit", "acme.other": "/reports/:a"}
	for id, r := range probes {
		m[id] = surfMan(id, cmd(id+".x"), nav(r), "")
	}
	m["acme.root"] = surfMan("acme.root", cmd("acme.root.x"), nav("/"), "")
	m["acme.star"] = surfMan("acme.star", cmd("acme.star.x"), nav("/star/*"), "")
	m["acme.brace"] = surfMan("acme.brace", cmd("acme.brace.x"), nav("/brace/{id}"), "")
	m["acme.ok"] = surfMan("acme.ok", cmd("acme.ok.x"), nav("/reports2/:id"), "")
	s := surfaceCat(t, m)
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.reports"}, false); err != nil {
		t.Fatal(err)
	}
	for id := range probes {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); code(err) != "surface_clash" {
			t.Errorf("%s (%s): %v", id, probes[id], err)
		}
	}
	for _, id := range []string{"acme.root", "acme.star", "acme.brace"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); err == nil || code(err) == "surface_clash" {
			t.Errorf("%s: %v (want a validation refusal: not a plain page)", id, err)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.ok"}, false); err != nil {
		t.Errorf("a different page: %v", err)
	}
}

// R186-03: the longest installed id owns a command id: an ancestor id cannot declare one in the namespace of an installed descendant; and the other way round.
func TestSurfaceLongestIDOwnsACommand(t *testing.T) {
	s := surfaceCat(t, map[string]string{
		"pro": surfMan("acme.reports.pro", cmd("acme.reports.pro.go"), nav("/pro"), ""),
		"anc": surfMan("acme.reports", cmd("acme.reports.pro.other"), nav("/anc"), ""),
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.reports.pro"}, false); err != nil {
		t.Fatal(err)
	}
	ma, _ := s.cat.Get("acme.reports")
	if err := s.CheckSurfaceClash(admin(), ma.Manifest); code(err) != "surface_clash" {
		t.Errorf("an ancestor id declaring a command in a descendant's namespace: %v", err)
	}
}

// R186-04: two extensions that would get the same shell automation id (ext.<extension>.<name>) cannot both be installed, whichever comes first.
func TestSurfaceAutomationIDsAreUnique(t *testing.T) {
	tool := `{"id":"acme.a.acme.a","name":"N","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"permissions":["agent:contribute"],"contributes":{"agent":{"tools":[{"name":"q","description":"d","inputSchema":{"type":"object"}}]}}}`
	mans := map[string]string{"a": surfMan("acme.a", cmd("acme.a.q"), nav("/a"), ""), "t": tool}
	for _, first := range []string{"a", "t"} {
		s := surfaceCat(t, mans)
		ids := map[string]string{"a": "acme.a", "t": "acme.a.acme.a"}
		second := "a"
		if first == "a" {
			second = "t"
		}
		if _, err := s.Install(admin(), InstallRequest{ID: ids[first]}, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Install(admin(), InstallRequest{ID: ids[second]}, false); code(err) != "surface_clash" {
			t.Errorf("%s then %s: %v", first, second, err)
		}
	}
}

func navAs(id, route string) string { return `{"id":"` + id + `","title":"N","route":"` + route + `"}` }

// R187-01: a navigation id is held like a command id: in the extension's own namespace, or a name nobody else uses (installed extensions' navigation and command
// ids, and the first-party catalog's navigation ids, installed or not).
func TestSurfaceNavIDsAreHeld(t *testing.T) {
	s := surfaceCat(t, map[string]string{
		"b":      surfMan("acme.reports", cmd("acme.reports.go"), navAs("acme.reports.home", "/reports/:id")+","+navAs("rep", "/reports2"), ""),
		"pa":     surfMan("acme.pa", "", navAs("acme.reports.home", "/pa"), ""), // another extension's namespace
		"pb":     surfMan("acme.pb", "", navAs("nebula.dashboards", "/pb"), ""), // a first-party extension's id
		"pc":     surfMan("acme.pc", "", navAs("rep", "/pc"), ""),               // the short id another installed extension already uses
		"pd":     surfMan("acme.pd", "", navAs("acme.reports.go", "/pd"), ""),   // another extension's command id
		"future": surfMan("acme.future", "", navAs("nebula.future.nav", "/future"), ""),
		"coreid": surfMan("acme.coreid", "", navAs("core.x", "/coreid"), ""),
		"plain":  surfMan("acme.plain", "", navAs("nebulax.a", "/plain"), ""),
		"pe":     surfMan("acme.pe", "", navAs("mine-only", "/pe"), ""), // a unique short name
		"pf":     surfMan("acme.pf", "", navAs("search", "/pf"), ""),    // a first-party nav id (the catalog has it, installed or not)
		"fp":     surfMan("nebula.search", "", navAs("search", "/search"), ""),
		"fpd":    surfMan("nebula.dashboards", "", navAs("dashboards", "/dashboards"), ""),
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.reports"}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"acme.pa", "acme.pc", "acme.pd", "acme.pf"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); code(err) != "surface_clash" {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.pe"}, false); err != nil {
		t.Errorf("a unique short navigation id: %v", err)
	}
	// R188-01: a name the platform keeps is refused whether or not an extension uses it yet
	for _, id := range []string{"acme.pb", "acme.future", "acme.coreid"} {
		if _, err := s.Install(admin(), InstallRequest{ID: id}, false); code(err) != "validation_failed" {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.plain"}, false); err != nil {
		t.Errorf("nebulax.a is not a reserved namespace: %v", err)
	}
}

// R187-03: a third party's page is held against the first-party catalog, installed or not, with overlap; and a first-party extension installed over an existing
// overlap is refused with the name of the third party.
func TestSurfaceFirstPartyPagesAreHeldBeforeTheyAreInstalled(t *testing.T) {
	s := surfaceCat(t, map[string]string{
		"fp":  surfMan("nebula.alerting", "", navAs("alerting", "/alerting/:id"), ""),
		"t":   surfMan("acme.t", "", navAs("acme.t.home", "/alerting/new"), ""),
		"t2":  surfMan("acme.t2", "", navAs("acme.t2.home", "/t2"), ""),
		"fp2": surfMan("nebula.t2page", "", navAs("t2page", "/t2/:id"), ""),
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.t"}, false); code(err) != "surface_clash" {
		t.Errorf("a literal under a first-party page that is not installed yet: %v", err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.t2"}, false); code(err) != "surface_clash" {
		t.Errorf("a third-party page above a first-party child page: %v", err)
	}
	// installed before the first-party extension came to the catalog (written directly): the first-party install is the one refused
	if err := s.st.PutExt(admin(), store.TenantExt{ID: "acme.t2", Version: "1.0.0", Policy: "enabled"}); err != nil {
		t.Fatal(err)
	}
	m, _ := s.cat.Get("nebula.t2page")
	err := s.CheckSurfaceClash(admin(), m.Manifest)
	if code(err) != "surface_clash" || !strings.Contains(err.Error(), "acme.t2") {
		t.Errorf("a first-party extension over an installed third-party page (want a refusal naming it): %v", err)
	}
}

// X25.p39-6: a refusal names the other extension by display name with its id in brackets, and a namespace refusal leads with a plain sentence, not a manifest path.
func TestSurfaceRefusalsNameTheOtherExtensionAndLeadPlainly(t *testing.T) {
	named := strings.Replace(surfMan("acme.whendemo", cmd("acme.whendemo.go"), nav("/whendemo"), ""), `"name":"N"`, `"name":"When demo"`, 1)
	s := surfaceCat(t, map[string]string{
		"a":  named,
		"b":  surfMan("acme.b", cmd("acme.b.go"), nav("/whendemo"), ""),
		"ns": surfMan("acme.ns", cmd("other.thing"), nav("/ns"), ""),
	})
	if _, err := s.Install(admin(), InstallRequest{ID: "acme.whendemo"}, false); err != nil {
		t.Fatal(err)
	}
	_, err := s.Install(admin(), InstallRequest{ID: "acme.b"}, false)
	if err == nil || !strings.Contains(err.Error(), "When demo (acme.whendemo)") {
		t.Errorf("clash must name the other extension as Name (id): %v", err)
	}
	_, err = s.Install(admin(), InstallRequest{ID: "acme.ns"}, false)
	if err == nil {
		t.Fatal("namespace refusal expected")
	}
	if strings.Contains(strings.ToLower(err.Error()), "contributes.") || !strings.HasSuffix(err.Error(), ".") && !strings.Contains(err.Error(), ". ") {
		t.Errorf("must lead with a plain sentence, not a manifest path: %q", err.Error())
	}
	// X25.p40-2: no doubled full stop after a quoted id that itself ends in one, and a hint written for a command author.
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want an api error: %T", err)
	}
	if strings.Contains(ae.Message, `.".`) || strings.Contains(ae.Message, "..") || !strings.HasSuffix(ae.Message, ".") {
		t.Errorf("one closing full stop, none after a quoted id: %q", ae.Message)
	}
	if !strings.Contains(ae.Hint, "command ids") || !strings.Contains(ae.Hint, "<extension id>.<name>") {
		t.Errorf("the hint names commands: %q", ae.Hint)
	}
}

// X25.p41-3: a reserved nav id is refused with a hint written for nav ids, not the command-id hint.
func TestReservedNavIDRefusalHasItsOwnHint(t *testing.T) {
	s := surfaceCat(t, map[string]string{"coreid": surfMan("acme.coreid", "", navAs("core.x", "/coreid"), "")})
	_, err := s.Install(admin(), InstallRequest{ID: "acme.coreid"}, false)
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want an api error: %v", err)
	}
	if !strings.Contains(ae.Hint, "nav entry") || strings.Contains(ae.Hint, "command ids") || strings.Contains(ae.Hint, "pages use plain paths") {
		t.Errorf("the hint must speak of nav ids: %q", ae.Hint)
	}
	if !strings.Contains(ae.Message, "nav id") {
		t.Errorf("the message names a nav id: %q", ae.Message)
	}
}
