package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type env struct {
	t   *testing.T
	ts  *httptest.Server
	srv *Server
	dir string
}

func mkExt(t *testing.T, dir, name, manifestJSON string) {
	t.Helper()
	d := filepath.Join(dir, name)
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	_ = os.MkdirAll(filepath.Join(d, "server"), 0o755)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(manifestJSON), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {activate(){}}"), 0o644)
	_ = os.WriteFile(filepath.Join(d, "server", "ext.wasm"), []byte("SECRET-WASM"), 0o644)
}

func newEnv(t *testing.T, base string) *env { return newEnvWith(t, base, nil) }

// newEnvWith is newEnv with extra extension directories made before the catalog is scanned.
func newEnvWith(t *testing.T, base string, more func(dir string)) *env {
	t.Helper()
	dir := t.TempDir()
	mkExt(t, dir, "plain", `{"id":"t.plain","name":"Plain","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`)
	mkExt(t, dir, "perm", `{"id":"t.perm","name":"Perm","version":"2.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"},"permissions":["kv"]}`)
	if err := os.Symlink("/etc/hostname", filepath.Join(dir, "plain", "web", "leak")); err != nil {
		t.Fatal(err)
	}
	if more != nil {
		more(dir)
	}
	cat, errs := manifest.Scan(dir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true, BasePath: base})
	pr := func(tn, u string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: []string{"r"}, Scopes: scopes}
	}
	auth := TokenAuth{
		"admin-a": pr("A", "adm", "admin"),
		"user-a":  pr("A", "u1", "read", "query", "agent"),
		"user2-a": pr("A", "u2", "read"),
		"admin-b": pr("B", "adm", "admin"),
		"auto-a":  pr("A", "bot", "admin", ApproveAuto),
		"ro-a":    pr("A", "ro", "read"),
		"rw-a":    pr("A", "rw", "read", "write"),
	}
	srv, err := New(Config{Version: "test", AllowUnhandled: true, BasePath: base, Auth: []Authenticator{auth}, Modules: []Module{stubDatasources()}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &env{t: t, ts: ts, srv: srv, dir: dir}
}

type resp struct {
	Status int
	Header http.Header
	Raw    []byte
	JSON   map[string]any
}

func (e *env) do(method, path, token string, body any, hdr ...string) resp {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Header: r.Header, Raw: raw}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

func (e *env) want(r resp, status int, code string) {
	e.t.Helper()
	if r.Status != status {
		e.t.Fatalf("status %d, want %d: %s", r.Status, status, r.Raw)
	}
	if code != "" && r.JSON["code"] != code {
		e.t.Fatalf("code %v, want %s: %s", r.JSON["code"], code, r.Raw)
	}
}

func TestEverySpecOperationIsAccountedFor(t *testing.T) {
	e := newEnv(t, "") // New() fails when an operation has no handler and is not in Planned
	for id, milestone := range Planned {
		op := e.srv.spec.ByID[id]
		if op == nil {
			t.Errorf("Planned lists %s which is not in the spec", id)
			continue
		}
		if _, implemented := e.srv.handlers[id]; implemented {
			t.Errorf("%s is both implemented and planned (%s)", id, milestone)
		}
	}
}

func TestPlannedOperationsReturn501WithMilestone(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("POST", "/v1/agent/sessions", "admin-a", map[string]any{})
	e.want(r, 501, "not_implemented")
	// The milestone stays in the Planned table; the hint is plain text with no milestone or doc names (X25.71).
	hint := r.JSON["hint"].(string)
	if strings.Contains(hint, "M2b") || strings.Contains(hint, "PLAN.md") || !strings.Contains(hint, "does not offer it yet") {
		t.Errorf("hint = %v", r.JSON["hint"])
	}
}

func TestHealthIsPublic(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("GET", "/healthz", "", nil)
	e.want(r, 200, "")
	if r.JSON["status"] != "ok" || r.Header.Get("X-Request-Id") == "" {
		t.Errorf("%s %v", r.Raw, r.Header)
	}
}

// S-049: an ignored attempt to loosen a security setting turns the public status to degraded, with no detail and still HTTP 200.
func TestHealthDegradedCarriesNoDetail(t *testing.T) {
	e := newEnv(t, "")
	e.srv.cfg.Degraded = func() bool { return true }
	r := e.do("GET", "/healthz", "", nil)
	e.want(r, 200, "")
	if r.JSON["status"] != "degraded" || len(r.JSON) != 1 {
		t.Fatalf("%s", r.Raw)
	}
}

// R40-01: the unauthenticated health answer carries no version unless the operator opts in.
func TestHealthHidesVersionUnlessConfigured(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("GET", "/healthz", "", nil)
	e.want(r, 200, "")
	if _, has := r.JSON["version"]; has {
		t.Fatalf("/healthz leaks the version by default: %s", r.Raw)
	}
	if v := e.do("GET", "/v1/version", "", nil); v.Status != 401 {
		t.Errorf("/v1/version without a credential = %d, want 401", v.Status)
	}
	e.srv.cfg.HealthVersion = true
	r = e.do("GET", "/healthz", "", nil)
	if r.JSON["version"] != "test" {
		t.Errorf("with server.health_version on: %s", r.Raw)
	}
}

func TestVersionEndpoint(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("GET", "/v1/version", "ro-a", nil)
	e.want(r, 200, "")
	if r.JSON["version"] != "test" {
		t.Errorf("version = %v", r.JSON["version"])
	}
	if v, _ := r.JSON["apiVersion"].(string); v == "" {
		t.Errorf("apiVersion missing: %s", r.Raw)
	}
	e.want(e.do("GET", "/v1/version", "", nil), 401, "unauthenticated")
}

func TestErrorShape(t *testing.T) {
	e := newEnv(t, "")
	for name, r := range map[string]resp{
		"no token":  e.do("GET", "/v1/extensions", "", nil),
		"bad token": e.do("GET", "/v1/extensions", "nope", nil),
	} {
		e.want(r, 401, "unauthenticated")
		if r.JSON["requestId"] == "" || r.JSON["hint"] == "" || r.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: incomplete error %s", name, r.Raw)
		}
	}
	r := e.do("GET", "/nope", "admin-a", nil)
	e.want(r, 404, "not_found")
}

