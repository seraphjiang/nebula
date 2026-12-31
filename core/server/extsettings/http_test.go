package extsettings_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/extsettings"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/sbx"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type grants map[string][]string

func (g grants) CallerGrants(_ context.Context, id string) ([]string, bool) {
	v, ok := g[id]
	return v, ok
}

type guard struct {
	g  grants
	sc *manifest.SettingsSchema
}

func (g guard) SettingsFor(_ context.Context, id string) (*manifest.SettingsSchema, []string, bool) {
	v, ok := g.g[id]
	return g.sc, v, ok
}

// The two operations over the real HTTP layer: an extension-bound token reaches them only for the permission "settings" and only for its own id.
func TestOverHTTPWithExtensionBoundTokens(t *testing.T) {
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := manifest.ParseSettings(json.RawMessage(`{"type":"object","properties":{"title":{"type":"string","scope":"tenant","default":"Hi"},"dense":{"type":"boolean","scope":"user","default":false}}}`))
	if err != nil {
		t.Fatal(err)
	}
	g := grants{"acme.a": {"settings", "viz:render", "kv"}, "acme.b": {"settings", "kv"}, "acme.nosettings": {"kv"}}
	svc, err := extsettings.Open("", extsettings.Options{Guard: guard{g, sc}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	sb := sbx.New(sbx.Config{}, nil, g, nil)
	auth := httpapi.TokenAuth{
		"u":   {TenantID: "A", UserID: "u", Scopes: []string{"read", "write"}},
		"adm": {TenantID: "A", UserID: "adm", Scopes: []string{"admin"}, Roles: []string{"admin"}},
		"v":   {TenantID: "B", UserID: "v", Scopes: []string{"read", "write"}},
		"ro":  {TenantID: "A", UserID: "ro", Scopes: []string{"read"}},
		"vs":  {TenantID: "A", UserID: "vs", Scopes: []string{"read"}, AuthMethod: tenant.AuthSession},
		"vt":  {TenantID: "A", UserID: "vs", Scopes: []string{"read"}, AuthMethod: tenant.AuthToken},
		"vsb": {TenantID: "B", UserID: "vs", Scopes: []string{"read"}, AuthMethod: tenant.AuthSession},
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{svc.Module(), sb.Module()}}, sp,
		extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	do := func(tok, method, path, body string, hdr ...string) (int, string) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+tok)
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	mint := func(session, ext, perms string) string {
		c, b := do(session, "POST", "/v1/extensions/"+ext+"/sandbox-token", `{"scopes":["read","write"],"permissions":`+perms+`}`)
		if c != 200 {
			t.Fatalf("mint %s: %d %s", ext, c, b)
		}
		var m struct{ Token string }
		_ = json.Unmarshal([]byte(b), &m)
		return m.Token
	}
	ta, tb := mint("u", "acme.a", `["settings"]`), mint("u", "acme.b", `["settings"]`)
	kvOnly := mint("u", "acme.a", `["kv"]`)
	const a, b = "/v1/ext-settings/acme.a", "/v1/ext-settings/acme.b"

	// minting needs the permission to be granted, and the operation to name it
	if c, _ := do("u", "POST", "/v1/extensions/acme.nosettings/sandbox-token", `{"permissions":["settings"]}`); c != 403 {
		t.Fatalf("minting an ungranted permission: %d", c)
	}
	if c, body := do(ta, "GET", a, ""); c != 200 || !strings.Contains(body, `"Hi"`) {
		t.Fatalf("own read: %d %s", c, body)
	}
	if c, body := do(ta, "PUT", a, `{"values":{"dense":true}}`); c != 200 || !strings.Contains(body, `"dense":true`) {
		t.Fatalf("own user write: %d %s", c, body)
	}
	if c, body := do(ta, "PUT", a, `{"values":{"title":"hijack"}}`); c != 403 {
		t.Fatalf("a token never writes tenant scope: %d %s", c, body)
	}
	// p112b: a signed-in viewer (read scope only) sets their OWN user scope values and nothing else; a read only token of the same person does not
	if c, body := do("vs", "PUT", a, `{"values":{"dense":true}}`); c != 200 || !strings.Contains(body, `"dense":true`) {
		t.Fatalf("a viewer session writes their own user scope: %d %s", c, body)
	}
	if c, body := do("vs", "PUT", a+"?dryRun=true", `{"values":{"dense":false}}`); c != 200 {
		t.Fatalf("a viewer's dry run: %d %s", c, body)
	}
	if c, body := do("vs", "GET", a, ""); c != 200 || !strings.Contains(body, `"dense":true`) {
		t.Fatalf("the dry run stored nothing: %d %s", c, body)
	}
	for _, body := range []string{`{"values":{"title":"hijack"}}`, `{"values":{"dense":false,"title":"hijack"}}`} {
		if c, b := do("vs", "PUT", a, body); c != 403 || !strings.Contains(b, "ext_settings_forbidden") {
			t.Fatalf("a viewer never writes tenant scope: %d %s", c, b)
		}
	}
	for tok, name := range map[string]string{"vt": "a read only API token", "ro": "a read only static credential"} {
		if c, b := do(tok, "PUT", a, `{"values":{"dense":false}}`); c != 403 || !strings.Contains(b, "ext_settings_forbidden") {
			t.Fatalf("%s must not write: %d %s", name, c, b)
		}
	}
	if c, body := do("vt", "GET", a, ""); c != 200 || !strings.Contains(body, `"dense":true`) {
		t.Fatalf("the same person's token still reads it: %d %s", c, body)
	}
	if c, body := do("vsb", "GET", a, ""); c != 404 && !(c == 200 && !strings.Contains(body, `"dense":true`)) {
		t.Fatalf("the same person id in another workspace: %d %s", c, body)
	}
	if c, b := do("vsb", "PUT", a, `{"values":{"dense":false}}`); c == 200 && strings.Contains(b, `"dense":true`) {
		t.Fatalf("another workspace shares the row: %d %s", c, b)
	}
	if c, body := do("ro", "GET", a, ""); c != 200 || strings.Contains(body, `"dense":true`) {
		t.Fatalf("another person sees the viewer's value: %d %s", c, body)
	}
	// an extension token the viewer is given can write only what the viewer holds: nothing without the write scope
	if tv := mint("vs", "acme.a", `["settings"]`); true {
		if c, b := do(tv, "PUT", a, `{"values":{"dense":false}}`); c != 403 {
			t.Fatalf("a viewer's extension token writes: %d %s", c, b)
		}
	}
	// another extension's settings, with the token or with the old header
	if c, _ := do(ta, "GET", b, ""); c != 403 {
		t.Fatalf("foreign read: %d", c)
	}
	if c, _ := do(ta, "PUT", b, `{"values":{"dense":true}}`); c != 403 {
		t.Fatalf("foreign write: %d", c)
	}
	if c, _ := do(ta, "GET", b, "", "X-Nebula-Ext", "acme.b"); c != 403 {
		t.Fatalf("header forgery: %d", c)
	}
	if c, _ := do(tb, "GET", a, ""); c != 403 {
		t.Fatalf("B reads A: %d", c)
	}
	// a token without the permission reaches neither operation
	if c, _ := do(kvOnly, "GET", a, ""); c != 401 && c != 403 {
		t.Fatalf("a kv token reads settings: %d", c)
	}
	if c, _ := do(kvOnly, "PUT", a, `{"values":{"dense":true}}`); c != 401 && c != 403 {
		t.Fatalf("a kv token writes settings: %d", c)
	}
	// the person's own session: sees the same user row; a reader without write may read but not write
	if c, body := do("u", "GET", a, ""); c != 200 || !strings.Contains(body, `"dense":true`) {
		t.Fatalf("session read: %d %s", c, body)
	}
	if c, _ := do("ro", "PUT", a, `{"values":{"dense":true}}`); c != 403 {
		t.Fatalf("read scope may not write: %d", c)
	}
	// another person and another tenant
	if c, body := do("adm", "GET", a, ""); c != 200 || !strings.Contains(body, `"dense":false`) {
		t.Fatalf("another person sees their own value: %d %s", c, body)
	}
	if c, body := do("adm", "PUT", a, `{"values":{"title":"Admin"}}`); c != 200 {
		t.Fatalf("admin tenant write: %d %s", c, body)
	}
	if c, body := do("ro", "GET", a, ""); c != 200 || !strings.Contains(body, `"Admin"`) {
		t.Fatalf("tenant value visible to a reader: %d %s", c, body)
	}
	// tenant B has the same extension in this fake, but not tenant A's values
	if c, body := do("v", "GET", a, ""); c != 200 || strings.Contains(body, `"Admin"`) {
		t.Fatalf("cross tenant: %d %s", c, body)
	}
	// hostile bodies over the wire
	for _, bad := range []string{`{"values":{"__proto__":{"x":1}}}`, `{"values":{"constructor":1}}`, `{"values":{"title":"a","title":"b"}}`, `{"values":[]}`, `[]`, `not json`} {
		if c, _ := do("adm", "PUT", a, bad); c < 400 || c >= 500 {
			t.Fatalf("%s: %d", bad, c)
		}
	}
	if c, body := do("adm", "GET", a, ""); c != 200 || !strings.Contains(body, `"Admin"`) {
		t.Fatalf("hostile bodies changed state: %s", body)
	}
}
