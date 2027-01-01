package manifest

import "testing"

// G5.1: activationEvents is a closed list of three event kinds and `*`; anything else, a repeat, too many, or a dot segment is refused at install.
func TestActivationEvents(t *testing.T) {
	mk := func(ev string) []byte {
		return []byte(`{"id":"a.b","version":"1.0.0","engines":{"nebula":"^0.1.0"},"activationEvents":` + ev + `}`)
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
