package extkv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

type fakeGuard map[string][]string // installed extensions and their grants (one tenant is enough here)

func (g fakeGuard) CallerGrants(_ context.Context, id string) ([]string, bool) {
	v, ok := g[id]
	return v, ok
}

type recAudit struct {
	mu sync.Mutex
	e  []audit.Entry
}

func (r *recAudit) Record(_ context.Context, e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.e = append(r.e, e)
	return nil
}

type ownerEnv struct {
	t   *testing.T
	srv *httpapi.Server
	aud *recAudit
}

func newOwnerEnv(t *testing.T, g fakeGuard) *ownerEnv {
	t.Helper()
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	kv, _ := Open("", nil)
	t.Cleanup(func() { kv.Close() })
	aud := &recAudit{}
	kv.SetGuard(g)
	kv.SetAudit(aud)
	reg := authz.NewRegistry()
	for _, d := range ManagedTypes() {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: aud})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	kv.SetAccess(eng)
	auth := httpapi.TokenAuth{
		"u":   {TenantID: "A", UserID: "u", Scopes: []string{"read", "write"}},
		"adm": {TenantID: "A", UserID: "adm", Scopes: []string{"admin"}},
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{kv.Module()}}, sp,
		extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	return &ownerEnv{t: t, srv: srv, aud: aud}
}

// do sends a request as token tok, naming the calling extension (caller "" is a direct session call).
func (e *ownerEnv) do(tok, caller, method, path, body string) (int, string) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("Content-Type", "application/json")
	if caller != "" {
		r.Header.Set("X-Nebula-Ext", caller)
	}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// S-003: an extension reaches its own namespace; another extension's data needs kv:read:<id> granted to the CALLER,
// reaches only keys the owner shared, never writes, and every cross read (allowed or refused) is audited.
func TestStorageOwnershipIsCheckedOnTheServer(t *testing.T) {
	e := newOwnerEnv(t, fakeGuard{
		"acme.owner":   {"kv"},
		"acme.reader":  {"kv", "kv:read:acme.owner"},
		"acme.nogrant": {"kv"},
	})
	const o = "/v1/ext-storage/acme.owner/user/"
	if c, b := e.do("u", "acme.owner", "PUT", o+"private", `{"value":"secret"}`); c != 200 {
		t.Fatalf("owner put %d %s", c, b)
	}
	if c, b := e.do("u", "acme.owner", "PUT", o+"public", `{"value":"hello","shared":true}`); c != 200 {
		t.Fatalf("owner put shared %d %s", c, b)
	}
	if c, b := e.do("u", "acme.owner", "GET", o+"private", ""); c != 200 || !strings.Contains(b, "secret") {
		t.Fatalf("owner read %d %s", c, b)
	}
	// no grant: refused and audited
	if c, b := e.do("u", "acme.nogrant", "GET", o+"public", ""); c != 403 || !strings.Contains(b, "ext_storage_not_granted") {
		t.Fatalf("no grant: %d %s", c, b)
	}
	if c, b := e.do("u", "acme.nogrant", "GET", "/v1/ext-storage/acme.owner/user", ""); c != 403 {
		t.Fatalf("no grant list: %d %s", c, b)
	}
	// grant: sees shared only; a private key does not exist for it
	if c, b := e.do("u", "acme.reader", "GET", o+"public", ""); c != 200 || !strings.Contains(b, "hello") {
		t.Fatalf("granted shared read: %d %s", c, b)
	}
	if c, _ := e.do("u", "acme.reader", "GET", o+"private", ""); c != 404 {
		t.Fatalf("granted reader saw a private key: %d", c)
	}
	if c, b := e.do("u", "acme.reader", "GET", "/v1/ext-storage/acme.owner/user", ""); c != 200 || strings.Contains(b, "secret") || !strings.Contains(b, "hello") {
		t.Fatalf("granted list leaked private keys: %d %s", c, b)
	}
	// never a write or delete, even with the grant
	for _, m := range []string{"PUT", "DELETE"} {
		if c, b := e.do("u", "acme.reader", m, o+"public", `{"value":"poison"}`); c != 403 || !strings.Contains(b, "ext_storage_foreign_write") {
			t.Fatalf("%s across extensions: %d %s", m, c, b)
		}
	}
	if c, b := e.do("u", "acme.owner", "GET", o+"public", ""); !strings.Contains(b, "hello") || c != 200 {
		t.Fatalf("data changed: %s", b)
	}
	// a claim of an extension the tenant has not installed gets nothing, not even its own namespace
	if c, b := e.do("u", "acme.ghost", "GET", "/v1/ext-storage/acme.ghost/user/k", ""); c != 403 || !strings.Contains(b, "ext_not_active") {
		t.Fatalf("uninstalled caller: %d %s", c, b)
	}
	// direct session calls: refused for third-party namespaces, allowed for the operator (admin) and the core namespace
	if c, b := e.do("u", "", "GET", o+"public", ""); c != 403 || !strings.Contains(b, "ext_caller_required") {
		t.Fatalf("direct call to a third-party namespace: %d %s", c, b)
	}
	if c, _ := e.do("adm", "", "GET", o+"public", ""); c != 404 { // allowed (not 403); admin's own user scope is empty
		t.Fatalf("admin tooling: %d", c)
	}
	if c, _ := e.do("u", "", "PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:x", `{"value":1}`); c != 200 {
		t.Fatalf("direct core call: %d", c)
	}
	// audit: allowed and denied cross reads are recorded with the caller; own reads are not noise
	var ok, denied int
	for _, a := range e.aud.e {
		if a.Action != "extstorage.cross_read" || a.Target != "acme.owner" {
			continue
		}
		if a.Outcome == "ok" {
			ok++
		} else if a.Outcome == "denied" {
			denied++
		}
		if a.Detail["caller"] == "" || a.Detail["caller"] == nil {
			t.Errorf("audit without caller: %+v", a)
		}
	}
	if ok != 3 || denied < 4 {
		t.Fatalf("audit: ok=%d denied=%d entries=%+v", ok, denied, e.aud.e)
	}
}

