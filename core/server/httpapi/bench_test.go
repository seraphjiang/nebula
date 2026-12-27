package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func benchServer(b *testing.B) (*Server, *spec.Spec) {
	b.Helper()
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		b.Fatal(err)
	}
	cat, _ := manifest.Scan(b.TempDir())
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	auth := TokenAuth{"bench-token-0123456789abcdef": {TenantID: "bench", UserID: "u", Roles: []string{"admin"}, Scopes: []string{"admin"}}}
	srv, err := New(Config{Version: "bench", AllowUnhandled: true, Auth: []Authenticator{auth}, Modules: []Module{stubDatasources()}}, sp, svc, cat)
	if err != nil {
		b.Fatal(err)
	}
	return srv, sp
}

// BenchmarkMCPToolsList is a full tools/list round trip through the handler (auth, JSON-RPC, tool filter, encode).
func BenchmarkMCPToolsList(b *testing.B) {
	srv, _ := benchServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Authorization", "Bearer bench-token-0123456789abcdef")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			b.Fatalf("status %d %s", w.Code, w.Body.String())
		}
	}
}

func BenchmarkBuildTools(b *testing.B) {
	_, sp := benchServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := buildTools(sp); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkExtensionList is GET /v1/extensions through the handler with the in-memory store.
func BenchmarkExtensionList(b *testing.B) {
	srv, _ := benchServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := httptest.NewRequest("GET", "/v1/extensions", nil)
		r.Header.Set("Authorization", "Bearer bench-token-0123456789abcdef")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			b.Fatalf("status %d %s", w.Code, w.Body.String())
		}
	}
}

// BenchmarkTokenAuth verifies a static bearer token (map lookup plus header parsing).
func BenchmarkTokenAuth(b *testing.B) {
	auth := TokenAuth{"bench-token-0123456789abcdef": {TenantID: "bench", UserID: "u", Scopes: []string{"read"}}}
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer bench-token-0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if p, ok := auth.Authenticate(r); !ok || p.TenantID != "bench" {
			b.Fatal("auth failed")
		}
	}
}

// BenchmarkProxyAuth verifies the trusted-proxy shared secret and identity header.
func BenchmarkProxyAuth(b *testing.B) {
	pa, err := NewProxyAuth("bench-secret-0123456789abcdef0123456789", "bench", []string{"admin@example.test"})
	if err != nil {
		b.Fatal(err)
	}
	r, _ := http.NewRequest("GET", "/", nil)
	r.Header.Set(HeaderProxySecret, "bench-secret-0123456789abcdef0123456789")
	r.Header.Set(HeaderUser, "admin@example.test")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := pa.Authenticate(r); !ok {
			b.Fatal("auth failed")
		}
	}
}

// X38.3: the cost of the per-request authorization path, so X36 and X37 (resource level checks, cached policy) can be
// compared with today's numbers. Authenticate = the credential lookup of the static authenticator (a map read; real token
// verification has its own benchmarks in core/server/auth), Authorize = the scope check of Server.authorize, and the two
// request benchmarks measure the same cheap handler with and without a credential, so their difference is the full cost.

func BenchmarkAuthAuthenticateBearer(b *testing.B) {
	srv, _ := benchServer(b)
	r := httptest.NewRequest("GET", "/v1/version", nil)
	r.Header.Set("Authorization", "Bearer bench-token-0123456789abcdef")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := srv.authenticate(r); !ok {
			b.Fatal("not authenticated")
		}
	}
}

func BenchmarkAuthAuthorizeScope(b *testing.B) {
	srv, sp := benchServer(b)
	op := sp.ByID["getVersion"]
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "bench", UserID: "u", Scopes: []string{"read", "write"}})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := srv.authorize(ctx, op); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAuthRequestPublic(b *testing.B) { benchRequest(b, "/healthz", "") }

func BenchmarkAuthRequestAuthorized(b *testing.B) {
	benchRequest(b, "/v1/version", "Bearer bench-token-0123456789abcdef")
}

func benchRequest(b *testing.B, path, authz string) {
	srv, _ := benchServer(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := httptest.NewRequest("GET", path, nil)
		if authz != "" {
			r.Header.Set("Authorization", authz)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != 200 {
			b.Fatalf("status %d %s", w.Code, w.Body.String())
		}
	}
}
