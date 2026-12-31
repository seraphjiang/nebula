package sbx

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

func TestMintVerifyRoundTripBindsTheTriple(t *testing.T) {
	m := NewMinter(nil)
	tok, c, err := m.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"write", "read", "admin", "read"}, Perms: []string{"kv"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Scopes, ",") != "read,write" {
		t.Errorf("admin must never ride in a token: %v", c.Scopes)
	}
	got, err := m.Verify(tok)
	if err != nil || got.Tenant != "A" || got.User != "u" || got.Ext != "acme.viz-x" || got.ID == "" {
		t.Fatalf("%+v %v", got, err)
	}
	p := PrincipalOf(got)
	if p.ExtID != "acme.viz-x" || p.AuthMethod != tenant.AuthExtBound || len(p.Roles) != 0 || p.HasScope("admin") || p.Datasources == nil || len(p.Datasources) != 0 {
		t.Errorf("principal: %+v", p)
	}
	if !p.AuthMethod.Automated() {
		t.Error("an extension-bound principal is automated for every person/automation rule")
	}
}

func TestForgedTokensAreRejected(t *testing.T) {
	m, other := NewMinter(nil), NewMinter(nil)
	tok, _, _ := m.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"read"}, Perms: []string{"kv"}})
	foreign, _, _ := other.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"read"}, Perms: []string{"kv"}})
	parts := strings.Split(tok, ".") // nbx1 <payload> <sig>
	forge := func(edit func(c map[string]any)) string {
		raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
		var c map[string]any
		_ = json.Unmarshal(raw, &c)
		edit(c)
		b, _ := json.Marshal(c)
		return "nbx1." + base64.RawURLEncoding.EncodeToString(b) + "." + parts[2] // the old signature over other claims
	}
	for name, bad := range map[string]string{
		"another extension id":  forge(func(c map[string]any) { c["e"] = "acme.other" }),
		"another tenant":        forge(func(c map[string]any) { c["t"] = "B" }),
		"admin scope":           forge(func(c map[string]any) { c["s"] = []string{"admin"} }),
		"later expiry":          forge(func(c map[string]any) { c["x"] = time.Now().Add(100 * time.Hour).Unix() }),
		"signed by another key": foreign,
		"no signature":          "nbx1." + parts[1],
		"empty":                 "",
		"only the prefix":       "nbx1.",
		"wrong prefix":          "nbx2." + parts[1] + "." + parts[2],
		"extra part":            tok + ".x",
		"too long":              "nbx1." + strings.Repeat("a", 2000) + ".b",
		"signature of nothing":  "nbx1." + parts[1] + ".AAAA",
	} {
		if _, err := m.Verify(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// the header cannot name an extension either: the only source is the verified token
	r := httptest.NewRequest("GET", "/x", nil)
	r.Header.Set("Authorization", "Bearer "+forge(func(c map[string]any) { c["e"] = "acme.other" }))
	if _, ok := m.Authenticate(r); ok {
		t.Error("Authenticate accepted a forged token")
	}
}

func TestTokensExpire(t *testing.T) {
	m := NewMinter(nil)
	now := time.Now()
	m.Now = func() time.Time { return now }
	tok, _, _ := m.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"read"}, Perms: []string{"kv"}})
	m.Now = func() time.Time { return now.Add(TokenTTL + time.Second) }
	if _, err := m.Verify(tok); err != ErrExpired {
		t.Errorf("expired token: %v", err)
	}
}

func TestMintRefusesBadInput(t *testing.T) {
	m := NewMinter(nil)
	for _, c := range []Claims{{User: "u", Ext: "a.b", Scopes: []string{"read"}}, {Tenant: "A", Ext: "a.b", Scopes: []string{"read"}}, {Tenant: "A", User: "u", Ext: "not an id", Scopes: []string{"read"}}, {Tenant: "A", User: "u", Ext: "a.b", Scopes: []string{"admin"}}} {
		if _, _, err := m.Mint(c); err == nil {
			t.Errorf("minted %+v", c)
		}
	}
}