// Rows written before the shared column keep working for the two documents search has always indexed and nothing else.
func TestTransitionalSharedKeys(t *testing.T) {
	e := newOwnerEnv(t, fakeGuard{"nebula.dashboards": {"kv"}, "nebula.search": {"kv", "kv:read:nebula.dashboards"}})
	e.do("u", "nebula.dashboards", "PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:a", `{"value":1}`)
	e.do("u", "nebula.dashboards", "PUT", "/v1/ext-storage/nebula.dashboards/user/prefs", `{"value":2}`)
	c, b := e.do("u", "nebula.search", "GET", "/v1/ext-storage/nebula.dashboards/user", "")
	if c != http.StatusOK || !strings.Contains(b, "dashboards:a") || strings.Contains(b, "prefs") {
		t.Fatalf("%d %s", c, b)
	}
}

// PENDING (X32.2, S-002): in-realm extensions share one session cookie, so a hostile extension can omit or forge
// X-Nebula-Ext. The server cannot tell it from the shell until requests carry an extension-bound capability token.
// This test documents the required behaviour and must be enabled with the token work.
func TestForgedExtensionClaimIsRefusedPendingTokens(t *testing.T) {
	t.Skip("pending X32.2 (S-002): extension-bound capability tokens; today the caller claim is a guard rail, see docs/SECURITY-DESIGN-REVIEW.md S-003")
	e := newOwnerEnv(t, fakeGuard{"acme.owner": {"kv"}, "acme.evil": {"kv"}})
	e.do("u", "acme.owner", "PUT", "/v1/ext-storage/acme.owner/user/private", `{"value":"secret"}`)
	// acme.evil's code claims to be acme.owner with the shared session; with tokens the server binds the request to acme.evil
	if c, _ := e.do("u", "acme.owner", "GET", "/v1/ext-storage/acme.owner/user/private", ""); c == 200 {
		t.Fatal("a forged extension id read another extension's private storage")
	}
}
