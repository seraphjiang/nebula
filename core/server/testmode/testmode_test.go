package testmode

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

func server(t *testing.T, o Options) *httptest.Server {
	t.Helper()
	o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	m, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(t.TempDir())
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, BasePath: o.BasePath, Modules: []httpapi.Module{m}}, sp,
		extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv) // listens on 127.0.0.1
	t.Cleanup(ts.Close)
	return ts
}

func login(t *testing.T, base, role, tn string, hdr map[string]string) (*http.Response, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"role": role, "tenant": tn})
	req, _ := http.NewRequest("POST", base+LoginPath, bytes.NewReader(b))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res, out
}

func get(t *testing.T, url string, hdr map[string]string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestDisabledHasNoRouteAndNoAuthenticator(t *testing.T) {
	ts := server(t, Options{Enabled: false, Addr: "0.0.0.0:80"}) // a non-loopback address is fine when the module is off
	res, _ := login(t, ts.URL, "admin", "t1", nil)
	if res.StatusCode != 404 {
		t.Fatalf("disabled test login must not exist, got %d", res.StatusCode)
	}
	m, _ := New(Options{Enabled: false})
	if len(m.Authenticators) != 0 || m.Routes != nil {
		t.Fatal("a disabled module must register nothing")
	}
}

func TestRefusesNonLoopbackListeners(t *testing.T) {
	for _, a := range []string{"0.0.0.0:8210", ":8210", "[::]:8210", "10.1.2.3:80", "example.com:80", "localhost:8210", "127.0.0.1", "", "192.168.0.1:1"} {
		if _, err := New(Options{Enabled: true, Addr: a}); err == nil {
			t.Errorf("addr %q must be refused in test mode", a)
		}
	}
	for _, a := range []string{"127.0.0.1:0", "127.0.0.1:8210", "[::1]:8210", "127.5.5.5:1"} {
		if _, err := New(Options{Enabled: true, Addr: a}); err != nil {
			t.Errorf("addr %q must be accepted: %v", a, err)
		}
	}
}

func TestLoginIssuesRoleScopedTenantBoundSession(t *testing.T) {
	ts := server(t, Options{Enabled: true, Addr: "127.0.0.1:1"})
	for role, scopes := range Roles {
		res, out := login(t, ts.URL, role, "acme", nil)
		if res.StatusCode != 200 || out["tenant"] != "acme" || out["role"] != role {
			t.Fatalf("%s: %d %v", role, res.StatusCode, out)
		}
		tok, _ := out["token"].(string)
		if len(tok) < 32 {
			t.Fatalf("token too short")
		}
		if got := get(t, ts.URL+"/v1/extensions", map[string]string{"Authorization": "Bearer " + tok}); got != 200 {
			t.Errorf("%s bearer: status %d", role, got)
		}
		var cookie *http.Cookie
		for _, c := range res.Cookies() {
			if c.Name == CookieName {
				cookie = c
			}
		}
		if cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Value != tok {
			t.Fatalf("%s cookie: %+v", role, cookie)
		}
		if got := get(t, ts.URL+"/v1/extensions", map[string]string{"Cookie": CookieName + "=" + tok}); got != 200 {
			t.Errorf("%s cookie: status %d", role, got)
		}
		_ = scopes
	}
	// the viewer may read but not write; the admin may do admin things
	_, v := login(t, ts.URL, "viewer", "", nil)
	if v["tenant"] != "test" {
		t.Errorf("default tenant: %v", v["tenant"])
	}
	if got := get(t, ts.URL+"/v1/config", map[string]string{"Authorization": "Bearer " + v["token"].(string)}); got != 403 {
		t.Errorf("viewer must not reach admin config, got %d", got)
	}
	_, a := login(t, ts.URL, "admin", "acme", nil)
	if got := get(t, ts.URL+"/v1/config", map[string]string{"Authorization": "Bearer " + a["token"].(string)}); got == 401 || got == 403 { // 501: no config handler in this bare server, but auth and scope passed
		t.Errorf("admin config: %d", got)
	}
	if got := get(t, ts.URL+"/v1/extensions", map[string]string{"Authorization": "Bearer nope"}); got != 401 {
		t.Errorf("unknown token: %d", got)
	}
}

func TestLoginValidationAndProxyHeaders(t *testing.T) {
	ts := server(t, Options{Enabled: true, Addr: "127.0.0.1:1"})
	if res, _ := login(t, ts.URL, "root", "x", nil); res.StatusCode != 400 {
		t.Errorf("unknown role: %d", res.StatusCode)
	}
	if res, _ := login(t, ts.URL, "admin", "../evil", nil); res.StatusCode != 400 {
		t.Errorf("bad tenant: %d", res.StatusCode)
	}
	// a proxy in front of the loopback listener must not turn this into a remote login
	for _, h := range []string{"X-Forwarded-For", "Forwarded", "X-Real-Ip", "X-Forwarded-Host"} {
		if res, _ := login(t, ts.URL, "admin", "x", map[string]string{h: "203.0.113.9"}); res.StatusCode != 403 {
			t.Errorf("%s must be refused, got %d", h, res.StatusCode)
		}
	}
	_, out := login(t, ts.URL, "admin", "x", nil)
	tok := out["token"].(string)
	if got := get(t, ts.URL+"/v1/extensions", map[string]string{"Authorization": "Bearer " + tok, "X-Forwarded-For": "203.0.113.9"}); got != 401 {
		t.Errorf("an issued token must not work through a proxy, got %d", got)
	}
}

func TestLogoutRevokesAndBasePath(t *testing.T) {
	ts := server(t, Options{Enabled: true, Addr: "127.0.0.1:1", BasePath: "/nb"})
	res, out := login(t, ts.URL+"/nb", "editor", "x", nil)
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	if res.Cookies()[0].Path != "/nb/" {
		t.Errorf("cookie path %q", res.Cookies()[0].Path)
	}
	tok := out["token"].(string)
	req, _ := http.NewRequest("POST", ts.URL+"/nb"+LogoutPath, nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: tok})
	r, _ := http.DefaultClient.Do(req)
	r.Body.Close()
	if got := get(t, ts.URL+"/nb/v1/extensions", map[string]string{"Authorization": "Bearer " + tok}); got != 401 {
		t.Errorf("revoked token still works: %d", got)
	}
}

// R57-02: a page using DNS rebinding reaches the loopback listener with a foreign Host.
func TestForeignHostRefused(t *testing.T) {
	ts := server(t, Options{Enabled: true, Addr: "127.0.0.1:1"})
	b, _ := json.Marshal(map[string]string{"role": "admin", "tenant": "x"})
	req, _ := http.NewRequest("POST", ts.URL+LoginPath, bytes.NewReader(b))
	req.Host = "evil.example"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("login with Host evil.example: %d", res.StatusCode)
	}
	_, out := login(t, ts.URL, "admin", "x", nil)
	req, _ = http.NewRequest("GET", ts.URL+"/v1/extensions", nil)
	req.Header.Set("Authorization", "Bearer "+out["token"].(string))
	req.Host = "evil.example"
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Errorf("an issued token with Host evil.example: %d", res.StatusCode)
	}
}
