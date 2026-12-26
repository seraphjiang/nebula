package manifest

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, f, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(f), "..", "..", "..")
}

func TestHelloExtLoads(t *testing.T) {
	m, err := Load(filepath.Join(repoRoot(t), "extensions", "hello-ext"))
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "nebula.hello" || m.Web == nil || m.Web.Entry != "web/index.js" {
		t.Errorf("unexpected manifest %+v", m)
	}
}

func TestRejectsInvalid(t *testing.T) {
	bad := map[string]string{
		"missing engines":    `{"id":"a.b","version":"1.0.0"}`,
		"bad id":             `{"id":"NoDots","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`,
		"unknown field":      `{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"x":1}`,
		"bad permission":     `{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["root"]}`,
		"not json":           `{`,
		"wrong type version": `{"id":"a.b","version":1,"engines":{"nebula":"^0.1.0"}}`,
	}
	for name, raw := range bad {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestScanReportsBrokenButKeepsGood(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	_ = os.MkdirAll(good, 0o755)
	_ = os.WriteFile(filepath.Join(good, FileName), []byte(`{"id":"x.good","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`), 0o644)
	broken := filepath.Join(dir, "broken")
	_ = os.MkdirAll(broken, 0o755)
	_ = os.WriteFile(filepath.Join(broken, FileName), []byte(`{"id":"nope"}`), 0o644)
	dup := filepath.Join(dir, "gooddup")
	_ = os.MkdirAll(dup, 0o755)
	_ = os.WriteFile(filepath.Join(dup, FileName), []byte(`{"id":"x.good","version":"2.0.0","engines":{"nebula":"^0.1.0"}}`), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "empty"), 0o755)

	c, errs := Scan(dir)
	if _, ok := c.Get("x.good"); !ok || len(c.All()) != 1 {
		t.Errorf("catalog = %d entries", len(c.All()))
	}
	if len(errs) != 2 {
		t.Errorf("want 2 errors (broken, duplicate), got %v", errs)
	}
}

func TestScanMissingDirIsEmpty(t *testing.T) {
	c, errs := Scan(filepath.Join(t.TempDir(), "nope"))
	if len(errs) != 0 || len(c.All()) != 0 {
		t.Errorf("errs=%v n=%d", errs, len(c.All()))
	}
}
