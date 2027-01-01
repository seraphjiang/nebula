package extensions

import (
	"testing"
	"time"

	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
)

// R184-01: a second extension that declares a command id or a page route another installed one declares is refused; an update of the same extension passes.
func TestASecondExtensionCannotDeclareTheSameCommandOrPage(t *testing.T) {
	dir := t.TempDir()
	mk := func(id, cmd, route string) string {
		return `{"id":"` + id + `","name":"N","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"commands":[{"id":"` + cmd + `","title":"T"}],"nav":[{"id":"n","title":"N","route":"` + route + `"}]}}`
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

func cmd(id string) string    { return `{"id":"` + id + `","title":"T"}` }
func nav(route string) string { return `{"id":"n","title":"N","route":"` + route + `"}` }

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

// R185-04: two installs that start together and declare the same page do not both pass, and an installed extension that cannot load as installed still counts.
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
	if err := s.CheckSurfaceClash(admin(), mb.Manifest); code(err) != "surface_clash" {
		t.Errorf("the second check, before the first install wrote anything: %v", err)
	}
	if err := s.CheckSurfaceClash(admin(), ma.Manifest); err != nil {
		t.Errorf("the same extension checked again (a retry) must pass: %v", err)
	}
	s.surf.now = func() time.Time { return time.Now().Add(time.Minute) } // the claim lapses when no install follows
	if err := s.CheckSurfaceClash(admin(), mb.Manifest); err != nil {
		t.Errorf("after the claim lapsed: %v", err)
	}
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
