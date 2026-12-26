package wasmhost

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// helloDir lays out a copy of the sample extension with a freshly built wasm, as nebula would find it.
func helloDir(t *testing.T) string {
	t.Helper()
	need(t)
	dir := filepath.Join(t.TempDir(), "nebula.hello")
	os.MkdirAll(filepath.Join(dir, "server"), 0o755)
	raw, err := os.ReadFile("../../../extensions/hello-ext/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "nebula.json"), raw, 0o644)
	os.WriteFile(filepath.Join(dir, "server", "ext.wasm"), helloWasm, 0o644)
	return dir
}

func routeServer(t *testing.T) *httptest.Server {
	t.Helper()
	h, _, _ := newHost(t, nil)
	dir := helloDir(t)
	m, err := manifest.Load(dir)
	if err != nil {
		t.Fatalf("sample manifest must validate against the schema: %v", err)
	}
	if e, err := h.LoadManifest(context.Background(), m, dir); err != nil || e == nil {
		t.Fatalf("LoadManifest: %v %v", e, err)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(t.TempDir())
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{})
	auth := httpapi.TokenAuth{
		"admin-a":  {TenantID: "A", UserID: "u", Scopes: []string{"admin"}},
		"admin-b":  {TenantID: "B", UserID: "u", Scopes: []string{"admin"}},
		"reader-a": {TenantID: "A", UserID: "r", Scopes: []string{"read"}},
	}
	srv, err := httpapi.New(httpapi.Config{AllowUnhandled: true, Version: "t", Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{h.Module()}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, ts *httptest.Server, method, path, token, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, bytes.NewReader([]byte(body)))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, strings.TrimSpace(string(b))
}

func TestRoutesEndToEnd(t *testing.T) {
	ts := routeServer(t)
	if c, b := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-a", `{"hi":1}`); c != 200 || b != `{"dryRun":false,"echo":{"hi":1},"tenant":"A"}` {
		t.Fatalf("echo: %d %s", c, b)
	}
	if c, b := do(t, ts, "POST", "/v1/x/nebula.hello/echo?dryRun=true", "admin-a", `{}`); c != 200 || !strings.Contains(b, `"dryRun":true`) {
		t.Fatalf("dryRun must reach the guest: %d %s", c, b)
	}
	// scopes: read may GET, not POST; no token is 401
	if c, b := do(t, ts, "GET", "/v1/x/nebula.hello/counter", "reader-a", ""); c != 200 || b != `{"counter":1}` {
		t.Fatalf("reader GET: %d %s", c, b)
	}
	if c, _ := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "reader-a", `{}`); c != 403 {
		t.Fatalf("a read token must not POST, got %d", c)
	}
	if c, _ := do(t, ts, "DELETE", "/v1/x/nebula.hello/echo", "reader-a", ""); c != 403 {
		t.Fatalf("a read token must not DELETE, got %d", c)
	}
	if c, _ := do(t, ts, "GET", "/v1/x/nebula.hello/counter", "", ""); c != 401 {
		t.Fatalf("anonymous must be 401, got %d", c)
	}
	// tenant comes from the token: B has a separate counter
	if c, b := do(t, ts, "GET", "/v1/x/nebula.hello/counter", "admin-b", ""); c != 200 || b != `{"counter":1}` {
		t.Fatalf("B counter: %d %s", c, b)
	}
	if c, b := do(t, ts, "GET", "/v1/x/nebula.hello/counter", "admin-a", ""); c != 200 || b != `{"counter":2}` {
		t.Fatalf("A counter: %d %s", c, b)
	}
	// guest error mapped to the public error shape; unknown extension is 404
	c, b := do(t, ts, "GET", "/v1/x/nebula.hello/missing", "admin-a", "")
	if c != 404 || !strings.Contains(b, `"code":"not_found"`) {
		t.Fatalf("guest 404: %d %s", c, b)
	}
	if c, _ := do(t, ts, "GET", "/v1/x/no.such/echo", "admin-a", ""); c != 404 {
		t.Fatalf("unknown extension: %d", c)
	}
	// the forbidden outbound call is refused by the host, and the route still answers
	if c, b := do(t, ts, "GET", "/v1/x/nebula.hello/forbidden", "admin-a", ""); c != 200 || !strings.Contains(b, "permission_denied") {
		t.Fatalf("forbidden: %d %s", c, b)
	}
}

