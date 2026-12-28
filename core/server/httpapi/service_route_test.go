package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type routeSpy struct {
	allowed func(string) bool
	tok     tenant.Principal
}

func (r *routeSpy) SetServiceRoutes(f func(string) bool) { r.allowed = f }
func (r *routeSpy) Authenticate(req *http.Request) (tenant.Principal, bool) {
	if req.Header.Get("Authorization") == "Bearer svc" {
		return r.tok, true
	}
	return tenant.Principal{}, false
}

// S-087: a service principal is valid only on operations marked x-nebula-service, whatever module produced it (second barrier in the
// server), and an authenticator that implements ServiceRouteAware is told the allowlist.
func TestServicePrincipalOnlyReachesFlaggedOperations(t *testing.T) {
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(t.TempDir())
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	spy := &routeSpy{tok: tenant.Principal{AuthMethod: tenant.AuthService, TenantID: "A", UserID: "svc:si_x", Roles: []string{}, Scopes: []string{"read", "query", "run", "write"}, Datasources: []string{}}}
	srv, err := New(Config{Version: "test", AllowUnhandled: true, Auth: []Authenticator{spy}, Modules: []Module{stubDatasources()}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	if spy.allowed == nil {
		t.Fatal("the authenticator was not given the service route allowlist")
	}
	if !spy.allowed("GET /v1/version") || spy.allowed("GET /v1/auth/me") || spy.allowed("POST /v1/tokens") || spy.allowed("") {
		t.Fatal("allowlist content is wrong")
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	get := func(method, path string) int {
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer svc")
		req.Header.Set("Content-Type", "application/json")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := get("GET", "/v1/version"); c != 200 {
		t.Fatalf("flagged operation: %d", c)
	}
	for _, c := range []struct{ m, p string }{{"GET", "/v1/auth/me"}, {"GET", "/v1/tokens"}, {"POST", "/v1/tokens"}, {"GET", "/v1/workflows"}, {"GET", "/v1/service-identities"},
		{"POST", "/v1/service-identities"}, {"GET", "/v1/config"}, {"POST", "/mcp"}, {"GET", "/v1/boot"}} {
		if got := get(c.m, c.p); got != 401 {
			t.Errorf("%s %s with a service principal: %d, want 401", c.m, c.p, got)
		}
	}
}