func TestSharedKeyKeepsTokensValidAcrossMinters(t *testing.T) {
	k := []byte(strings.Repeat("k", 40))
	a, b := NewMinter(k), NewMinter(k)
	tok, _, _ := a.Mint(Claims{Tenant: "A", User: "u", Ext: "a.b", Scopes: []string{"read"}, Perms: []string{"kv"}})
	if _, err := b.Verify(tok); err != nil {
		t.Errorf("a configured key must verify on another node: %v", err)
	}
}

func TestFrameDocumentHeadersAndHashPin(t *testing.T) {
	f := NewFrame()
	h := f.Handler(func(*http.Request) string { return "'self'" })
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+FramePath+"{rev}/frame.html", h)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", f.Path(), nil))
	if w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{"sandbox allow-scripts", "default-src 'none'", "connect-src 'none'", "frame-src 'none'", "worker-src 'none'", "object-src 'none'", "form-action 'none'", "base-uri 'none'", "frame-ancestors 'self'", "script-src " + f.Hash + " blob:"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP lacks %q: %s", want, csp)
		}
	}
	for _, bad := range []string{"'unsafe-eval'", "script-src 'unsafe-inline'", "script-src 'self'", "allow-same-origin", "*"} {
		if strings.Contains(csp, bad) {
			t.Errorf("CSP must not contain %q: %s", bad, csp)
		}
	}
	for k, v := range map[string]string{"Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Cross-Origin-Opener-Policy": "same-origin", "X-DNS-Prefetch-Control": "off"} {
		if w.Header().Get(k) != v {
			t.Errorf("%s = %q", k, w.Header().Get(k))
		}
	}
	if w.Header().Get("Set-Cookie") != "" || !strings.Contains(w.Header().Get("Permissions-Policy"), "camera=()") {
		t.Error("never a cookie; permissions policy denies the sensors")
	}
	// the hash in the CSP is the sha256 of the inline script that is actually in the document
	body := w.Body.String()
	i, j := strings.Index(body, "<script>"), strings.LastIndex(body, "</script>")
	if i < 0 || j < i || strings.Count(body, "<script") != 1 || strings.Count(body, "</script") != 1 {
		t.Fatalf("exactly one inline script: %q", body[:min(len(body), 200)])
	}
	sum := sha256.Sum256([]byte(body[i+len("<script>") : j]))
	if f.Hash != "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'" || !strings.Contains(csp, f.Hash) {
		t.Errorf("the CSP hash does not match the script in the document")
	}
	if strings.Contains(body, "src=") || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Error("the document loads nothing and names no host")
	}
	// a stale or made up revision is a 404 (a URL cannot pin an old runtime)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", FramePath+"0000/frame.html", nil))
	if w.Code != 404 {
		t.Errorf("other revision: %d", w.Code)
	}
	if !strings.HasPrefix(body, "<!doctype html>") {
		t.Error("standards mode")
	}
}

func TestFrameCSPForASeparateShellOrigin(t *testing.T) {
	s := New(Config{Origin: "https://sbx.example.net", ShellOrigin: "https://app.example.com"}, nil, nil, nil)
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	s.Module().Routes(mux, "")
	mux.ServeHTTP(w, httptest.NewRequest("GET", s.Frame().Path(), nil))
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors https://app.example.com") {
		t.Errorf("%s", w.Header().Get("Content-Security-Policy"))
	}
	if got := s.Module().FrameSrc(httptest.NewRequest("GET", "http://x/", nil)); got != "https://sbx.example.net"+FramePath {
		t.Errorf("shell frame-src must be the exact frame host and path: %q", got)
	}
	if s.Info().FrameURL != "https://sbx.example.net"+s.Frame().Path() || !s.Info().SeparateSite {
		t.Errorf("%+v", s.Info())
	}
}

