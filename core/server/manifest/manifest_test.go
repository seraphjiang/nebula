package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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

func TestCatalogHotLoadIsConcurrencySafeAndPerTenant(t *testing.T) {
	c := NewCatalog()
	mk := func(version string) *Entry {
		m, err := Parse([]byte(`{"id":"a.b","version":"` + version + `","engines":{"nebula":"^0.1.0"}}`))
		if err != nil {
			t.Fatal(err)
		}
		return &Entry{Manifest: m, Dir: "/x/" + version, Rev: version + "-d"}
	}
	if err := c.Put(&Entry{}); err == nil {
		t.Fatal("empty entry accepted")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				e := mk("1.0." + strconv.Itoa(j%5))
				_ = c.Put(e)
				c.Assign("t"+strconv.Itoa(i%3), "a.b", e.Rev)
				c.Remove("a.b", "1.0."+strconv.Itoa((j+2)%5)+"-d")
			}
		}(i)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c.ForTenant("t0", "a.b", "1.0.1")
				c.Content("a.b", "1.0.2-d")
				c.All()
			}
		}()
	}
	wg.Wait()

	c = NewCatalog()
	e1, e2 := mk("1.0.0"), mk("2.0.0")
	_ = c.Put(e1)
	_ = c.Put(e2)
	c.Assign("A", "a.b", e2.Rev)
	c.Assign("B", "a.b", e1.Rev)
	if e, ok := c.ForTenant("A", "a.b", "2.0.0"); !ok || e != e2 {
		t.Fatal("A should run 2.0.0")
	}
	if _, ok := c.ForTenant("A", "a.b", "1.0.0"); ok {
		t.Fatal("A must not resolve a version it does not run")
	}
	if e, ok := c.ForTenant("B", "a.b", "1.0.0"); !ok || e != e1 {
		t.Fatal("B should run 1.0.0")
	}
	if _, ok := c.ForTenant("C", "a.b", "1.0.0"); ok {
		t.Fatal("store content must not leak to an unassigned tenant")
	}
	if len(c.All()) != 0 {
		t.Fatal("store content must not appear as a local-registry entry")
	}
	c.Remove("a.b", e2.Rev)
	if _, ok := c.ForTenant("A", "a.b", "2.0.0"); ok {
		t.Fatal("removed content still resolves")
	}
}

