package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtNewVizScaffold(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pack")
	var out bytes.Buffer
	if err := runExt([]string{"new", dir, "--kind", "viz", "--id", "acme.viz-flow", "--types", "sankey,state-timeline"}, &out); err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID          string   `json:"id"`
		Permissions []string `json:"permissions"`
		Engines     map[string]string
		Contributes struct {
			Visualizations []struct {
				ID, Version, Preview string
				Engines              map[string]string
				OptionsSchema        map[string]any
			}
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "nebula.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "acme.viz-flow" || len(m.Permissions) != 1 || m.Permissions[0] != "viz:render" || m.Engines["viz"] != "^1.0.0" {
		t.Fatalf("manifest %+v", m)
	}
	if len(m.Contributes.Visualizations) != 2 || m.Contributes.Visualizations[1].ID != "acme.viz.state-timeline" || m.Contributes.Visualizations[1].OptionsSchema == nil {
		t.Fatalf("visualizations %+v", m.Contributes.Visualizations)
	}
	for _, p := range []string{"src/sankey/index.ts", "src/state-timeline/options.schema.json", "src/state-timeline/preview.png", "fixtures/acme.viz.sankey/table.frame.json",
		"scripts/build.mjs", "test/conform.test.mjs", ".github/workflows/ci.yml", ".gitignore", "package.json", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	idx, _ := os.ReadFile(filepath.Join(dir, "src/index.ts"))
	if !strings.Contains(string(idx), `register("acme.viz.sankey", t0)`) || !strings.Contains(string(idx), `./state-timeline/index`) {
		t.Fatalf("index.ts:\n%s", idx)
	}
	// no placeholder survives anywhere
	filepath.Walk(dir, func(p string, fi os.FileInfo, _ error) error {
		if fi.IsDir() {
			return nil
		}
		if c, _ := os.ReadFile(p); strings.Contains(string(c), "__PACK__") || strings.Contains(string(c), "__TYPE") || strings.Contains(string(c), "__TITLE__") || strings.Contains(string(c), "__NS__") || strings.Contains(p, "__") {
			t.Errorf("placeholder left in %s", p)
		}
		return nil
	})
	// never overwrites
	if err := runExt([]string{"new", dir, "--kind", "viz", "--id", "acme.viz-flow"}, &out); err == nil || !strings.Contains(err.Error(), "never overwrites") {
		t.Fatalf("second run: %v", err)
	}
}

func TestExtNewVizRefusals(t *testing.T) {
	d := t.TempDir()
	var out bytes.Buffer
	for name, args := range map[string][]string{
		"no kind":      {"new", filepath.Join(d, "a"), "--id", "acme.viz-a"},
		"other kind":   {"new", filepath.Join(d, "a"), "--kind", "page", "--id", "acme.viz-a"},
		"bad id":       {"new", filepath.Join(d, "a"), "--kind", "viz", "--id", "Acme"},
		"no dot":       {"new", filepath.Join(d, "a"), "--kind", "viz", "--id", "acme"},
		"bad type":     {"new", filepath.Join(d, "a"), "--kind", "viz", "--id", "acme.viz-a", "--types", "Pie"},
		"path in type": {"new", filepath.Join(d, "a"), "--kind", "viz", "--id", "acme.viz-a", "--types", "../x"},
		"duplicate":    {"new", filepath.Join(d, "a"), "--kind", "viz", "--id", "acme.viz-a", "--types", "a,a"},
		"no dir":       {"new", "--kind", "viz", "--id", "acme.viz-a"},
	} {
		if err := runExt(args, &out); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ents, _ := os.ReadDir(d); len(ents) != 0 {
		t.Errorf("a refused run wrote files: %v", ents)
	}
}