func TestScopesAreEnforced(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions", "user-a", map[string]any{"id": "t.plain"}), 403, "insufficient_scope")
	e.want(e.do("PATCH", "/v1/extensions/t.plain", "user-a", map[string]any{"policy": "opt-in"}), 403, "insufficient_scope")
	e.want(e.do("DELETE", "/v1/extensions/t.plain", "user-a", nil), 403, "insufficient_scope")
	e.want(e.do("GET", "/v1/extensions", "ro-a", nil), 200, "")
	e.want(e.do("GET", "/v1/extensions", "user-a", nil), 200, "")
}

func TestRESTLifecycle(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"})
	e.want(r, 201, "")
	if r.JSON["policy"] != "blocked" || r.JSON["state"] != "installed" {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 409, "already_installed")

	// users cannot see or enable it yet
	if l := e.do("GET", "/v1/extensions", "user-a", nil); len(l.JSON["items"].([]any)) != 0 {
		t.Error("blocked extension listed to a user")
	}
	e.want(e.do("GET", "/v1/extensions/t.plain", "user-a", nil), 404, "not_found")
	e.want(e.do("PUT", "/v1/me/extensions/t.plain", "user-a", map[string]any{"enabled": true}), 404, "not_found")

	// approve
	e.want(e.do("PATCH", "/v1/extensions/t.plain", "admin-a", map[string]any{"policy": "opt-in"}), 200, "")
	if b := e.do("GET", "/v1/boot", "user-a", nil); len(b.JSON["extensions"].([]any)) != 0 {
		t.Error("opt-in loaded before user enabled it")
	}
	r = e.do("PUT", "/v1/me/extensions/t.plain", "user-a", map[string]any{"enabled": true})
	e.want(r, 200, "")
	if r.JSON["state"] != "enabled" {
		t.Errorf("%s", r.Raw)
	}
	b := e.do("GET", "/v1/boot", "user-a", nil)
	imports := b.JSON["importMap"].(map[string]any)["imports"].(map[string]any)
	if imports["@ext/t.plain"] != "/ext/t.plain/1.0.0/web/index.js" {
		t.Errorf("import map: %v", imports)
	}
	if b2 := e.do("GET", "/v1/boot", "user2-a", nil); len(b2.JSON["extensions"].([]any)) != 0 {
		t.Error("user 2 got user 1's extension")
	}
	// the module is actually served
	a := e.do("GET", "/ext/t.plain/1.0.0/web/index.js", "user-a", nil)
	e.want(a, 200, "")
	if !strings.Contains(string(a.Raw), "activate") {
		t.Errorf("asset body: %s", a.Raw)
	}
	e.want(e.do("DELETE", "/v1/extensions/t.plain", "admin-a", nil), 204, "")
	e.want(e.do("GET", "/v1/extensions/t.plain", "admin-a", nil), 404, "not_found")
}

func TestRequestValidation(t *testing.T) {
	e := newEnv(t, "")
	r := e.do("POST", "/v1/extensions", "admin-a", map[string]any{"version": "1"})
	e.want(r, 422, "validation_failed")
	if d := r.JSON["details"].([]any); len(d) == 0 {
		t.Errorf("no details: %s", r.Raw)
	}
	e.want(e.do("POST", "/v1/extensions", "admin-a", nil), 422, "validation_failed")
	e.want(e.do("POST", "/v1/extensions", "admin-a", "{not json"), 422, "validation_failed")
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": 5}), 422, "validation_failed")
	e.want(e.do("GET", "/v1/extensions?limit=0", "admin-a", nil), 422, "validation_failed")
	e.want(e.do("GET", "/v1/extensions?limit=999", "admin-a", nil), 422, "validation_failed")
	e.want(e.do("GET", "/v1/extensions?limit=abc", "admin-a", nil), 422, "validation_failed")
	e.want(e.do("GET", "/v1/extensions/Not_An_Id", "admin-a", nil), 422, "validation_failed")
	e.want(e.do("PATCH", "/v1/extensions/t.plain", "admin-a", map[string]any{"policy": "everyone"}), 422, "validation_failed")
	big := `{"id":"` + strings.Repeat("a", 2<<20) + `"}`
	e.want(e.do("POST", "/v1/extensions", "admin-a", big), 413, "payload_too_large")
}

