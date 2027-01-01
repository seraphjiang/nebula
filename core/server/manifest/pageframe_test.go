package manifest

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func mkPage(web, contributes, extra string) []byte {
	return []byte(`{"id":"acme.page","version":"1.0.0","engines":{"nebula":"^0.1.0"},` + extra + `"web":` + web + `,"contributes":` + contributes + `}`)
}

const (
	webFrame = `{"entry":"web/index.js","isolation":"iframe"}`
	navOnly  = `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}]}`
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
		"nav and a command":       {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"commands":[{"id":"c","title":"C"}]}`, ""), true},
		"commands without a nav":  {mkPage(webFrame, `{"commands":[{"id":"c","title":"C"}]}`, ""), false},
		"a panel only":            {mkPage(webFrame, `{"panels":[{"id":"side","title":"Side","slot":"sidebar"}]}`, ""), true},
		"nav and a panel":         {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"panels":[{"id":"side","title":"Side","slot":"sidebar"}]}`, ""), true},
		"a panel and a topbar":    {mkPage(webFrame, `{"panels":[{"id":"side","title":"Side","slot":"sidebar"}],"topbar":[]}`, ""), false},
		"nav and a topbar item":   {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"topbar":[]}`, ""), false},
		"nav and visualizations":  {mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"visualizations":[]}`, ""), false},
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
	_, err := Parse(mkPage(webFrame, `{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"commands":[{"id":"c","title":"C","run":"x"}]}`, ""))
	if err == nil || !strings.Contains(err.Error(), "only an id, a title") {
		t.Fatalf("a framed command with a run field must be refused: %v", err)
	}
	if _, err := Parse(mkPage(`{"entry":"web/index.js","isolation":"shadow"}`, `{"nav":[{"id":"p","title":"P","route":"/mine"}],"commands":[{"id":"c","title":"C","run":"x"}]}`, "")); err != nil && strings.Contains(err.Error(), "iframe") {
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

// R167-01, R167-02: a framed page owns /pages/<its id> and nothing else; the nav data of the untrusted tier is checked at install.
func TestFramePageRoutesAreOwnedAndNarrow(t *testing.T) {
	good := []string{"/pages/acme.page", "/pages/acme.page/a", "/pages/acme.page/a-b/c_d/e1"}
	for _, r := range good {
		if !FrameRouteOK("acme.page", r) {
			t.Errorf("%s must be accepted", r)
		}
	}
	bad := []string{"", "/", "/settings", "/admin/extensions", "/:x", "/:a/:b", "/*", "//evil.example/x", "https://evil.example/", "javascript:alert(1)", "/p/../../x",
		"/pages/acme.page/../settings", "/pages/acme.page/./a", "/pages/acme.page//a", "/pages/acme.page/", "/pages/acme.pagex", "/pages/acme.page/:x", "/pages/acme.page/A",
		"/pages/acme.page/a/b/c/d", "/pages/acme.other", "/pages/acme.page\\x", "/pages/acme.page/%2e%2e", "/pages/acme.page?x=1", "/pages/acme.page#x", "/pages/acme.page/a b",
		"/pages/acme.page/" + strings.Repeat("a", 40), "/pages/acme.page" + strings.Repeat("/a", 200), "/pages/*", "/pages/:id", "/Pages/acme.page"}
	for _, r := range bad {
		if FrameRouteOK("acme.page", r) {
			t.Errorf("%q must be refused", r)
		}
	}
	nav := func(items string) []byte { return mkPage(webFrame, `{"nav":[`+items+`]}`, "") }
	item := func(route, title string) string {
		return `{"id":"p","title":` + jsonStr(title) + `,"route":` + jsonStr(route) + `}`
	}
	for _, r := range bad {
		if r == "" {
			continue
		}
		if _, err := Parse(nav(item(r, "Mine"))); err == nil {
			t.Errorf("install must refuse the route %q", r)
		}
	}
	for name, raw := range map[string][]byte{
		"a 200 KB title":       nav(item("/pages/acme.page", strings.Repeat("T", 200000))),
		"a 41 character title": nav(item("/pages/acme.page", strings.Repeat("T", 41))),
		"a first-party title":  nav(item("/pages/acme.page", " sETTINGS ")),
		"Sign  in":             nav(item("/pages/acme.page", "Sign  in")),
		"an empty title":       nav(item("/pages/acme.page", " ")),
		"nine entries":         nav(strings.Join(repeatItems(9), ",")),
		"2,000 entries":        nav(strings.Join(repeatItems(2000), ",")),
		"a section":            nav(`{"id":"p","title":"Mine","route":"/pages/acme.page","section":"Workspace"}`),
		"a duplicate route":    nav(item("/pages/acme.page", "A") + "," + strings.Replace(item("/pages/acme.page", "B"), `"id":"p"`, `"id":"q"`, 1)),
		"a duplicate id":       nav(item("/pages/acme.page", "A") + "," + item("/pages/acme.page/b", "B")),
		"a bad nav id":         nav(`{"id":"../x","title":"Mine","route":"/pages/acme.page"}`),
		"over 64 KB":           mkPage(webFrame, navOnly, `"description":"`+strings.Repeat("d", 70000)+`",`),
	} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if _, err := Parse(nav(item("/pages/acme.page", "My Metrics board") + "," + strings.Replace(item("/pages/acme.page/two", "Second"), `"id":"p"`, `"id":"q"`, 1))); err != nil {
		t.Fatalf("a well formed framed page: %v", err)
	}
	// the rule is for framed pages only: a realm extension keeps its own routes (its owner check is the shell's put)
	if _, err := Parse([]byte(`{"id":"acme.page","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/mine"}]}}`)); err != nil {
		t.Fatalf("a realm extension is unchanged: %v", err)
	}
	if !ReservedNavTitle("  home ") || ReservedNavTitle("Homes") {
		t.Fatal("reserved title folding")
	}
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

func repeatItems(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = `{"id":"p` + strconv.Itoa(i) + `","title":"T","route":"/pages/acme.page/r` + strconv.Itoa(i) + `"}`
	}
	return out
}

// R168-05: /pages is the framed pages' route space; an extension that is not a framed page cannot declare a nav route in it.
func TestPagesRoutesAreReservedForFramedPages(t *testing.T) {
	realm := func(route string) []byte {
		return []byte(`{"id":"acme.page","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"contributes":{"nav":[{"id":"p","title":"Mine","route":` + jsonStr(route) + `}]}}`)
	}
	for _, r := range []string{"/pages/acme.victim", "/pages/acme.victim/a", "/pages", "/Pages/acme.victim", "/PAGES/x", "/pages?x=1", "//pages/acme.victim", "///pages/acme.victim", "/./pages/acme.victim", "/a/../pages/acme.victim", "\\pages\\acme.victim", " /pages/acme.victim", "/pages/", "//pages", "/pages#x", "/:a/acme.victim", "/:a/:b", "/:a", "/*/acme.victim", "//:a/x", "/./:a/x"} {
		if _, err := Parse(realm(r)); err == nil {
			t.Errorf("a realm extension must not declare %q", r)
		}
	}
	for _, r := range []string{"/mine", "/pagesx", "/my/pages/x", "/page"} {
		if _, err := Parse(realm(r)); err != nil {
			t.Errorf("%q is an ordinary route: %v", r, err)
		}
	}
	// a framed page in the same space is fine, and a shadow isolation extension (not a frame) is refused like a realm one
	if _, err := Parse(mkPage(webFrame, navOnly, "")); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse([]byte(`{"id":"acme.page","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js","isolation":"shadow"},"contributes":{"nav":[{"id":"p","title":"Mine","route":"/pages/acme.page"}]}}`)); err == nil {
		t.Error("a shadow isolation extension must not take /pages/<id>")
	}
}

// G3.1 slice 2: a framed page may declare commands (id, title, when) and nothing more; the page's own code runs them in the frame.
func TestFramedPageCommands(t *testing.T) {
	nav := `"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}]`
	ok := func(cmds string) error {
		_, err := Parse(mkPage(webFrame, `{`+nav+`,"commands":`+cmds+`}`, ""))
		return err
	}
	if err := ok(`[{"id":"sync","title":"Sync now"},{"id":"two","title":"Second","when":"route == '/x'"}]`); err != nil {
		t.Fatalf("two plain commands: %v", err)
	}
	for name, c := range map[string]string{
		"extra key":    `[{"id":"a","title":"A","keybinding":"ctrl+k"}]`,
		"duplicate id": `[{"id":"a","title":"A"},{"id":"a","title":"B"}]`,
		"bad id":       `[{"id":"A b","title":"A"}]`,
		"empty title":  `[{"id":"a","title":""}]`,
		"first party":  `[{"id":"a","title":"Access"}]`,
		"authority":    `[{"id":"a","title":"Nebula official"}]`,
		"too many":     `[{"id":"a1","title":"A1"},{"id":"a2","title":"A2"},{"id":"a3","title":"A3"},{"id":"a4","title":"A4"},{"id":"a5","title":"A5"},{"id":"a6","title":"A6"},{"id":"a7","title":"A7"},{"id":"a8","title":"A8"},{"id":"a9","title":"A9"}]`,
		"bad when":     `[{"id":"a","title":"A","when":"((("}]`,
	} {
		if err := ok(c); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
}

// G3.1 slice 3: the panels of a framed extension are data the shell reads before any code runs: an id, a title, the one hosted slot.
func TestFramedPanels(t *testing.T) {
	ok := func(contrib string) error {
		_, err := Parse(mkPage(webFrame, contrib, ""))
		return err
	}
	if err := ok(`{"panels":[{"id":"side","title":"Side notes","slot":"sidebar"}]}`); err != nil {
		t.Fatalf("a panel-only framed extension: %v", err)
	}
	if err := ok(`{"nav":[{"id":"p","title":"P","route":"/pages/acme.page"}],"commands":[{"id":"c","title":"Sync"}],"panels":[{"id":"side","title":"Side","slot":"sidebar"},{"id":"two","title":"Two","slot":"sidebar"}]}`); err != nil {
		t.Fatalf("pages, a command and two panels: %v", err)
	}
	for name, c := range map[string]string{
		"extra key":           `[{"id":"a","title":"A","slot":"sidebar","mount":"x"}]`,
		"no slot":             `[{"id":"a","title":"A"}]`,
		"unhosted slot":       `[{"id":"a","title":"A","slot":"dashboard-panel"}]`,
		"bottom slot":         `[{"id":"a","title":"A","slot":"bottom"}]`,
		"duplicate id":        `[{"id":"a","title":"A","slot":"sidebar"},{"id":"a","title":"B","slot":"sidebar"}]`,
		"bad id":              `[{"id":"A b","title":"A","slot":"sidebar"}]`,
		"slash in id":         `[{"id":"a/b","title":"A","slot":"sidebar"}]`,
		"reserved nebula.":    `[{"id":"nebula.agent","title":"A","slot":"sidebar"}]`,
		"reserved core":       `[{"id":"core","title":"A","slot":"sidebar"}]`,
		"reserved core.":      `[{"id":"core.x","title":"A","slot":"sidebar"}]`,
		"empty title":         `[{"id":"a","title":"","slot":"sidebar"}]`,
		"first-party title":   `[{"id":"a","title":"Agent","slot":"sidebar"}]`,
		"confusable title":    `[{"id":"a","title":"Ѕettings","slot":"sidebar"}]`,
		"authority":           `[{"id":"a","title":"Nebula official","slot":"sidebar"}]`,
		"title not text":      `[{"id":"a","title":7,"slot":"sidebar"}]`,
		"not a list":          `{"id":"a","title":"A","slot":"sidebar"}`,
		"too many":            `[{"id":"a1","title":"A1","slot":"sidebar"},{"id":"a2","title":"A2","slot":"sidebar"},{"id":"a3","title":"A3","slot":"sidebar"},{"id":"a4","title":"A4","slot":"sidebar"},{"id":"a5","title":"A5","slot":"sidebar"}]`,
	} {
		if err := ok(`{"panels":` + c + `}`); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
	// the framed verdict needs iframe isolation: an in-realm extension's contributes.panels is not read by the frame rules (it registers panels in code)
	if _, err := Parse(mkPage(`{"entry":"web/index.js"}`, `{"nav":[{"id":"p","title":"P","route":"/mine"}],"panels":[{"id":"x","title":"Agent","slot":"bottom"}]}`, "")); err != nil && strings.Contains(err.Error(), "panels") {
		t.Fatalf("shadow isolation is unchanged: %v", err)
	}
	// a framed panel next to a contribution the frame does not run makes the declared isolation untrue: refused
	if err := ok(`{"panels":[{"id":"a","title":"A","slot":"sidebar"}],"topbar":[{"id":"t","title":"T","command":"x"}]}`); err == nil || !strings.Contains(err.Error(), "iframe") {
		t.Fatalf("a framed panel with a topbar item must be refused: %v", err)
	}
	// a framed panel is a framed surface: its id is not held to the namespace rule (the shell keys it by extension), and Surfaces lists no panel
	m, err := Parse(mkPage(webFrame, `{"panels":[{"id":"free.id","title":"A","slot":"sidebar"}]}`, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CheckSurfaceRules(); err != nil {
		t.Fatalf("surface rules of a framed panel: %v", err)
	}
}
