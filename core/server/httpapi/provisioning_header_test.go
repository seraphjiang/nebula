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

// G7.2: X-Nebula-Source: provision is honoured only for an administrator with a credential that is not bound to an extension. For everyone
// else the header is ignored (not an error), so it cannot set or lift the mark of a provisioned object.
func TestProvisionHeaderIsHonouredOnlyForAdministrators(t *testing.T) {
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	ran := 0
	probe := func(ctx context.Context, r *Request) (any, error) {
		ran++
		seen = tenant.Provisioning(ctx)
		if seen && tenant.SourceFrom(ctx) != "provision" {
			t.Errorf("source label %q", tenant.SourceFrom(ctx))
		}
		return map[string]any{"items": []any{}}, nil
	}
	auth := TokenAuth{
		"adm":  {TenantID: "A", UserID: "adm", Scopes: []string{"admin"}},
		"usr":  {TenantID: "A", UserID: "usr", Scopes: []string{"read", "write"}},
		"ext":  {TenantID: "A", UserID: "adm", Scopes: []string{"admin", "read"}, AuthMethod: tenant.AuthExtBound, ExtID: "acme.a", ExtPerms: []string{"kv"}},
		"read": {TenantID: "A", UserID: "r", Scopes: []string{"read"}},
	}
	srv, err := New(Config{Version: "t", AllowUnhandled: true, Auth: []Authenticator{auth}, Modules: []Module{stubDatasources("listDatasources"), {Name: "probe", Handlers: map[string]Handler{"extStorageList": probe}}}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	do := func(tok string, hdr ...string) int {
		seen = false
		r := httptest.NewRequest("GET", "/v1/ext-storage/acme.a/user", nil)
		r.Header.Set("Authorization", "Bearer "+tok)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		return w.Code
	}
	for _, c := range []struct {
		name string
		tok  string
		hdr  []string
		want bool
	}{
		{"administrator with the header", "adm", []string{"X-Nebula-Source", "provision"}, true},
		{"administrator without the header", "adm", nil, false},
		{"administrator with another source", "adm", []string{"X-Nebula-Source", "automation"}, false},
		{"administrator, header in another case of the value", "adm", []string{"X-Nebula-Source", "Provision"}, false},
		{"person who may write", "usr", []string{"X-Nebula-Source", "provision"}, false},
		{"reader", "read", []string{"X-Nebula-Source", "provision"}, false},
		{"extension bound credential of an administrator", "ext", []string{"X-Nebula-Source", "provision"}, false},
	} {
		if code := do(c.tok, c.hdr...); code != http.StatusOK && code != http.StatusForbidden {
			t.Errorf("%s: status %d", c.name, code)
		}
		if seen != c.want {
			t.Errorf("%s: provisioning %v, want %v", c.name, seen, c.want)
		}
	}
	// the probe really ran for the extension credential (otherwise the case above proves nothing)
	before := ran
	if code := do("ext", "X-Nebula-Source", "provision"); code != http.StatusOK || ran != before+1 {
		t.Errorf("the extension bound request did not reach the handler: %d", code)
	}
}
