package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S-001: /ext/ is authenticated, tenant scoped, typed from an allowlist and never a same-origin document.
func TestExtAssetsAreAuthenticatedTenantScopedAndSandboxed(t *testing.T) {
	e := newEnv(t, "")
	web := filepath.Join(e.dir, "plain", "web")
	files := map[string]string{
		"x.html": "<script>fetch('/v1/boot')</script>", "x.svg": "<svg onload=alert(1)/>", "x.xml": "<a/>", "x.htm": "<b/>", "x.xhtml": "<c/>",
		"x.pdf": "%PDF", "x.bin": "MZ", "noext": "<html>", "X.HTML": "<html>", "page.html.js": "export {}", "style.css": "a{}", "d.json": "{}", "t.txt": "hi",
		"a.png": "\x89PNG\r\n\x1a\n", "w.wasm": "\x00asm", "f.woff2": "wOF2", "m.mjs": "export {}", "i.map": "{}",
	}
	for n, b := range files {
		if err := os.WriteFile(filepath.Join(web, n), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.install("admin-a", "t.plain")
	const base = "/ext/t.plain/1.0.0/web/"
	// anonymous and the other tenant cannot tell this exists
	for _, who := range []string{"", "admin-b", "bogus-token"} {
		r := e.do("GET", base+"index.js", who, nil)
		e.want(r, 404, "not_found")
		if r.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%q: refusals carry the headers too", who)
		}
	}
	// the owner gets the file with the hardening headers on
	r := e.do("GET", base+"index.js", "user-a", nil)
	e.want(r, 200, "")
	for h, v := range map[string]string{
		"Content-Security-Policy":      "sandbox; default-src 'none'; frame-ancestors 'none'",
		"X-Content-Type-Options":       "nosniff",
		"Cross-Origin-Resource-Policy": "same-origin",
	} {
		if r.Header.Get(h) != v {
			t.Errorf("%s = %q, want %q", h, r.Header.Get(h), v)
		}
	}
	// documents and unknown types are refused for the owner, however they are spelled
	for _, n := range []string{"x.html", "x.svg", "x.xml", "x.htm", "x.xhtml", "x.pdf", "x.bin", "noext", "X.HTML", "x.html%00.js", "x.html/", "%78.html"} {
		got := e.do("GET", base+n, "admin-a", nil)
		if got.Status != 404 || strings.Contains(string(got.Raw), "<") {
			t.Errorf("%s: status %d %q", n, got.Status, got.Raw)
		}
	}
	// allowed types get their fixed type, not a sniffed one; "page.html.js" is a script
	want := map[string]string{"style.css": "text/css", "d.json": "application/json", "t.txt": "text/plain", "a.png": "image/png", "w.wasm": "application/wasm", "f.woff2": "font/woff2", "m.mjs": "text/javascript", "i.map": "application/json", "page.html.js": "text/javascript"}
	for n, ct := range want {
		got := e.do("GET", base+n, "admin-a", nil)
		e.want(got, 200, "")
		if !strings.HasPrefix(got.Header.Get("Content-Type"), ct) || got.Header.Get("Content-Security-Policy") == "" {
			t.Errorf("%s: %q", n, got.Header.Get("Content-Type"))
		}
	}
	// a link cannot rename a script into a document
	if err := os.Symlink("x.html", filepath.Join(web, "alias.js")); err != nil {
		t.Fatal(err)
	}
	e.want(e.do("GET", base+"alias.js", "admin-a", nil), 404, "not_found")
	// other tenant installs the same id: it is theirs to read, still not tenant A's other revs
	e.install("admin-b", "t.plain")
	e.want(e.do("GET", base+"index.js", "admin-b", nil), 200, "")
	e.want(e.do("GET", "/ext/t.plain/9.9.9/web/index.js", "admin-b", nil), 404, "not_found")
}

// A tenant that has not installed an extension cannot read its content even though the operator's local registry holds it.
func TestExtAssetsRequireInstall(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("GET", "/ext/t.plain/1.0.0/web/index.js", "admin-a", nil), 404, "not_found")
}

// The token cookie lets module and stylesheet loads authenticate in token mode, and nothing else.
func TestExtAssetTokenCookie(t *testing.T) {
	e := newEnv(t, "")
	e.install("admin-a", "t.plain")
	const p = "/ext/t.plain/1.0.0/web/index.js"
	e.want(e.do("GET", p, "", nil, "Cookie", "nebula_ext_token=admin-a"), 200, "")
	e.want(e.do("GET", p, "", nil, "Cookie", "nebula_ext_token=nope"), 404, "not_found")
	e.want(e.do("GET", "/v1/extensions", "", nil, "Cookie", "nebula_ext_token=admin-a"), 401, "")
}

