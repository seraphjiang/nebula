package httpapi

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func withShell(t *testing.T, files fstest.MapFS) {
	t.Helper()
	old := shellFS
	shellFS = func() (fs.FS, bool) { return files, files != nil }
	t.Cleanup(func() { shellFS = old })
}

func TestShellServesIndexWithBasePathAndAssets(t *testing.T) {
	withShell(t, fstest.MapFS{
		"index.html": {Data: []byte(`<base-test href="__NEBULA_BASE__/_shell/boot.js">`)},
		"app.js":     {Data: []byte("export{}")},
	})
	e := newEnv(t, "/mm/nebula")
	r := e.do("GET", "/mm/nebula/", "", nil)
	e.want(r, 200, "")
	if !strings.Contains(string(r.Raw), `href="/mm/nebula/_shell/boot.js"`) || strings.Contains(string(r.Raw), "__NEBULA_BASE__") {
		t.Errorf("base path not substituted: %s", r.Raw)
	}
	if r.Header.Get("X-Frame-Options") != "DENY" {
		t.Error("shell must not be frameable")
	}
	e.want(e.do("GET", "/mm/nebula/_shell/app.js", "", nil), 200, "")
	e.want(e.do("GET", "/mm/nebula/_shell/index.html", "", nil), 404, "not_found")
	e.want(e.do("GET", "/mm/nebula/_shell/missing.js", "", nil), 404, "not_found")
}

func TestShellFallbackOnlyForBrowserNavigations(t *testing.T) {
	withShell(t, fstest.MapFS{"index.html": {Data: []byte("SHELL")}})
	e := newEnv(t, "")
	if r := e.do("GET", "/hello", "", nil, "Accept", "text/html,*/*"); r.Status != 200 || string(r.Raw) != "SHELL" {
		t.Errorf("client route must get the shell: %d %s", r.Status, r.Raw)
	}
	e.want(e.do("GET", "/hello", "", nil, "Accept", "application/json"), 404, "not_found")
	e.want(e.do("GET", "/v1/typo", "", nil, "Accept", "text/html"), 404, "not_found")
	e.want(e.do("GET", "/ext/a/1/web/x.js", "", nil, "Accept", "text/html"), 404, "not_found")
}

func TestShellPlaceholderWithoutBuild(t *testing.T) {
	withShell(t, nil)
	e := newEnv(t, "")
	r := e.do("GET", "/", "", nil)
	if r.Status != 200 || !strings.Contains(string(r.Raw), "not built") {
		t.Errorf("%d %s", r.Status, r.Raw)
	}
	e.want(e.do("GET", "/hello", "", nil, "Accept", "text/html"), 404, "not_found")
}