func TestRegistrableAndSameSite(t *testing.T) {
	for _, c := range []struct {
		a, b string
		same bool
	}{
		{"https://nebula.example.com", "https://sbx.example.com", true},
		{"https://nebula.example.com", "https://nebula-sbx.example.net", false},
		{"https://app.example.co.uk", "https://sbx.example.co.uk", true},
		{"https://app.example.co.uk", "https://sbx.other.co.uk", false},
		{"http://localhost:8080", "http://localhost:9090", true},
		{"http://localhost:8080", "http://127.0.0.1:9090", false},
	} {
		if SameSite(c.a, c.b) != c.same {
			t.Errorf("%s vs %s", c.a, c.b)
		}
	}
	if _, err := NormalizeOrigin("https://x.example/path"); err == nil {
		t.Error("an origin has no path")
	}
	if o, err := NormalizeOrigin("https://x.example/"); err != nil || o != "https://x.example" {
		t.Errorf("%q %v", o, err)
	}
	for _, bad := range []string{"https://*.example", "javascript:alert(1)", "https://u:p@x.example", "https://x.example; script-src *", "ftp://x"} {
		if _, err := NormalizeOrigin(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// fakeMap is the permission to operation map the server would give the handler: kv opens the storage operations, nothing else opens anything.
func fakeMap(perm string) []httpapi.ExtOperation {
	if perm != "kv" {
		return nil
	}
	return []httpapi.ExtOperation{{ID: "extStorageGet", Method: "GET", Path: "/v1/ext-storage/{extId}/{scope}/{key}", Permission: "kv"}}
}

type fakeGuard map[string][]string

func (g fakeGuard) CallerGrants(_ context.Context, id string) ([]string, bool) {
	v, ok := g[id]
	return v, ok
}

type rec struct{ e []audit.Entry }

func (r *rec) Record(_ context.Context, e audit.Entry) error { r.e = append(r.e, e); return nil }

func TestMintHandlerRules(t *testing.T) {
	a := &rec{}
	s := New(Config{}, nil, fakeGuard{"acme.kv": {"kv", "viz:render"}, "acme.nokv": {"viz:render"}}, a)
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"read", "write"}})
	call := func(ctx context.Context, id, body string) (any, error) {
		return s.mint(ctx, &httpapi.Request{Path: map[string]string{"id": id}, Body: json.RawMessage(body), ExtOps: fakeMap})
	}
	out, err := call(ctx, "acme.kv", `{"scopes":["read","write"]}`)
	if err != nil {
		t.Fatal(err)
	}
	m := out.(Minted)
	if c, err := s.Minter().Verify(m.Token); err != nil || c.Ext != "acme.kv" || c.Tenant != "A" || c.User != "u" {
		t.Errorf("%+v %v", c, err)
	}
	if len(a.e) != 1 || a.e[0].Action != "ext.token.mint" || a.e[0].Target != "acme.kv" {
		t.Errorf("mint is audited: %+v", a.e)
	}
	if _, err := call(ctx, "acme.nokv", ``); err == nil {
		t.Error("an extension without kv gets no token")
	}
	if _, err := call(ctx, "acme.unknown", ``); err == nil {
		t.Error("an extension that is not installed gets no token")
	}
	if _, err := call(ctx, "acme.kv", `{"scopes":["admin"]}`); err == nil {
		t.Error("admin cannot be requested")
	}
	if _, err := call(ctx, "acme.kv", `{"extra":1}`); err == nil {
		t.Error("closed body")
	}
	// X32.2c: the answer lists the permissions and the operations they open; a permission the extension lacks, or that opens nothing, is refused
	if len(m.Permissions) != 1 || m.Permissions[0] != "kv" || len(m.Operations) != 1 || m.Operations[0].ID != "extStorageGet" {
		t.Errorf("map in the answer: %+v", m)
	}
	if c, _ := s.Minter().Verify(m.Token); strings.Join(c.Perms, ",") != "kv" {
		t.Errorf("claims: %+v", c)
	}
	if _, err := call(ctx, "acme.kv", `{"permissions":["alerts:read"]}`); err == nil || !strings.Contains(err.Error(), "not been granted") {
		t.Errorf("an ungranted permission: %v", err)
	}
	if _, err := call(ctx, "acme.kv", `{"permissions":["viz:render"]}`); err == nil || !strings.Contains(err.Error(), "not been granted") && !strings.Contains(err.Error(), "no operation") {
		t.Errorf("a granted permission that opens no operation: %v", err)
	}
	if _, err := call(ctx, "acme.kv", `{"permissions":["Not A Perm"]}`); err == nil {
		t.Error("a malformed permission")
	}
	// allGranted: every granted permission that opens an operation (viz:render opens none here), never together with an explicit list, never empty
	if out, err := call(ctx, "acme.kv", `{"allGranted":true}`); err != nil || strings.Join(out.(Minted).Permissions, ",") != "kv" {
		t.Errorf("allGranted: %+v %v", out, err)
	}
	if _, err := call(ctx, "acme.kv", `{"allGranted":true,"permissions":["kv"]}`); err == nil {
		t.Error("allGranted and permissions together")
	}
	if _, err := call(ctx, "acme.nokv", `{"allGranted":true}`); err == nil || !strings.Contains(err.Error(), "none of the permissions") {
		t.Errorf("allGranted with nothing that opens an operation: %v", err)
	}
	// a read only session cannot get a write token
	ro := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"read"}})
	out, err = call(ro, "acme.kv", `{"scopes":["read","write"]}`)
	if err != nil || strings.Join(out.(Minted).Scopes, ",") != "read" {
		t.Errorf("the token never holds more than the session: %+v %v", out, err)
	}
	// an extension-bound principal cannot mint
	eb := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"read"}, ExtID: "acme.kv"})
	if _, err := call(eb, "acme.kv", ``); err == nil {
		t.Error("an extension token must not mint")
	}
}

