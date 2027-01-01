package extensions

import (
	"testing"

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
	write(t, dir, "a-cmd", mk("t.a1", "t.b.go", "/a1"))   // claims b's command id
	write(t, dir, "a-route", mk("t.a2", "t.a2.go", "/b")) // claims b's page
	write(t, dir, "a-ok", mk("t.a3", "t.a3.go", "/a3"))
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	s := New(store.NewMemory(), cat, Config{AllowUnsigned: true, BasePath: "/base"})
	if _, err := s.Install(admin(), InstallRequest{ID: "t.b"}, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t.a1", "t.a2"} {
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
