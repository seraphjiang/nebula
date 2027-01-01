package manifest

import (
	"strings"
	"testing"
)

// R195-01: an icon name is looked up in the shell's icon table. A name that is also a property of every JavaScript object ("constructor", "__proto__", ...)
// must not reach it, so a new install is refused (the shell also falls back for one already installed: tests/ui/nav-icon-proto.spec.mjs).
var protoNames = []string{"constructor", "toString", "__proto__", "hasOwnProperty", "valueOf", "isPrototypeOf", "propertyIsEnumerable", "toLocaleString", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__"}

func TestIconNamesAreChecked(t *testing.T) {
	mk := func(contrib string, extra ...string) []byte {
		return []byte(`{"id":"acme.ic","version":"1.0.0","engines":{"nebula":"^0.1.0"},` + strings.Join(extra, "") + `"contributes":` + contrib + `}`)
	}
	for _, good := range []string{"grid", "panel-left", "alert-circle", "a1"} {
		for _, c := range []string{
			`{"nav":[{"id":"a","title":"A","route":"/a","icon":"` + good + `"}]}`,
			`{"topbar":[{"id":"a","title":"A","command":"c","icon":"` + good + `"}]}`,
		} {
			if _, err := Parse(mk(c)); err != nil {
				t.Errorf("%s: %v", c, err)
			}
		}
	}
	for _, name := range append(append([]string{}, protoNames...), "Grid", "has space", "a/b", strings.Repeat("a", 33), "1up", "") {
		if name == "" {
			continue // an absent icon is fine
		}
		for _, c := range []string{
			`{"nav":[{"id":"a","title":"A","route":"/a","icon":"` + name + `"}]}`,
			`{"topbar":[{"id":"a","title":"A","command":"c","icon":"` + name + `"}]}`,
			`{"visualizations":[{"id":"acme.v","version":"1.0.0","title":"V","icon":"` + name + `"}]}`,
		} {
			if _, err := Parse(mk(c, `"permissions":["viz:render"],`)); err == nil || !strings.Contains(err.Error(), "icon") {
				t.Errorf("icon %q: got %v, want a refusal that names icon (%s)", name, err, c)
			}
		}
	}
}

// A framed (sandboxed) extension's manifest reaches the shell's nav too.
func TestFramedNavIconIsChecked(t *testing.T) {
	for _, name := range protoNames {
		raw := mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page","icon":"`+name+`"}]}`, "")
		if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), "icon") {
			t.Errorf("framed nav icon %q: got %v", name, err)
		}
	}
}

// An extension installed before this rule keeps loading: the name check is an install rule (the same switch as the name-authority check).
func TestInstalledManifestWithUnknownIconStillLoads(t *testing.T) {
	raw := []byte(`{"id":"acme.ic","version":"1.0.0","engines":{"nebula":"^0.1.0"},"contributes":{"nav":[{"id":"a","title":"A","route":"/a","icon":"constructor"}]}}`)
	if _, err := parse(raw, false); err != nil {
		t.Errorf("an installed manifest must still load: %v", err)
	}
}
