package migratesvc

import (
	"encoding/json"
	"os"
	"testing"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/builtin"
	_ "nebula.dev/nebula/core/migrate/dashboards/all"
	_ "nebula.dev/nebula/core/migrate/translate/all"
)

// The contributions in extensions/migrate-adapters/nebula.json are the declarative side of the adapters the server
// registers. This keeps the two from drifting apart: every registered adapter is contributed, and nothing else is.
func TestAdapterManifestMatchesRegistry(t *testing.T) {
	reg := migrate.NewRegistry()
	if err := builtin.Register(reg); err != nil {
		t.Fatal(err)
	}
	for _, im := range migrate.Default.Importers(nil) {
		i, _ := migrate.Default.Importer(im.ID, nil)
		_ = reg.RegisterImporter("builtin", i)
	}
	for _, tr := range migrate.Default.Translators(nil) {
		x, _ := migrate.Default.Translator(tr.From, tr.To, nil)
		_ = reg.RegisterTranslator("builtin", x)
	}
	b, err := os.ReadFile("../../../extensions/migrate-adapters/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Contributes struct {
			Points map[string][]map[string]any `json:"points"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	ids := func(point string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, c := range m.Contributes.Points[point] {
			out[c["id"].(string)] = c
		}
		return out
	}
	sigs := func(c map[string]any) string { x, _ := json.Marshal(c["signals"]); return string(x) }
	want := func(s []migrate.Signal) string { x, _ := json.Marshal(s); return string(x) }
	src := ids(migrate.PointSource)
	for _, d := range reg.Sources(nil) {
		c, ok := src[d.ID]
		if !ok || sigs(c) != want(d.Signals) || c["queryLanguage"] != d.QueryLanguage {
			t.Errorf("source %s: manifest %v, registry %+v", d.ID, c, d)
		}
		delete(src, d.ID)
	}
	snk := ids(migrate.PointSink)
	for _, d := range reg.Sinks(nil) {
		if c, ok := snk[d.ID]; !ok || sigs(c) != want(d.Signals) {
			t.Errorf("sink %s: manifest %v", d.ID, c)
		}
		delete(snk, d.ID)
	}
	tr := ids(migrate.PointTranslator)
	for _, d := range reg.Translators(nil) {
		if c, ok := tr[d.ID]; !ok || c["from"] != d.From || c["to"] != d.To {
			t.Errorf("translator %s: manifest %v", d.ID, c)
		}
		delete(tr, d.ID)
	}
	im := ids(migrate.PointDashboardImporter)
	for _, d := range reg.Importers(nil) {
		if c, ok := im[d.ID]; !ok || c["format"] != d.Format {
			t.Errorf("importer %s: manifest %v", d.ID, c)
		}
		delete(im, d.ID)
	}
	for _, left := range []map[string]map[string]any{src, snk, tr, im} {
		for id := range left {
			t.Errorf("manifest contributes %s which is not registered", id)
		}
	}
}