// R49-09: a short configured key is refused, not silently replaced.
func TestValidateKeyRefusesAShortKey(t *testing.T) {
	if ValidateKey([]byte("short")) == nil {
		t.Fatal("a short key was accepted")
	}
	if ValidateKey(nil) != nil || ValidateKey([]byte(strings.Repeat("k", 32))) != nil {
		t.Fatal("empty and 32 byte keys are valid")
	}
}

// X32.2c: the permissions of a token are signed claims; they cannot be added, widened or dropped without the key, and a token without any is no token.
func TestTokenPermissionsAreSignedAndRequired(t *testing.T) {
	m := NewMinter(nil)
	tok, c, err := m.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"read"}, Perms: []string{"kv", "kv", "alerts:read"}})
	if err != nil || strings.Join(c.Perms, ",") != "alerts:read,kv" {
		t.Fatalf("deduplicated and sorted: %+v %v", c, err)
	}
	p := PrincipalOf(c)
	if strings.Join(p.ExtPerms, ",") != "alerts:read,kv" || !strings.HasPrefix(p.TokenID, "ext:") {
		t.Errorf("principal: %+v", p)
	}
	parts := strings.Split(tok, ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var cl map[string]any
	_ = json.Unmarshal(raw, &cl)
	cl["p"] = []string{"kv", "access:admin"}
	b, _ := json.Marshal(cl)
	if _, err := m.Verify("nbx1." + base64.RawURLEncoding.EncodeToString(b) + "." + parts[2]); err == nil {
		t.Error("a token with permissions added after signing verified")
	}
	for name, bad := range map[string][]string{"none": nil, "malformed": {"KV!"}, "too many": manyPerms(MaxPerms + 1)} {
		if _, _, err := m.Mint(Claims{Tenant: "A", User: "u", Ext: "acme.viz-x", Scopes: []string{"read"}, Perms: bad}); err == nil {
			t.Errorf("%s: minted", name)
		}
	}
	// A token signed without permissions (the format before X32.2c, or a bug) does not verify.
	cl2 := map[string]any{"t": "A", "u": "u", "e": "acme.viz-x", "s": []string{"read"}, "i": time.Now().Unix(), "x": time.Now().Add(time.Minute).Unix(), "j": "z"}
	b2, _ := json.Marshal(cl2)
	p2 := base64.RawURLEncoding.EncodeToString(b2)
	if _, err := m.Verify("nbx1." + p2 + "." + base64.RawURLEncoding.EncodeToString(m.mac(p2))); err == nil {
		t.Error("a correctly signed token with no permissions verified")
	}
}

func manyPerms(n int) []string {
	var o []string
	for i := 0; i < n; i++ {
		o = append(o, "perm"+strings.Repeat("a", i+1))
	}
	return o
}