// A pending (blocked) install is not served: nothing loads it, so nothing may fetch it.
func TestExtAssetsNotServedWhilePending(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	e.want(e.do("GET", "/ext/t.plain/1.0.0/web/index.js", "admin-a", nil), 404, "not_found")
}

func (e *env) install(token, id string) {
	e.t.Helper()
	e.want(e.do("POST", "/v1/extensions", token, map[string]any{"id": id}), 201, "")
	e.want(e.do("PATCH", "/v1/extensions/"+id, token, map[string]any{"policy": "required"}), 200, "")
}

// R43-06 and R43-08: authenticated responses are private to the browser, and nothing under /ext/ becomes a (service) worker.
func TestExtAssetsPrivateAndNeverWorkers(t *testing.T) {
	e := newEnv(t, "")
	e.install("admin-a", "t.plain")
	const p = "/ext/t.plain/1.0.0/web/index.js"
	r := e.do("GET", p, "admin-a", nil)
	e.want(r, 200, "")
	if cc := r.Header.Get("Cache-Control"); !strings.Contains(cc, "private") || strings.Contains(cc, "immutable") || strings.Contains(cc, "public") {
		t.Errorf("Cache-Control %q", cc)
	}
	if r.Header.Get("Service-Worker-Allowed") != "" {
		t.Error("Service-Worker-Allowed must never be sent")
	}
	for _, dest := range []string{"serviceworker", "worker", "sharedworker"} {
		e.want(e.do("GET", p, "admin-a", nil, "Sec-Fetch-Dest", dest), 404, "not_found")
	}
	e.want(e.do("GET", p, "admin-a", nil, "Sec-Fetch-Dest", "script"), 200, "")
	if strings.Contains(shellCSP, "worker-src 'self'") || !strings.Contains(shellCSP, "worker-src blob:") {
		t.Errorf("shell CSP must not let /ext/ scripts run as workers: %s", shellCSP)
	}
}

// R44-02: in token mode the /ext/ cookie is minted by the server (HttpOnly, so no script can read the bearer back), lives at most
// 8 hours, is scoped to /ext/, is minted only for a request that carries the bearer itself (a cookie alone, or another site, cannot
// ask for one) and can be cleared. The old JS-written cookie keeps working for existing shells.
func TestExtSessionCookieIsServerSetHttpOnlyAndBounded(t *testing.T) {
	e := newEnv(t, "")
	e.install("admin-a", "t.plain")
	const p = "/ext/t.plain/1.0.0/web/index.js"
	r := e.do("POST", "/ext/_session", "admin-a", nil)
	if r.Status != 204 {
		t.Fatalf("status %d %s", r.Status, r.Raw)
	}
	cs := r.Header.Values("Set-Cookie")
	if len(cs) != 1 {
		t.Fatalf("cookies: %v", cs)
	}
	c := cs[0]
	for _, want := range []string{"nebula_ext_token=admin-a", "HttpOnly", "SameSite=Strict", "Path=/ext/", "Max-Age=28800"} {
		if !strings.Contains(c, want) {
			t.Errorf("%q is missing %q", c, want)
		}
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", r.Header.Get("Cache-Control"))
	}
	// the cookie then authenticates /ext/ and nothing else
	e.want(e.do("GET", p, "", nil, "Cookie", "nebula_ext_token=admin-a"), 200, "")
	// no bearer (or a bad one, or only the ext cookie): no cookie is minted
	e.want(e.do("POST", "/ext/_session", "", nil), 401, "")
	e.want(e.do("POST", "/ext/_session", "nope", nil), 401, "")
	e.want(e.do("POST", "/ext/_session", "", nil, "Cookie", "nebula_ext_token=admin-a"), 401, "")
	// clearing
	d := e.do("DELETE", "/ext/_session", "", nil)
	if d.Status != 204 || len(d.Header.Values("Set-Cookie")) != 1 || !strings.Contains(d.Header.Values("Set-Cookie")[0], "Max-Age=0") {
		t.Fatalf("clear: %d %v", d.Status, d.Header.Values("Set-Cookie"))
	}
}
