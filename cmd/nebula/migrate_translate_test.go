package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateQueriesTranslate(t *testing.T) {
	var out, errb bytes.Buffer
	code := runMigrate([]string{"queries", "translate", "--from", "spl", "--to", "ppl", "--hint", "index=otel-logs", "--query", "index=main error | stats count by host"}, &out, &errb)
	if code != 0 || !strings.Contains(out.String(), "stats count()") {
		t.Fatalf("code %d out %q err %q", code, out.String(), errb.String())
	}
	out.Reset()
	errb.Reset()
	code = runMigrate([]string{"queries", "translate", "--from", "spl", "--to", "ppl", "--query", "search x | lookup a b"}, &out, &errb)
	if code != 3 || !strings.Contains(errb.String(), "unsupported") {
		t.Fatalf("partial: code %d err %q", code, errb.String())
	}
	if code = runMigrate([]string{"queries", "translate", "--to", "ppl", "--query", "x"}, &out, &errb); code != 2 {
		t.Fatalf("missing --from code %d", code)
	}
	if code = runMigrate([]string{"queries", "translate", "--from", "nope", "--query", "x"}, &out, &errb); code != 1 {
		t.Fatalf("unknown language code %d", code)
	}
}

func TestMigrateDashboardsImport(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "g.json")
	src := `{"title":"T","uid":"u","panels":[{"id":1,"type":"stat","title":"p","gridPos":{"x":0,"y":0,"w":6,"h":4},"datasource":{"type":"prometheus","uid":"p"},"targets":[{"expr":"up{job=\"a\"}"}]}]}`
	if err := os.WriteFile(in, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	outf := filepath.Join(dir, "d.json")
	var out, errb bytes.Buffer
	code := runMigrate([]string{"dashboards", "import", "--from", "grafana", "--file", in, "--out", outf}, &out, &errb)
	if code != 0 {
		t.Fatalf("code %d err %q", code, errb.String())
	}
	b, _ := os.ReadFile(outf)
	var arr []struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(b, &arr); err != nil || len(arr) != 1 || arr[0].Kind != "nebula.dashboard" {
		t.Fatalf("output %s err %v", b, err)
	}
	if !strings.Contains(out.String(), "converted") {
		t.Fatalf("report %q", out.String())
	}
	if code = runMigrate([]string{"dashboards", "import", "--from", "bogus", "--file", in}, &out, &errb); code != 2 {
		t.Fatalf("bad from code %d", code)
	}
}
