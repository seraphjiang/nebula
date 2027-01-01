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
		"not its own":  `["onCommand:x.other"]`,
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

// R184-01: a first-party (reserved) id may name a command outside its own id, a third party may not; neither may name one it does not declare.
func TestActivationCommandNamespace(t *testing.T) {
	raw := func(id string) []byte {
		return []byte(`{"id":"` + id + `","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"commands":[{"id":"dash.new","title":"New"}]},"activationEvents":["onCommand:dash.new"]}`)
	}
	if _, err := Parse(raw("nebula.dash")); err != nil {
		t.Errorf("a first-party id: %v", err)
	}
	if _, err := Parse(raw("acme.dash")); err == nil {
		t.Error("a third party named a command outside its own id")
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
