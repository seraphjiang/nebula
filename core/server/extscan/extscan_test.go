package extscan

import (
	"context"
	"fmt"
	"nebula.dev/nebula/core/server/manifest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/core/secscan"
	"nebula.dev/nebula/core/server/tenant"
)

func ctxOf(tn string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u", Scopes: []string{"admin"}})
}

func open(t *testing.T, mode string) *Service {
	t.Helper()
	s, err := Open(Config{Mode: mode})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func in(code string) Input {
	return Input{ID: "a.b", Version: "1.0.0", Digest: "d1", Files: map[string][]byte{"web/index.js": []byte(code)}}
}

func TestModes(t *testing.T) {
	if _, err := Open(Config{Mode: "strict"}); err == nil {
		t.Fatal("unknown mode must be refused")
	}
	if sum := open(t, "off").Scan(in("eval(1)")); sum.Status != "skipped" {
		t.Fatalf("%+v", sum)
	}
	_, err := open(t, "enforce").Admit(context.Background(), in("eval(1)"))
	if err == nil || !strings.Contains(err.Error(), "JS-EVAL") {
		t.Fatalf("enforce must refuse and name the rule: %v", err)
	}
	sum, err := open(t, "warn").Admit(context.Background(), in("eval(1)"))
	if err != nil || sum.Status != "fail" {
		t.Fatalf("warn admits: %+v %v", sum, err)
	}
	sum, err = open(t, "enforce").Admit(context.Background(), in("export default 1"))
	if err != nil || sum.Status != "pass" || sum.Counts == nil || sum.Findings == nil {
		t.Fatalf("%+v %v", sum, err)
	}
}

func TestFirstPartyAllowlistOnlyForFirstParty(t *testing.T) {
	s := open(t, "enforce")
	files := map[string][]byte{"web/index.js": []byte(`const dev = document.cookie.includes("nebula-dev=1")`)}
	third := Input{ID: "nebula.devtools", Version: "1", Files: files}
	if _, err := s.Admit(context.Background(), third); err == nil {
		t.Fatal("an upload that claims a first-party id must not get the built-in allowlist")
	}
	first := third
	first.FirstParty = true
	if _, err := s.Admit(context.Background(), first); err != nil {
		t.Fatalf("the shipped devtools extension is allowlisted: %v", err)
	}
	other := first
	other.ID = "evil.ext"
	if _, err := s.Admit(context.Background(), other); err == nil {
		t.Fatal("the built-in entry names nebula.devtools only")
	}
}

func TestRecordGetTenantScopedAndDigest(t *testing.T) {
	s := open(t, "enforce")
	sum := s.Scan(in("export default 1"))
	if err := s.Record(ctxOf("A"), "a.b", "1.0.0", "d1", sum); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Get(ctxOf("A"), "a.b", "1.0.0", "d1"); !ok {
		t.Fatal("stored")
	}
	if _, ok := s.Get(ctxOf("B"), "a.b", "1.0.0", "d1"); ok {
		t.Fatal("other tenant sees it")
	}
	if _, ok := s.Get(ctxOf("A"), "a.b", "1.0.0", "other-digest"); ok {
		t.Fatal("a different digest is a different package")
	}
	s.Forget("A", "a.b")
	if _, ok := s.Get(ctxOf("A"), "a.b", "1.0.0", "d1"); ok {
		t.Fatal("forget")
	}
}

func TestCurrentRescansOnlyWhenStale(t *testing.T) {
	s := open(t, "enforce")
	ctx := ctxOf("A")
	loads := 0
	load := func() (map[string][]byte, error) { loads++; return in("localStorage.x").Files, nil }
	if got := s.Current(ctx, "a.b", "1.0.0", "d1", false, nil); got != nil {
		t.Fatal("no stored result and no loader: nothing")
	}
	got := s.Current(ctx, "a.b", "1.0.0", "d1", false, load)
	if got == nil || got.Status != "warn" || loads != 1 {
		t.Fatalf("first read scans: %+v loads=%d", got, loads)
	}
	s.Current(ctx, "a.b", "1.0.0", "d1", false, load)
	if loads != 1 {
		t.Fatal("a current result must not be scanned again")
	}
	got.RulesVersion = "old"
	_ = s.Record(ctx, "a.b", "1.0.0", "d1", *got)
	s.Current(ctx, "a.b", "1.0.0", "d1", false, load)
	if loads != 2 {
		t.Fatal("a stale result must be scanned again")
	}
	if cur, _ := s.Get(ctx, "a.b", "1.0.0", "d1"); cur.RulesVersion != secscan.RulesVersion() {
		t.Fatal("rescan must store the new rules version")
	}
}

func TestLoadDirSkipsSourceAndDependencies(t *testing.T) {
	d := t.TempDir()
	for p, c := range map[string]string{"nebula.json": "{}", "web/index.js": "a", "web/src/a.ts": "eval", "node_modules/x/i.js": "eval", "server/src/m.go": "x", "server/ext.wasm": "\x00asm"} {
		os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		os.WriteFile(filepath.Join(d, p), []byte(c), 0o644)
	}
	files, err := LoadDir(d, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(Names(files), ","); got != "nebula.json,server/ext.wasm,web/index.js" {
		t.Fatalf("got %s", got)
	}
	os.MkdirAll(filepath.Join(d, "test"), 0o755)
	os.WriteFile(filepath.Join(d, "test", "a.spec.tsx"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(d, "web", "b.test.js"), []byte("x"), 0o644)
	strict, _ := LoadDir(d, false)
	dev, _ := LoadDir(d, true)
	if len(strict) != len(dev)+2 {
		t.Fatalf("a package is scanned whole, the operator's own catalog skips tests: strict %v dev %v", Names(strict), Names(dev))
	}
}

// R143-04: a package whose server.limits are above the host ceiling is refused at admission with a plain message, in every scan mode, and
// an operator-raised ceiling admits it.
func TestAdmitRefusesServerLimitsAboveTheCeiling(t *testing.T) {
	pkg := func(mem, to int) Input {
		js := fmt.Sprintf(`{"id":"a.b","version":"1.0.0","server":{"wasm":"s.wasm","limits":{"memoryMb":%d,"timeoutMs":%d}}}`, mem, to)
		return Input{ID: "a.b", Version: "1.0.0", Digest: "d1", Files: map[string][]byte{"nebula.json": []byte(js)}}
	}
	for _, mode := range []string{"enforce", "warn", "off"} {
		s := open(t, mode)
		_, err := s.Admit(context.Background(), pkg(4095, 3600000))
		if err == nil || !strings.Contains(err.Error(), "wasm.max_memory_mb") || !strings.Contains(err.Error(), "wasm.max_timeout") {
			t.Errorf("%s: want a refusal naming the settings, got %v", mode, err)
		}
		if _, err := s.Admit(context.Background(), pkg(256, 30000)); err != nil {
			t.Errorf("%s: at the ceiling is accepted: %v", mode, err)
		}
	}
	raised, err := Open(Config{Mode: "enforce", Ceilings: manifest.ServerCeilings{MemoryMb: 1024, TimeoutMs: 120000}})
	if err != nil {
		t.Fatal(err)
	}
	defer raised.Close()
	if _, err := raised.Admit(context.Background(), pkg(1024, 120000)); err != nil {
		t.Errorf("the raised ceiling is honoured: %v", err)
	}
	if _, err := raised.Admit(context.Background(), pkg(1025, 1000)); err == nil {
		t.Error("above the raised ceiling is refused")
	}
}