func TestLoadManifestRejectsPathEscape(t *testing.T) {
	h, _, _ := newHost(t, nil)
	m := &manifest.Manifest{ID: "t.esc", Server: &manifest.Server{Wasm: "../../etc/passwd"}}
	if _, err := h.LoadManifest(context.Background(), m, t.TempDir()); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("want path escape error, got %v", err)
	}
	if e, err := h.LoadManifest(context.Background(), &manifest.Manifest{ID: "t.none"}, t.TempDir()); e != nil || err != nil {
		t.Fatal("a manifest without a server entry is skipped")
	}
}

func TestManifestLimitsApply(t *testing.T) {
	h, _, _ := newHost(t, nil)
	dir := helloDir(t)
	m, _ := manifest.Load(dir)
	e, err := h.LoadManifest(context.Background(), m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if l := e.Limits(); l.MemoryPages != 32*16 || l.Timeout.Milliseconds() != 2000 {
		t.Fatalf("manifest limits not applied: %+v", l)
	}
	if !e.Permissions().KV || len(e.Permissions().HTTP) != 0 {
		t.Fatalf("permissions come from the manifest only: %+v", e.Permissions())
	}
}

// A server route is reachable only where the extension is installed and enabled for the caller's tenant (M1b.6).
func TestRoutesRequireInstalledEnabledExtensionPerTenant(t *testing.T) {
	dir := helloDir(t)
	cat, errs := manifest.Scan(filepath.Dir(dir))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	h, _, _ := newHost(t, func(o *Options) { o.Enabled = svc.Enabled })
	m, _ := manifest.Load(dir)
	if _, err := h.LoadManifest(context.Background(), m, dir); err != nil {
		t.Fatal(err)
	}
	sp, _ := spec.Parse(api.Spec)
	auth := httpapi.TokenAuth{
		"admin-a": {TenantID: "A", UserID: "u", Scopes: []string{"admin"}},
		"admin-b": {TenantID: "B", UserID: "u", Scopes: []string{"admin"}},
	}
	srv, err := httpapi.New(httpapi.Config{AllowUnhandled: true, Version: "t", Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{h.Module()}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctxA := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"admin"}})

	if c, _ := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-a", `{}`); c != 404 {
		t.Fatalf("not installed anywhere: want 404, got %d", c)
	}
	if _, err := svc.Install(ctxA, extensions.InstallRequest{ID: "nebula.hello", GrantPermissions: m.Permissions}, false); err != nil {
		t.Fatal(err)
	}
	if c, _ := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-a", `{}`); c != 404 {
		t.Fatalf("installed but blocked: want 404, got %d", c)
	}
	pol := "required"
	if _, err := svc.Patch(ctxA, "nebula.hello", extensions.PolicyPatch{Policy: &pol}, false); err != nil {
		t.Fatal(err)
	}
	if c, b := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-a", `{}`); c != 200 {
		t.Fatalf("enabled in A: %d %s", c, b)
	}
	if c, _ := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-b", `{}`); c != 404 {
		t.Fatalf("tenant B never installed it: want 404, got %d", c)
	}
	pol = "blocked"
	_, _ = svc.Patch(ctxA, "nebula.hello", extensions.PolicyPatch{Policy: &pol}, false)
	if c, _ := do(t, ts, "POST", "/v1/x/nebula.hello/echo", "admin-a", `{}`); c != 404 {
		t.Fatalf("blocked again: want 404, got %d", c)
	}
}
