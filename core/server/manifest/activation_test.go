package manifest

import "testing"

// G5.1: activationEvents is a closed list of three event kinds and `*`; anything else, a repeat, too many, or a dot segment is refused at install.
func TestActivationEvents(t *testing.T) {
	mk := func(ev string) []byte {
		return []byte(`{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"commands":[{"id":"a.b.export","title":"Export"},{"id":"x.other","title":"Other"}]},"activationEvents":` + ev + `}`)
	}
	good := []string{`["*"]`, `["onRoute:/reports"]`, `["onRoute:/reports/:id","onCommand:a.b.export","onDatasourceType:loki"]`, `["onRoute:/a","*"]`}
	for _, g := range good {
		m, err := Parse(mk(g))
		if err != nil {
			t.Errorf("%s: %v", g, err)
		} else if len(m.ActivationEvents) == 0 {
			t.Errorf("%s: not read", g)
		}
	}
	bad := map[string]string{
		"empty":        `[]`,
		"not a list":   `"*"`,
		"unknown kind": `["onTuesday:x"]`,
		"relative":     `["onRoute:reports"]`,
		"root":         `["onRoute:/"]`,
		"double slash": `["onRoute://x"]`,
		"dot segment":  `["onRoute:/a/../b"]`,
		"dot":          `["onRoute:/a/./b"]`,
		"command case": `["onCommand:Bad Id"]`,
		"undeclared":   `["onCommand:a.b.nothing"]`,
		"repeat":       `["onRoute:/a","onRoute:/a"]`,
		"number":       `[1]`,
		"too long":     `["onRoute:/` + string(make([]byte, 0)) + `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]`,
	}
	for name, ev := range bad {
		if _, err := Parse(mk(ev)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	many := `["onCommand:c0"`
	for i := 1; i <= 16; i++ {
		many += `,"onCommand:c` + string(rune('a'+i)) + `"`
	}
	if _, err := Parse(mk(many + `]`)); err == nil {
		t.Error("17 events accepted")
	}
}

// R185-02: a manifest is read leniently (an extension installed before the namespace rule keeps loading); Parse still requires an onCommand id to be declared,
// and the namespace is the install check's job (CheckSurfaceRules, surface_test.go).
func TestActivationCommandNamespace(t *testing.T) {
	raw := func(id string) []byte {
		return []byte(`{"id":"` + id + `","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"commands":[{"id":"dash.new","title":"New"}]},"activationEvents":["onCommand:dash.new"]}`)
	}
	for _, id := range []string{"nebula.dash", "acme.dash"} {
		m, err := Parse(raw(id))
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if (m.CheckSurfaceRules() == nil) != IsReservedID(id) {
			t.Errorf("%s: the install rule must refuse a third party's foreign id and let first party through", id)
		}
	}
}

func TestSurfaces(t *testing.T) {
	m, err := Parse([]byte(`{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"commands":[{"id":"a.b.x","title":"X"}],"nav":[{"id":"n","title":"N","route":"/n"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	c, r := m.Surfaces()
	if len(c) != 1 || c[0] != "a.b.x" || len(r) != 1 || r[0] != "/n" {
		t.Fatalf("%v %v", c, r)
	}
}
