package feedback

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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

func httpServer(t *testing.T) *httptest.Server {
	t.Helper()
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	auth := httpapi.TokenAuth{
		"alice": {TenantID: "A", UserID: "alice", AuthMethod: tenant.AuthSession, Scopes: []string{"read"}},
		"bob":   {TenantID: "A", UserID: "bob", AuthMethod: tenant.AuthSession, Scopes: []string{"read"}},
		"root":  {TenantID: "A", UserID: "root", AuthMethod: tenant.AuthSession, Scopes: []string{"admin"}},
		"other": {TenantID: "B", UserID: "root", AuthMethod: tenant.AuthSession, Scopes: []string{"admin"}},
	}
	_ = tenant.Principal{}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{s.Module()}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts
}

func do(t *testing.T, ts *httptest.Server, tok, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var m map[string]any
	json.Unmarshal(b, &m)
	return res.StatusCode, m
}

func TestHTTPFlow(t *testing.T) {
	ts := httpServer(t)
	// a user with only the read scope may submit
	code, it := do(t, ts, "alice", "POST", "/v1/feedback", `{"category":"idea","text":"dark mode please","route":"/home"}`)
	if code != 201 {
		t.Fatalf("submit: %d %v", code, it)
	}
	id := it["id"].(string)
	// strict decode: unknown fields are refused
	if c, _ := do(t, ts, "alice", "POST", "/v1/feedback", `{"category":"idea","text":"x","route":"/","admin":true}`); c != 400 && c != 422 {
		t.Errorf("unknown field accepted: %d", c)
	}
	if c, _ := do(t, ts, "alice", "POST", "/v1/feedback", `{"category":"idea","text":"x","route":"/","image":{"mime":"image/gif","data":"AA==","width":1,"height":1}}`); c != 400 && c != 422 {
		t.Errorf("gif accepted: %d", c)
	}
	// oversized body is refused by the server before the handler
	if c, _ := do(t, ts, "alice", "POST", "/v1/feedback", `{"category":"idea","text":"`+strings.Repeat("a", 1<<20)+`","route":"/"}`); c < 400 {
		t.Errorf("1 MiB body accepted: %d", c)
	}
	if c, m := do(t, ts, "bob", "GET", "/v1/feedback/"+id, ""); c != 404 {
		t.Errorf("bob reads alice's: %d %v", c, m)
	}
	if c, _ := do(t, ts, "alice", "GET", "/v1/feedback/"+id, ""); c != 200 {
		t.Errorf("alice reads own: %d", c)
	}
	if c, _ := do(t, ts, "alice", "PATCH", "/v1/feedback/"+id, `{"status":"done"}`); c != 403 {
		t.Errorf("user patch: %d", c)
	}
	if c, _ := do(t, ts, "alice", "GET", "/v1/feedback/export", ""); c != 403 {
		t.Errorf("user export: %d", c)
	}
	if c, m := do(t, ts, "root", "GET", "/v1/feedback/export", ""); c != 200 || m["rows"].(float64) != 1 {
		t.Errorf("admin export: %d %v", c, m)
	}
	if c, m := do(t, ts, "root", "PATCH", "/v1/feedback/"+id, `{"status":"triaged","comment":"on it"}`); c != 200 || m["status"] != "triaged" {
		t.Errorf("admin patch: %d %v", c, m)
	}
	if c, m := do(t, ts, "root", "GET", "/v1/feedback?status=triaged", ""); c != 200 || len(m["items"].([]any)) != 1 || m["counts"].(map[string]any)["triaged"].(float64) != 1 {
		t.Errorf("admin list: %d %v", c, m)
	}
	if c, m := do(t, ts, "other", "GET", "/v1/feedback", ""); c != 200 || len(m["items"].([]any)) != 0 {
		t.Errorf("other tenant: %d %v", c, m)
	}
	if c, _ := do(t, ts, "alice", "DELETE", "/v1/feedback/"+id, ""); c != 403 {
		t.Errorf("user delete: %d", c)
	}
	if c, _ := do(t, ts, "root", "DELETE", "/v1/feedback/"+id, ""); c != 204 {
		t.Errorf("admin delete: %d", c)
	}
	if c, _ := do(t, ts, "root", "GET", "/v1/feedback/not-an-id", ""); c < 400 {
		t.Errorf("bad id accepted: %d", c)
	}
}

func TestHTTPSubmitRefusesAPITokens(t *testing.T) {
	cat, _ := manifest.Scan(t.TempDir())
	sp, _ := spec.Parse(api.Spec)
	s, _, _ := newSvc(t, func(l *Limits) { l.RatePerHour = 0 })
	auth := httpapi.TokenAuth{
		"sess":   {TenantID: "A", UserID: "u", Roles: []string{"member"}, AuthMethod: tenant.AuthSession, Scopes: []string{"read"}},
		"static": {TenantID: "A", UserID: "u", Roles: []string{"member"}, Scopes: []string{"read"}},
		"tok":    {TenantID: "A", UserID: "u", Roles: []string{"member"}, AuthMethod: tenant.AuthToken, Scopes: []string{"read", "write", "admin"}},
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{s.Module()}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	body := `{"category":"idea","text":"hi","route":"/"}`
	if c, m := do(t, ts, "sess", "POST", "/v1/feedback", body); c != 201 {
		t.Errorf("session: %d %v", c, m)
	}
	if c, m := do(t, ts, "tok", "POST", "/v1/feedback", body); c != 403 {
		t.Errorf("token (even admin scope): %d %v", c, m)
	}
	// R38-02: a static operator token (no auth method) is not a person's browser session
	if c, m := do(t, ts, "static", "POST", "/v1/feedback", body); c != 403 {
		t.Errorf("static operator token: %d %v", c, m)
	}
}
