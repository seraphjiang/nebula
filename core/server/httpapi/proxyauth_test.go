package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

const testSecret = "0123456789abcdef0123456789abcdef-secret"

func TestNewProxyAuthValidation(t *testing.T) {
	if _, err := NewProxyAuth("short", "demo", nil); err == nil {
		t.Error("short secret accepted")
	}
	if _, err := NewProxyAuth(testSecret, "", nil); err == nil {
		t.Error("empty tenant accepted")
	}
	if _, err := NewProxyAuth(testSecret, "demo", nil); err != nil {
		t.Error(err)
	}
}

func req(secret, user string) *http.Request {
	r, _ := http.NewRequest("GET", "/", nil)
	if secret != "" {
		r.Header.Set(HeaderProxySecret, secret)
	}
	if user != "" {
		r.Header.Set(HeaderUser, user)
	}
	return r
}

func TestProxyAuthRules(t *testing.T) {
	pa, _ := NewProxyAuth(testSecret, "demo", []string{"owner@x"})
	for name, r := range map[string]*http.Request{
		"no secret":    req("", "owner@x"),
		"wrong secret": req(strings.Repeat("x", 40), "owner@x"),
		"no user":      req(testSecret, ""),
		"huge user":    req(testSecret, strings.Repeat("u", 300)),
	} {
		if _, ok := pa.Authenticate(r); ok {
			t.Errorf("%s: authenticated", name)
		}
	}
	p, ok := pa.Authenticate(req(testSecret, "owner@x"))
	if !ok || !p.HasScope("admin") || p.TenantID != "demo" {
		t.Errorf("owner: %+v %v", p, ok)
	}
	p, ok = pa.Authenticate(req(testSecret, "someone@else"))
	if !ok || p.HasScope("admin") || p.HasScope("write") || !p.HasScope("read") {
		t.Errorf("non-admin: %+v %v", p, ok)
	}
	// H6: an empty allowlist means nobody is admin...
	closed, _ := NewProxyAuth(testSecret, "demo", nil)
	p, ok = closed.Authenticate(req(testSecret, "anyone"))
	if !ok || p.HasScope("admin") || p.HasScope("write") || !closed.NoAdmins() || closed.EveryoneIsAdmin() {
		t.Errorf("empty allowlist must not grant admin: %+v", p)
	}
	// ...unless dev mode asks for the old open behaviour
	open, _ := NewProxyAuth(testSecret, "demo", nil)
	open.DevEveryoneAdmin()
	if p, _ := open.Authenticate(req(testSecret, "anyone")); !p.HasScope("admin") || !open.EveryoneIsAdmin() {
		t.Error("--dev with no allowlist should make everyone admin")
	}
	// an allowlist always wins, even in dev mode
	both, _ := NewProxyAuth(testSecret, "demo", []string{"owner@x"})
	both.DevEveryoneAdmin()
	if p, _ := both.Authenticate(req(testSecret, "anyone")); p.HasScope("admin") {
		t.Error("allowlist must be enforced even with --dev")
	}
}

func TestProxyAuthOverHTTP(t *testing.T) {
	e := newEnv(t, "/host-app/nebula")
	pa, _ := NewProxyAuth(testSecret, "demo", []string{"owner@x"})
	cat, _ := manifest.Scan(e.dir)
	sp, _ := spec.Parse(api.Spec)
	srv, err := New(Config{Version: "t", AllowUnhandled: true, BasePath: "/host-app/nebula", Auth: []Authenticator{pa}, Modules: []Module{stubDatasources()}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true, BasePath: "/host-app/nebula"}), cat)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	e.ts.Config.Handler = srv

	h := func(user string) []string {
		return []string{HeaderProxySecret, testSecret, HeaderUser, user}
	}
	base := "/host-app/nebula"
	// the bearer tokens from the other environment do not work here, and direct hits without the secret fail
	e.want(e.do("GET", base+"/v1/extensions", "admin-a", nil), 401, "unauthenticated")
	e.want(e.do("GET", base+"/v1/extensions", "", nil, HeaderUser, "owner@x"), 401, "unauthenticated")
	e.want(e.do("GET", base+"/v1/extensions", "", nil, HeaderProxySecret, "wrong-wrong-wrong-wrong-wrong-wrong", HeaderUser, "owner@x"), 401, "unauthenticated")
	// owner installs and approves; another proxied user can only use it
	e.want(e.do("POST", base+"/v1/extensions", "", map[string]any{"id": "t.plain"}, h("owner@x")...), 201, "")
	e.want(e.do("PATCH", base+"/v1/extensions/t.plain", "", map[string]any{"policy": "default-on"}, h("owner@x")...), 200, "")
	e.want(e.do("POST", base+"/v1/extensions", "", map[string]any{"id": "t.perm"}, h("guest@x")...), 403, "insufficient_scope")
	b := e.do("GET", base+"/v1/boot", "", nil, h("guest@x")...)
	e.want(b, 200, "")
	if len(b.JSON["extensions"].([]any)) != 1 || b.JSON["user"].(map[string]any)["id"] != "guest@x" {
		t.Errorf("%s", b.Raw)
	}
	// MCP honours the same identity
	m := e.do("POST", base+"/mcp", "", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, h("guest@x")...)
	if m.Status != 200 || strings.Contains(string(m.Raw), "installExtension") {
		t.Errorf("guest MCP tools: %s", m.Raw)
	}
}
