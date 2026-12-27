package extensions

import (
	"os"
	"path/filepath"
	"testing"

	"nebula.dev/nebula/core/secscan"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
)

func scanSvc(t *testing.T, mode string) *Service {
	dir := t.TempDir()
	for name, js := range map[string]string{"clean": `export default {}`, "evil": `export default { x: eval("1") }`, "meh": `export default { x: localStorage.x }`} {
		write(t, dir, name, `{"id":"t.`+name+`","name":"`+name+`","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`)
		if err := os.WriteFile(filepath.Join(dir, name, "web", "index.js"), []byte(js), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// source trees are not served and not scanned
	os.MkdirAll(filepath.Join(dir, "clean", "web", "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "clean", "web", "src", "a.ts"), []byte(`eval("src")`), 0o644)
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	sc, err := extscan.Open(extscan.Config{Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sc.Close() })
	s := New(store.NewMemory(), cat, Config{AllowUnsigned: true})
	s.SetScanner(sc)
	return s
}

func TestLocalInstallIsScanned(t *testing.T) {
	s := scanSvc(t, "enforce")
	if _, err := s.Install(admin(), InstallRequest{ID: "t.evil"}, false); code(err) != "security_scan_blocked" {
		t.Fatalf("a bundle with eval must be refused: %v", err)
	}
	if _, err := s.Install(admin(), InstallRequest{ID: "t.evil"}, true); code(err) != "security_scan_blocked" {
		t.Fatalf("a dry run is refused too: %v", err)
	}
	if _, err := s.Get(admin(), "t.evil"); code(err) != "not_found" {
		t.Fatalf("nothing may be written: %v", err)
	}
	x, err := s.Install(admin(), InstallRequest{ID: "t.clean"}, false)
	if err != nil || x.Security == nil || x.Security.Status != "pass" || x.Security.RulesVersion != secscan.RulesVersion() {
		t.Fatalf("clean install: %+v %v", x, err)
	}
	got, err := s.Get(admin(), "t.clean")
	if err != nil || got.Security == nil || got.Security.Status != "pass" {
		t.Fatalf("GET carries the stored result: %+v %v", got, err)
	}
	m, err := s.Install(admin(), InstallRequest{ID: "t.meh"}, false)
	if err != nil || m.Security == nil || m.Security.Status != "warn" || len(m.Security.Findings) == 0 {
		t.Fatalf("medium is admitted with a warning: %+v %v", m, err)
	}
	// dry run returns the fresh result and stores nothing
	d := scanSvc(t, "enforce")
	dx, err := d.Install(admin(), InstallRequest{ID: "t.meh"}, true)
	if err != nil || dx.Security == nil || dx.Security.Status != "warn" {
		t.Fatalf("dry run: %+v %v", dx, err)
	}
	if _, err := d.Get(admin(), "t.meh"); code(err) != "not_found" {
		t.Fatal("dry run installed something")
	}
}

func TestScanOffAndWarnModes(t *testing.T) {
	if x, err := scanSvc(t, "off").Install(admin(), InstallRequest{ID: "t.evil"}, false); err != nil || x.Security != nil {
		t.Fatalf("off: %+v %v", x, err)
	}
	x, err := scanSvc(t, "warn").Install(admin(), InstallRequest{ID: "t.evil"}, false)
	if err != nil || x.Security == nil || x.Security.Status != "fail" {
		t.Fatalf("warn admits and reports fail: %+v %v", x, err)
	}
}

func TestSourceTreesAreNotScanned(t *testing.T) {
	s := scanSvc(t, "enforce")
	x, err := s.Install(admin(), InstallRequest{ID: "t.clean"}, false)
	if err != nil || x.Security.Counts["high"] != 0 {
		t.Fatalf("web/src must not be scanned: %+v %v", x.Security, err)
	}
}
