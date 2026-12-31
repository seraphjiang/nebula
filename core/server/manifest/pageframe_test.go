package manifest

import (
	"strings"
	"testing"
)

func mkPage(web, contributes, extra string) []byte {
	return []byte(`{"id":"acme.page","version":"1.0.0","engines":{"nebula":"^0.1.0"},` + extra + `"web":` + web + `,"contributes":` + contributes + `}`)
}

const (
	webFrame = `{"entry":"web/index.js","isolation":"iframe"}`
	navOnly  = `{"nav":[{"id":"p","title":"P","route":"/p"}]}`
)

// G3.1: the server decides which extensions run their pages in a sandboxed frame.
func TestPageFrameVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		raw  []byte
		want bool
	}{
		"iframe and nav only":     {mkPage(webFrame, navOnly, ""), true},
		"shadow":                  {mkPage(`{"entry":"web/index.js","isolation":"shadow"}`, navOnly, ""), false},
		"no isolation":            {mkPage(`{"entry":"web/index.js"}`, navOnly, ""), false},
		"no entry":                {mkPage(`{"isolation":"iframe"}`, navOnly, ""), false},
		"nav and a command":       {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/p"}],"commands":[{"id":"c","title":"C"}]}`, ""), false},
		"nav and a topbar item":   {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/p"}],"topbar":[]}`, ""), false},
		"nav and visualizations":  {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/p"}],"visualizations":[]}`, ""), false},
		"no nav at all":           {mkPage(webFrame, `{}`, ""), false},
		"owns an extension point": {[]byte(`{"id":"acme.page","version":"1.0.0","web":` + webFrame + `,"contributes":` + navOnly + `,"provides":{"points":[{"id":"x"}]}}`), false},
		"unparseable":             {[]byte(`{`), false},
	} {
		if got := PageFrameJSON(c.raw); got != c.want {
			t.Errorf("%s: PageFrameJSON = %v, want %v", name, got, c.want)
		}
	}
}

// A manifest that asks for iframe isolation and is more than a page is refused at install: running it in the shell realm anyway would make the
// declared isolation untrue.
func TestIframeIsolationOfANonPageIsRefusedAtInstall(t *testing.T) {
	if _, err := Parse(mkPage(webFrame, navOnly, "")); err != nil {
		t.Fatalf("a page only extension with iframe isolation: %v", err)
	}
	viz := `{"visualizations":[{"id":"acme.viz.x","version":"1.0.0","title":"X","category":"experimental","accepts":[{"shape":"table"}]}]}`
	if _, err := Parse(mkPage(webFrame, viz, `"permissions":["viz:render"],`)); err != nil {
		t.Fatalf("a visualization pack with iframe isolation is the X32.2 kind and stays valid: %v", err)
	}
	if PageFrameJSON(mkPage(webFrame, viz, `"permissions":["viz:render"],`)) {
		t.Fatal("a visualization pack is not a framed page")
	}
	if _, err := Parse(mkPage(webFrame, `{"visualizations":[{"id":"acme.viz.x","version":"1.0.0","title":"X","category":"experimental","accepts":[{"shape":"table"}]}],"commands":[{"id":"c","title":"C","run":"x"}]}`, `"permissions":["viz:render"],`)); err == nil || !strings.Contains(err.Error(), "iframe") {
		t.Fatal("a pack with a command next to iframe isolation must be refused")
	}
	_, err := Parse(mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/p"}],"commands":[{"id":"c","title":"C","run":"x"}]}`, ""))
	if err == nil || !strings.Contains(err.Error(), "iframe") {
		t.Fatalf("a command next to iframe isolation must be refused: %v", err)
	}
	if _, err := Parse(mkPage(`{"entry":"web/index.js","isolation":"shadow"}`, `{"nav":[{"id":"p","title":"P","route":"/p"}],"commands":[{"id":"c","title":"C","run":"x"}]}`, "")); err != nil && strings.Contains(err.Error(), "iframe") {
		t.Fatalf("shadow isolation is unchanged: %v", err)
	}
}

func TestValidPermission(t *testing.T) {
	for _, p := range []string{"kv", "alerts:read", "viz:render", "datasource:*"} {
		if !ValidPermission(p) {
			t.Errorf("%s must be valid", p)
		}
	}
	for _, p := range []string{"", "admin", "KV", "kv ", "kv\\n", "alerts:delete-all"} {
		if ValidPermission(p) {
			t.Errorf("%q must not be valid", p)
		}
	}
}
