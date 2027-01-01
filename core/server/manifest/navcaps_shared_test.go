package manifest

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type navCapsTable struct {
	ManifestMaxBytes int `json:"manifestMaxBytes"`
	Nav              struct {
		MaxEntries, MaxID, MaxTitle, MaxSection, MaxRoute int
	} `json:"nav"`
}

func loadNavCaps(t *testing.T) navCapsTable {
	t.Helper()
	b, err := os.ReadFile("testdata/nav-caps.json")
	if err != nil {
		t.Fatal(err)
	}
	var tb struct {
		ManifestMaxBytes int `json:"manifestMaxBytes"`
		Nav              struct {
			MaxEntries int `json:"maxEntries"`
			MaxID      int `json:"maxId"`
			MaxTitle   int `json:"maxTitle"`
			MaxSection int `json:"maxSection"`
			MaxRoute   int `json:"maxRoute"`
		} `json:"nav"`
	}
	if err := json.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	var out navCapsTable
	out.ManifestMaxBytes = tb.ManifestMaxBytes
	out.Nav.MaxEntries, out.Nav.MaxID, out.Nav.MaxTitle, out.Nav.MaxSection, out.Nav.MaxRoute = tb.Nav.MaxEntries, tb.Nav.MaxID, tb.Nav.MaxTitle, tb.Nav.MaxSection, tb.Nav.MaxRoute
	return out
}

// R198: the Go constants and the schema agree with the shared table (the shell and the SDK are checked against the same file in tests/unit/nav-caps.test.mjs).
func TestNavCapsMatchSharedTable(t *testing.T) {
	c := loadNavCaps(t)
	for name, pair := range map[string][2]int{
		"manifestMaxBytes": {MaxManifestBytes, c.ManifestMaxBytes}, "maxEntries": {MaxNavEntries, c.Nav.MaxEntries}, "maxId": {MaxNavID, c.Nav.MaxID},
		"maxTitle": {MaxNavTitle, c.Nav.MaxTitle}, "maxSection": {MaxNavSection, c.Nav.MaxSection}, "maxRoute": {MaxNavRoute, c.Nav.MaxRoute},
	} {
		if pair[0] != pair[1] {
			t.Errorf("%s: Go constant %d, table %d", name, pair[0], pair[1])
		}
	}
	sb, err := os.ReadFile("../../../schema/extension.manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var sch struct {
		Properties struct {
			Contributes struct {
				Properties struct {
					Nav struct {
						MaxItems int `json:"maxItems"`
						Items    struct {
							Properties map[string]struct {
								MaxLength int `json:"maxLength"`
							} `json:"properties"`
						} `json:"items"`
					} `json:"nav"`
				} `json:"properties"`
			} `json:"contributes"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(sb, &sch); err != nil {
		t.Fatal(err)
	}
	n := sch.Properties.Contributes.Properties.Nav
	p := n.Items.Properties
	for name, pair := range map[string][2]int{"schema maxItems": {n.MaxItems, c.Nav.MaxEntries}, "schema id": {p["id"].MaxLength, c.Nav.MaxID}, "schema title": {p["title"].MaxLength, c.Nav.MaxTitle},
		"schema section": {p["section"].MaxLength, c.Nav.MaxSection}, "schema route": {p["route"].MaxLength, c.Nav.MaxRoute}} {
		if pair[0] != pair[1] {
			t.Errorf("%s: %d, table %d", name, pair[0], pair[1])
		}
	}
}

// R198-03: the install gate (CheckInstallRules) holds a leniently read manifest to the size and nav caps too; the lenient reader itself still never refuses.
func TestCheckInstallRulesCaps(t *testing.T) {
	c := loadNavCaps(t).Nav
	cases := map[string]string{
		"count":   navRaw(c.MaxEntries+1, 10, 10, 10, 5),
		"title":   navRaw(1, c.MaxTitle+1, 10, 10, 5),
		"section": navRaw(1, 10, c.MaxSection+1, 10, 5),
		"route":   navRaw(1, 10, 10, c.MaxRoute, 5), // "/" + route chars is one over
		"id":      navRaw(1, 10, 10, 10, c.MaxID+1),
		"size":    `{"id":"acme.big","version":"1.0.0","engines":{"nebula":"^0.1.0"},"description":"` + strings.Repeat("x", loadNavCaps(t).ManifestMaxBytes) + `"}`,
	}
	for name, raw := range cases {
		m, err := ParseLenient([]byte(raw))
		if err != nil {
			t.Fatalf("%s: the lenient reader must still load it: %v", name, err)
		}
		if err := m.CheckInstallRules(); err == nil {
			t.Errorf("%s: an over-cap manifest passed the install gate", name)
		}
	}
	ok, err := ParseLenient([]byte(navRaw(c.MaxEntries, c.MaxTitle, c.MaxSection, c.MaxRoute-3, c.MaxID-2)))
	if err != nil {
		t.Fatal(err)
	}
	if err := ok.CheckInstallRules(); err != nil {
		t.Errorf("a manifest at the caps was refused: %v", err)
	}
	// a manifest read strictly passes too
	m, err := Parse([]byte(navRaw(3, 10, 10, 10, 5)))
	if err != nil || m.CheckInstallRules() != nil {
		t.Errorf("strict manifest: %v", err)
	}
}