func TestDatasourceTypesContribution(t *testing.T) {
	ok := `{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"datasourceTypes":[
	  {"id":"acme-db","label":"Acme","configSchema":{"type":"object"},"credentialSchema":{"type":"object"},"capabilities":["logs","metrics"],"queryLanguages":["sql"],"testConnection":false}]}}`
	m, err := Parse([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	dt := m.Contributes.DatasourceTypes
	if len(dt) != 1 || dt[0].ID != "acme-db" || dt[0].QueryLanguages[0] != "sql" || dt[0].TestConnection == nil || *dt[0].TestConnection {
		t.Fatalf("%+v", dt)
	}
	bad := map[string]string{
		"old string form":    `["acme-db"]`,
		"no label":           `[{"id":"a","configSchema":{}}]`,
		"no configSchema":    `[{"id":"a","label":"A"}]`,
		"upper case id":      `[{"id":"Acme","label":"A","configSchema":{}}]`,
		"path in id":         `[{"id":"a/b","label":"A","configSchema":{}}]`,
		"unknown field":      `[{"id":"a","label":"A","configSchema":{},"x":1}]`,
		"unknown capability": `[{"id":"a","label":"A","configSchema":{},"capabilities":["root"]}]`,
		"schema not object":  `[{"id":"a","label":"A","configSchema":"x"}]`,
	}
	for name, types := range bad {
		raw := `{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"datasourceTypes":` + types + `}}`
		if _, err := Parse([]byte(raw)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

const gEng = `"engines":{"nebula":"^0.1.0"}`

func TestGraphFieldsParse(t *testing.T) {
	raw := `{"id":"a.owner","version":"1.2.0",` + gEng + `,
	 "dependencies":[{"id":"a.base","range":"^1.0.0","api":">=1","points":{"base.thing":"^1"},"optional":true}],
	 "provides":{"apiVersion":"1.1.0","points":[{"id":"owner.thing","version":"1.0.0","schema":{"type":"object","required":["id"]}}]},
	 "contributes":{"points":{"base.thing":[{"id":"x"}]}}}`
	m, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Dependencies) != 1 || !m.Dependencies[0].Optional || m.Dependencies[0].Range != "^1.0.0" || m.Dependencies[0].Points["base.thing"] != "^1" {
		t.Errorf("dependencies = %+v", m.Dependencies)
	}
	if m.Provides.APIVersion != "1.1.0" || len(m.Provides.Points) != 1 || m.Provides.Points[0].ID != "owner.thing" {
		t.Errorf("provides = %+v", m.Provides)
	}
	if len(m.Contributes.Points["base.thing"]) != 1 {
		t.Errorf("contributes.points = %+v", m.Contributes.Points)
	}
}

func TestGraphFieldsRejected(t *testing.T) {
	bad := map[string]string{
		"old map form":           `"dependencies":{"a.base":"^1"}`,
		"self dependency":        `"dependencies":[{"id":"a.me"}]`,
		"duplicate dependency":   `"dependencies":[{"id":"a.base"},{"id":"a.base"}]`,
		"bad range":              `"dependencies":[{"id":"a.base","range":"^"}]`,
		"bad api range":          `"dependencies":[{"id":"a.base","api":"1.x.3"}]`,
		"bad point range":        `"dependencies":[{"id":"a.base","points":{"x.y":"nope"}}]`,
		"bad apiVersion":         `"provides":{"apiVersion":"1.0"}`,
		"point without schema":   `"provides":{"points":[{"id":"a.pt","version":"1.0.0"}]}`,
		"bad point id":           `"provides":{"points":[{"id":"Upper","version":"1.0.0","schema":{}}]}`,
		"bad point version":      `"provides":{"points":[{"id":"a.pt","version":"v","schema":{}}]}`,
		"duplicate point":        `"provides":{"points":[{"id":"a.pt","version":"1.0.0","schema":{}},{"id":"a.pt","version":"1.0.0","schema":{}}]}`,
		"uncompilable schema":    `"provides":{"points":[{"id":"a.pt","version":"1.0.0","schema":{"type":"nonsense"}}]}`,
		"contribution not obj":   `"contributes":{"points":{"a.pt":["x"]}}`,
		"contribution bad id":    `"contributes":{"points":{"Bad":[{}]}}`,
		"unknown provides key":   `"provides":{"nope":1}`,
		"unknown dependency key": `"dependencies":[{"id":"a.base","nope":1}]`,
	}
	for name, frag := range bad {
		if _, err := Parse([]byte(`{"id":"a.me","version":"1.0.0",` + gEng + `,` + frag + `}`)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVisualizationContributions(t *testing.T) {
	mk := func(viz string) []byte {
		return []byte(`{"id":"x.pack","version":"1.0.0","engines":{"nebula":"^0.1.0","viz":"^1.0.0"},"permissions":["viz:render"],"contributes":{"visualizations":[` + viz + `]}}`)
	}
	ok := `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","optionsSchema":{"type":"object","properties":{"donut":{"type":"boolean"}}},"engines":{"viz":"^1.0.0"}}`
	m, err := Parse(mk(ok))
	if err != nil || len(m.Contributes.Visualizations) != 1 || m.Contributes.Visualizations[0].Engines.Viz != "^1.0.0" {
		t.Fatalf("%+v %v", m, err)
	}
	huge := `{"id":"x.viz.big","version":"1.0.0","title":"Big","optionsSchema":{"description":"` + strings.Repeat("a", MaxVizSchemaBytes) + `"}}`
	for name, body := range map[string]string{
		"duplicate id":         ok + "," + ok,
		"bad version":          `{"id":"x.viz.pie","version":"one","title":"Pie"}`,
		"bad engines range":    `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","engines":{"viz":"^^"}}`,
		"schema too big":       huge,
		"schema not compiling": `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","optionsSchema":{"type":"nonsense"}}`,
		"unknown field":        `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","code":"x"}`,
		"upper case id":        `{"id":"X.Viz","version":"1.0.0","title":"Pie"}`,
		"id too long":          `{"id":"x.` + strings.Repeat("a", 100) + `","version":"1.0.0","title":"Pie"}`,
		"empty title":          `{"id":"x.viz.pie","version":"1.0.0","title":""}`,
		"long title":           `{"id":"x.viz.pie","version":"1.0.0","title":"` + strings.Repeat("t", 81) + `"}`,
		"too many aliases":     `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","aliases":[` + manyAliases(33) + `]}`,
		"alias equals own id":  `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","aliases":["x.viz.pie"]}`,
		"alias is a sibling":   ok + `,{"id":"x.viz.two","version":"1.0.0","title":"Two","aliases":["x.viz.pie"]}`,
		"alias twice":          `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","aliases":["osd:a"]},{"id":"x.viz.two","version":"1.0.0","title":"Two","aliases":["osd:a"]}`,
		"alias bad chars":      `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","aliases":["../etc"]}`,
		"preview dot dot":      `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","preview":"../secret.svg"}`,
		"preview scheme":       `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","preview":"https://x/y.svg"}`,
		"preview absolute":     `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","preview":"/etc/passwd"}`,
		"unknown capability":   `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","capabilities":["fly"]}`,
		"unknown interaction":  `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","interactions":["fly"]}`,
		"too many accepts":     `{"id":"x.viz.pie","version":"1.0.0","title":"Pie","accepts":[` + strings.TrimSuffix(strings.Repeat(`{"shape":"table"},`, 9), ",") + `]}`,
	} {
		if _, err := Parse(mk(body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestVisualizationPackMustRequestVizRender(t *testing.T) {
	raw := `{"id":"x.pack","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"visualizations":[{"id":"x.viz.pie","version":"1.0.0","title":"Pie"}]}}`
	_, err := Parse([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "viz:render") {
		t.Fatalf("a pack without viz:render was accepted: %v", err)
	}
	if _, err := Parse([]byte(strings.Replace(raw, `"contributes"`, `"permissions":["viz:render"],"contributes"`, 1))); err != nil {
		t.Fatal(err)
	}
	// A pack without visualizations does not need it.
	if _, err := Parse([]byte(`{"id":"x.plain","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`)); err != nil {
		t.Fatal(err)
	}
}

func TestSchemaCompilationDeniesExternalLoaders(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret.json")
	if err := os.WriteFile(secret, []byte(`{"type":"string","description":"TOPSECRETCONTENT"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, ref := range map[string]string{
		"file":    "file://" + secret,
		"file2":   "file:///etc/hostname",
		"http":    "http://127.0.0.1:1/x.json",
		"https":   "https://example.invalid/x.json",
		"nebula":  "nebula://other.json",
		"relpath": "other.json",
	} {
		_, err := CompilePointSchema(json.RawMessage(`{"type":"object","properties":{"a":{"$ref":"` + ref + `"}}}`))
		if err == nil {
			t.Errorf("%s: $ref %s compiled", name, ref)
			continue
		}
		if strings.Contains(err.Error(), "TOPSECRETCONTENT") {
			t.Errorf("%s: error quotes file content: %v", name, err)
		}
	}
	for name, doc := range map[string]string{
		"schema away": `{"$schema":"https://example.invalid/meta.json","type":"object"}`,
		"id away":     `{"$id":"file:///etc/","properties":{"a":{"$ref":"hostname"}}}`,
	} {
		if _, err := CompilePointSchema(json.RawMessage(doc)); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	if _, err := CompilePointSchema(json.RawMessage(`{"$defs":{"n":{"type":"number"}},"properties":{"a":{"$ref":"#/$defs/n"}}}`)); err != nil {
		t.Errorf("local ref refused: %v", err)
	}
	// Through a manifest too.
	m := `{"id":"x.pack","version":"1.0.0","engines":{"nebula":"^0.1.0"},"permissions":["viz:render"],"contributes":{"visualizations":[{"id":"x.viz.pie","version":"1.0.0","title":"Pie","optionsSchema":{"$ref":"file:///etc/hostname"}}]}}`
	if _, err := Parse([]byte(m)); err == nil {
		t.Error("manifest with a file $ref in optionsSchema was accepted")
	}
}

func manyAliases(n int) string {
	var parts []string
	for i := 0; i < n; i++ {
		parts = append(parts, fmt.Sprintf(`"osd:a%d"`, i))
	}
	return strings.Join(parts, ",")
}

// R108-01: the core. prefix is reserved for the shell: no extension id starts with it, and the message says what to do.
func TestCorePrefixIsReserved(t *testing.T) {
	for _, id := range []string{"core.agent", "core.x-y", "Core.agent", "CORE.agent"} {
		_, err := Parse([]byte(`{"id":"` + id + `","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`))
		if err == nil || !strings.Contains(err.Error(), "reserved for the shell") {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := Parse([]byte(`{"id":"acme.core","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`)); err != nil {
		t.Errorf("a core word later in the id is fine: %v", err)
	}
}

// G6.1: the syntax of `when` is checked on nav, topbar and commands, and a refusal names the entry.
func TestWhenSyntaxIsChecked(t *testing.T) {
	mk := func(contrib string) []byte {
		return []byte(`{"id":"acme.w","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":` + contrib + `}`)
	}
	good := []string{
		`{"nav":[{"id":"a","title":"A","route":"/a","when":"'admin' in user.roles"}]}`,
		`{"topbar":[{"id":"a","title":"A","command":"c","when":"route == '/a' || !selection.kind"}]}`,
		`{"commands":[{"id":"c","title":"C","when":"datasource.type in ['opensearch','prometheus']"}]}`,
	}
	for _, g := range good {
		if _, err := Parse(mk(g)); err != nil {
			t.Errorf("%s: %v", g, err)
		}
	}
	bad := map[string]string{
		`{"nav":[{"id":"a","title":"A","route":"/a","when":"user.name == 'x'"}]}`: "contributes.nav[0].when",
		`{"topbar":[{"id":"a","title":"A","command":"c","when":"route =="}]}`:     "contributes.topbar[0].when",
		`{"commands":[{"id":"c","title":"C","when":"eval('1')"}]}`:                "contributes.commands[0].when",
		`{"commands":[{"id":"c","title":"C","when":5}]}`:                          "when must be text",
	}
	for b, want := range bad {
		_, err := Parse(mk(b))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", b, err, want)
		}
	}
}