func TestDryRunAndIdempotency(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions?dryRun=true", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	if l := e.do("GET", "/v1/extensions", "admin-a", nil); len(l.JSON["items"].([]any)) != 0 {
		t.Fatal("dry run persisted")
	}
	first := e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}, "Idempotency-Key", "k1")
	e.want(first, 201, "")
	again := e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}, "Idempotency-Key", "k1")
	e.want(again, 201, "") // without the key this would be 409
	if again.Header.Get("Idempotent-Replay") != "true" || !bytes.Equal(first.Raw, again.Raw) {
		t.Errorf("not a replay: %v", again.Header)
	}
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.perm"}, "Idempotency-Key", "k1"), 422, "idempotency_key_reused")
	// keys are per tenant
	e.want(e.do("POST", "/v1/extensions", "admin-b", map[string]any{"id": "t.plain"}, "Idempotency-Key", "k1"), 201, "")
}

func TestTenantIsolationOverHTTP(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	if l := e.do("GET", "/v1/extensions", "admin-b", nil); len(l.JSON["items"].([]any)) != 0 {
		t.Error("tenant B sees tenant A")
	}
	e.want(e.do("GET", "/v1/extensions/t.plain", "admin-b", nil), 404, "not_found")
	e.want(e.do("DELETE", "/v1/extensions/t.plain", "admin-b", nil), 404, "not_found")
	e.want(e.do("GET", "/v1/extensions/t.plain", "admin-a", nil), 200, "")
}

func TestAssetServingIsLocked(t *testing.T) {
	e := newEnv(t, "")
	for name, p := range map[string]string{
		"wasm":           "/ext/t.plain/1.0.0/server/ext.wasm",
		"manifest":       "/ext/t.plain/1.0.0/nebula.json",
		"dir listing":    "/ext/t.plain/1.0.0/web/",
		"wrong version":  "/ext/t.plain/9.9.9/web/index.js",
		"unknown":        "/ext/no.such/1.0.0/web/index.js",
		"encoded dotdot": "/ext/t.plain/1.0.0/web/%2e%2e/nebula.json",
		"dotdot":         "/ext/t.plain/1.0.0/web/../server/ext.wasm",
		"symlink escape": "/ext/t.plain/1.0.0/web/leak",
	} {
		r := e.do("GET", p, "admin-a", nil)
		if r.Status == 200 || strings.Contains(string(r.Raw), "SECRET-WASM") || strings.Contains(string(r.Raw), `"id":"t.plain"`) {
			t.Errorf("%s: served (status %d) %q", name, r.Status, r.Raw)
		}
	}
}

func TestBasePath(t *testing.T) {
	withShell(t, nil) // the placeholder page links the API under the base path; the real shell is tested in shell_test.go
	e := newEnv(t, "/host-app/nebula")
	e.want(e.do("GET", "/host-app/nebula/healthz", "", nil), 200, "")
	e.want(e.do("GET", "/healthz", "", nil), 200, "") // also reachable without the prefix
	e.want(e.do("POST", "/host-app/nebula/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	e.want(e.do("PATCH", "/host-app/nebula/v1/extensions/t.plain", "admin-a", map[string]any{"policy": "required"}), 200, "")
	b := e.do("GET", "/host-app/nebula/v1/boot", "user-a", nil)
	got := b.JSON["importMap"].(map[string]any)["imports"].(map[string]any)["@ext/t.plain"]
	if got != "/host-app/nebula/ext/t.plain/1.0.0/web/index.js" {
		t.Errorf("import map entry %v", got)
	}
	e.want(e.do("GET", "/host-app/nebula/ext/t.plain/1.0.0/web/index.js", "user-a", nil), 200, "")
	o := e.do("GET", "/host-app/nebula/openapi.json", "", nil)
	if o.JSON["servers"].([]any)[0].(map[string]any)["url"] != "/host-app/nebula" {
		t.Errorf("servers: %v", o.JSON["servers"])
	}
	if s := e.do("GET", "/host-app/nebula/", "", nil); s.Status != 200 || !strings.Contains(string(s.Raw), "/host-app/nebula/openapi.json") {
		t.Errorf("shell page: %d %s", s.Status, s.Raw)
	}
}

func TestDiscoveryDocuments(t *testing.T) {
	e := newEnv(t, "")
	o := e.do("GET", "/openapi.json", "", nil)
	e.want(o, 200, "")
	if o.JSON["openapi"] != "3.1.0" {
		t.Error("not OpenAPI 3.1")
	}
	l := e.do("GET", "/llms.txt", "", nil)
	for _, want := range []string{"installExtension", "[MCP tool, needs approval]", "(planned, M2b)", "/mcp"} {
		if !strings.Contains(string(l.Raw), want) {
			t.Errorf("llms.txt lacks %q", want)
		}
	}
}
