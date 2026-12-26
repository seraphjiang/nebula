package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func moduleServer(t *testing.T, mods ...Module) (*Server, error) {
	t.Helper()
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{})
	auth := TokenAuth{"adm": {TenantID: "A", UserID: "u", Scopes: []string{"admin"}}}
	return New(Config{Version: "t", AllowUnhandled: true, Auth: []Authenticator{auth}, Modules: append([]Module{stubDatasources("listDatasources")}, mods...)}, sp, svc, cat)
}

func TestModuleHandlersAndRoutes(t *testing.T) {
	m := Module{
		Name: "m",
		Handlers: map[string]Handler{"listDatasources": func(ctx context.Context, r *Request) (any, error) {
			return map[string]any{"items": []any{}, "from": "module"}, nil
		}},
		Routes: func(mux *http.ServeMux, base string) {
			mux.HandleFunc("GET /module-route", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hi")) })
		},
	}
	srv, err := moduleServer(t, m)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/v1/datasources", nil)
	req.Header.Set("Authorization", "Bearer adm")
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("module handler not used: %v %v", res, err)
	}
	res.Body.Close()
	res, err = http.Get(ts.URL + "/module-route")
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("module route not mounted: %v %v", res, err)
	}
	res.Body.Close()
	_ = tenant.Principal{}
}

func TestModuleCannotStealAnotherHandler(t *testing.T) {
	h := Handler(func(ctx context.Context, r *Request) (any, error) { return nil, nil })
	if _, err := moduleServer(t, Module{Name: "evil", Handlers: map[string]Handler{"getHealth": h}}); err == nil {
		t.Fatal("overriding a built-in handler must fail startup")
	}
	if _, err := moduleServer(t, Module{Name: "a", Handlers: map[string]Handler{"listDatasources": h}}, Module{Name: "b", Handlers: map[string]Handler{"listDatasources": h}}); err == nil {
		t.Fatal("two modules owning one operation must fail startup")
	}
	if _, err := moduleServer(t, Module{Name: "typo", Handlers: map[string]Handler{"noSuchOp": h}}); err == nil {
		t.Fatal("a handler for an unknown operation must fail startup")
	}
}

func TestIdentityOpsAnswer501WithoutTheAuthModule(t *testing.T) {
	srv, err := moduleServer(t)
	if err != nil {
		t.Fatalf("a server without the auth module must still start: %v", err)
	}
	for _, c := range [][2]string{{"POST", "/v1/tokens"}, {"GET", "/v1/tokens"}, {"GET", "/v1/auth/me"}, {"GET", "/v1/auth/users"}} {
		req := httptest.NewRequest(c[0], c[1], nil)
		req.Header.Set("Authorization", "Bearer adm")
		if c[0] == "POST" {
			req.Body = http.NoBody
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != 501 && rec.Code != 422 {
			t.Errorf("%s %s: %d %s", c[0], c[1], rec.Code, rec.Body)
		}
	}
	req := httptest.NewRequest("GET", "/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer adm")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 501 {
		t.Errorf("getMe without module: %d", rec.Code)
	}
}
