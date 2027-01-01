package manifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type surfaceTable struct {
	Canon     [][2]string `json:"canon"`
	Namespace [][3]any    `json:"namespace"`
	Clean     [][2]any    `json:"clean"`
	Under     [][3]any    `json:"under"`
	Overlap   [][3]any    `json:"overlap"`
	Owner     [][3]any    `json:"owner"`
	Slug      [][2]string `json:"slug"`
	Reserved  [][2]any    `json:"reserved"`
}

func loadSurfaceTable(t *testing.T) surfaceTable {
	t.Helper()
	b, err := os.ReadFile("testdata/surface-canon.json")
	if err != nil {
		t.Fatal(err)
	}
	var tb surfaceTable
	if err := json.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	return tb
}

// R185-01/02: the shared table (the TypeScript twin reads the same file).
func TestSurfaceTable(t *testing.T) {
	tb := loadSurfaceTable(t)
	for _, c := range tb.Canon {
		if got := CanonRoute(c[0]); got != c[1] {
			t.Errorf("CanonRoute(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	for _, c := range tb.Namespace {
		if got := InNamespace(c[0].(string), c[1].(string)); got != c[2].(bool) {
			t.Errorf("InNamespace(%v, %v) = %v", c[0], c[1], got)
		}
	}
	for _, c := range tb.Clean {
		if got := RouteClean(c[0].(string)); got != c[1].(bool) {
			t.Errorf("RouteClean(%q) = %v", c[0], got)
		}
	}
	for _, c := range tb.Under {
		if got := RouteUnder(CanonRoute(c[0].(string)), CanonRoute(c[1].(string))); got != c[2].(bool) {
			t.Errorf("RouteUnder(%v, %v) = %v", c[0], c[1], got)
		}
	}
}

func TestSurfaceTableOverlapAndOwner(t *testing.T) {
	tb := loadSurfaceTable(t)
	for _, c := range tb.Reserved {
		if got := ReservedNamespace(c[0].(string)); got != c[1].(bool) {
			t.Errorf("ReservedNamespace(%q) = %v", c[0], got)
		}
	}
	for _, c := range tb.Slug {
		if got := Slug(c[0]); got != c[1] {
			t.Errorf("Slug(%q) = %q, want %q", c[0], got, c[1])
		}
	}
	for _, c := range tb.Overlap {
		if got := RoutesOverlap(c[0].(string), c[1].(string)); got != c[2].(bool) {
			t.Errorf("RoutesOverlap(%v, %v) = %v", c[0], c[1], got)
		}
		if got := RoutesOverlap(c[1].(string), c[0].(string)); got != c[2].(bool) {
			t.Errorf("RoutesOverlap(%v, %v) = %v (reversed)", c[1], c[0], got)
		}
	}
	for _, c := range tb.Owner {
		var ids []string
		for _, x := range c[1].([]any) {
			ids = append(ids, x.(string))
		}
		if got := Owner(c[0].(string), ids); got != c[2].(string) {
			t.Errorf("Owner(%v, %v) = %q", c[0], ids, got)
		}
	}
}

func surfaceManifest(t *testing.T, id, body string) *Manifest {
	t.Helper()
	raw := `{"id":"` + id + `","name":"N","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}` + body + `}`
	m, err := Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSurfacesAreCanonical(t *testing.T) {
	m := surfaceManifest(t, "acme.reports", `,"contributes":{"nav":[{"id":"n","title":"N","route":"//Reports/:Id/"}]}`)
	if _, r := m.Surfaces(); len(r) != 1 || r[0] != "/reports/:" {
		t.Fatalf("%v", r)
	}
}

func navWith(id, r string) string { return `{"id":"` + id + `","title":"N","route":"` + r + `"}` }

func TestCheckSurfaceRules(t *testing.T) {
	nav := func(r string) string { return `{"id":"n","title":"N","route":"` + r + `"}` }
	cases := []struct {
		name, id, body string
		ok             bool
	}{
		{"own namespace", "acme.rep", `,"contributes":{"commands":[{"id":"acme.rep.go","title":"Go"}],"nav":[` + nav("/rep") + `]}`, true},
		{"id itself", "acme.rep", `,"contributes":{"commands":[{"id":"acme.rep","title":"Go"}]}`, true},
		{"string prefix only", "acme.rep", `,"contributes":{"commands":[{"id":"acme.reports.export","title":"Go"}]}`, false},
		{"another namespace", "acme.pa", `,"contributes":{"commands":[{"id":"acme.reports.other","title":"Go"}]}`, false},
		{"first party exempt", "nebula.dashboards", `,"contributes":{"commands":[{"id":"nebula.dashboards.new","title":"Go"},{"id":"other.x","title":"Go"}]}`, true},
		{"dot segment", "acme.rep", `,"contributes":{"nav":[` + nav("/x/../reports/:id") + `]}`, false},
		{"query", "acme.rep", `,"contributes":{"nav":[` + nav("/x?a=1") + `]}`, false},
		{"space", "acme.rep", `,"contributes":{"nav":[` + nav("/x y") + `]}`, false},
		{"onRoute on own page", "acme.rep", `,"contributes":{"nav":[` + nav("/rep") + `]},"activationEvents":["onRoute:/rep/x"]`, true},
		{"onRoute on someone else's page", "acme.rep", `,"contributes":{"nav":[` + nav("/rep") + `]},"activationEvents":["onRoute:/dashboards"]`, false},
		{"onRoute above own page", "acme.rep", `,"contributes":{"nav":[` + nav("/rep/x") + `]},"activationEvents":["onRoute:/rep"]`, false},
		{"reserved nav id", "acme.rep", `,"contributes":{"nav":[` + navWith("nebula.future.nav", "/rep") + `]}`, false},
		{"reserved nav id core", "acme.rep", `,"contributes":{"nav":[` + navWith("core.x", "/rep") + `]}`, false},
		{"not a reserved namespace", "acme.rep", `,"contributes":{"nav":[` + navWith("nebulax.a", "/rep") + `]}`, true},
		{"routes list", "acme.rep", `,"contributes":{"nav":[` + nav("/rep") + `],"routes":["/rep/x/:id"]}`, true},
		{"routes list not plain", "acme.rep", `,"contributes":{"nav":[` + nav("/rep") + `],"routes":["/rep/../x"]}`, false},
		{"root page", "acme.rep", `,"contributes":{"nav":[` + nav("/") + `]}`, false},
		{"pattern characters", "acme.rep", `,"contributes":{"nav":[` + nav("/rep/{id}") + `]}`, false},
		{"root page first party", "nebula.rep", `,"contributes":{"nav":[` + nav("/") + `]}`, true},
		{"onRoute with other param name", "acme.rep", `,"contributes":{"nav":[` + nav("/rep/:id") + `]},"activationEvents":["onRoute:/rep/:a/x"]`, true},
	}
	for _, c := range cases {
		m := surfaceManifest(t, c.id, c.body)
		if err := m.CheckSurfaceRules(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// Every bundled extension (and every fixture manifest under extensions/) passes the install rules, or the rule is wrong.
func TestBundledExtensionsPassTheSurfaceRules(t *testing.T) {
	files, _ := filepath.Glob("../../../extensions/*/nebula.json")
	if len(files) < 10 {
		t.Fatalf("found only %d bundled manifests", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m, err := Parse(b)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if err := m.CheckSurfaceRules(); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

// A framed page's commands are keyed "<extension>/<command>" by the shell: their ids are free and cannot clash, so the namespace rule does not apply to them.
func TestFramedPageCommandsAreNotInTheNamespaceRule(t *testing.T) {
	m := surfaceManifest(t, "acme.framed", `,"contributes":{"commands":[{"id":"free.id","title":"Go"}],"nav":[{"id":"n","title":"N","route":"/framed"}]}`)
	m.Raw = []byte(`{"id":"acme.framed","web":{"entry":"web/index.js","isolation":"iframe"},"contributes":{"commands":[{"id":"free.id","title":"Go"}],"nav":[{"id":"n","title":"N","route":"/framed"}]}}`)
	if c, _ := m.Surfaces(); len(c) != 0 {
		t.Errorf("framed commands listed as surfaces: %v", c)
	}
	if err := m.CheckSurfaceRules(); err != nil {
		t.Error(err)
	}
}

// R186-04: one verdict for a framed page. Surfaces() lists no commands exactly when PageFrameJSON says framed (also for a manifest with upper case keys, which
// the JSON reader matches case-insensitively but a map key would not).
func TestFramedVerdictAndSurfacesAgree(t *testing.T) {
	b, err := os.ReadFile("testdata/pageframe.json")
	if err != nil {
		t.Fatal(err)
	}
	var tb struct {
		Cases []struct {
			Framed bool            `json:"framed"`
			Raw    json.RawMessage `json:"raw"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	for i, c := range tb.Cases {
		if got := PageFrameJSON(c.Raw); got != c.Framed {
			t.Errorf("case %d: PageFrameJSON = %v", i, got)
		}
		m := &Manifest{Raw: c.Raw}
		cmds, _ := m.Surfaces()
		if (len(cmds) == 0) != c.Framed {
			t.Errorf("case %d: Surfaces lists %v commands for a manifest with framed=%v", i, cmds, c.Framed)
		}
	}
}

// R188-02: contributes.routes are pages like nav routes: they are surfaces (held against other extensions' pages) and the onRoute tie accepts them.
func TestContributesRoutesAreSurfaces(t *testing.T) {
	m := surfaceManifest(t, "acme.rep", `,"contributes":{"nav":[{"id":"n","title":"N","route":"/rep"}],"routes":["//Rep/Detail/:Id/"]},"activationEvents":["onRoute:/rep/detail/:x"]`)
	if _, r := m.Surfaces(); len(r) != 2 || r[1] != "/rep/detail/:" {
		t.Fatalf("%v", r)
	}
	if err := m.CheckSurfaceRules(); err != nil {
		t.Fatal(err)
	}
}
