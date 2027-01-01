package extkv

import (
	"context"
	"encoding/json"
	"errors"
	"nebula.dev/nebula/core/server/tenant"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/sbx"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

// X32.2 (S-002, S-003, S-034): the extension of a sandboxed frame comes from the verified, server-minted token. Written against the HTTP layer:
// a forged header, another extension's namespace, tenant scope, any operation that is not marked x-nebula-ext-permission and minting from a token all fail.
func newTokenEnv(t *testing.T) (*httpapi.Server, func(tok, method, path, body string, hdr ...string) (int, string)) {
	t.Helper()
	return newTokenEnvRec(t, nil)
}

func newTokenEnvRec(t *testing.T, rec sbx.Recorder) (*httpapi.Server, func(tok, method, path, body string, hdr ...string) (int, string)) {
	t.Helper()
	srv, _, do := newTokenEnvSb(t, rec)
	return srv, do
}

// newTokenEnvSb also returns the sandbox service, so a test can sign a token the mint handler would never issue (a permission that opens
// nothing, or a permission list the route does not need).
func newTokenEnvSb(t *testing.T, rec sbx.Recorder) (*httpapi.Server, *sbx.Service, func(tok, method, path, body string, hdr ...string) (int, string)) {
	t.Helper()
	srv, sb, _, do := newTokenEnvL(t, rec, nil, 0)
	return srv, sb, do
}

// newTokenEnvL is the same environment with the given limits and `people` extra sessions p0..p<n-1> in tenant A; it also returns the store.
func newTokenEnvL(t *testing.T, rec sbx.Recorder, limits Limits, people int) (*httpapi.Server, *sbx.Service, *Service, func(tok, method, path, body string, hdr ...string) (int, string)) {
	t.Helper()
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	kv, _ := Open("", limits)
	t.Cleanup(func() { kv.Close() })
	g := fakeGuard{"acme.a": {"kv", "viz:render"}, "acme.b": {"kv", "viz:render"}, "acme.novizkv": {"viz:render"}}
	kv.SetGuard(g)
	sb := sbx.New(sbx.Config{}, nil, g, rec)
	auth := httpapi.TokenAuth{
		"u":   {TenantID: "A", UserID: "u", Scopes: []string{"read", "write"}},
		"adm": {TenantID: "A", UserID: "adm", Scopes: []string{"admin"}, Roles: []string{"admin"}},
		"v":   {TenantID: "B", UserID: "v", Scopes: []string{"read", "write"}},
	}
	for i := 0; i < people; i++ {
		auth["p"+strconv.Itoa(i)] = tenant.Principal{TenantID: "A", UserID: "p" + strconv.Itoa(i), Scopes: []string{"read", "write"}}
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{kv.Module(), sb.Module()}}, sp,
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
	return srv, sb, kv, do
}

func mintFor(t *testing.T, do func(tok, method, path, body string, hdr ...string) (int, string), session, ext string) string {
	t.Helper()
	c, b := do(session, "POST", "/v1/extensions/"+ext+"/sandbox-token", `{"scopes":["read","write"]}`)
	if c != 200 {
		t.Fatalf("mint %s: %d %s", ext, c, b)
	}
	var m struct{ Token string }
	_ = json.Unmarshal([]byte(b), &m)
	if !strings.HasPrefix(m.Token, sbx.TokenPrefix) {
		t.Fatalf("token: %s", b)
	}
	return m.Token
}

func TestExtensionBoundTokenIsTheOnlySourceOfTheCallerExtension(t *testing.T) {
	_, do := newTokenEnv(t)
	ta, tb := mintFor(t, do, "u", "acme.a"), mintFor(t, do, "u", "acme.b")
	const a, b = "/v1/ext-storage/acme.a/user/", "/v1/ext-storage/acme.b/user/"

	// own namespace: no X-Nebula-Ext header at all
	if c, body := do(ta, "PUT", a+"k", `{"value":"mine","shared":false}`); c != 200 {
		t.Fatalf("own write %d %s", c, body)
	}
	if c, body := do(ta, "GET", a+"k", ""); c != 200 || !strings.Contains(body, "mine") {
		t.Fatalf("own read %d %s", c, body)
	}
	// A's token against B's namespace: refused (the caller is A, whatever the path says)
	if c, body := do(ta, "PUT", b+"k", `{"value":"poison"}`); c != 403 || !strings.Contains(body, "ext_storage_foreign_write") {
		t.Fatalf("foreign write %d %s", c, body)
	}
	if c, body := do(ta, "GET", b+"k", ""); c != 403 {
		t.Fatalf("foreign read %d %s", c, body)
	}
	// forgery 1: A's token with the header of B (the old claim)
	if c, body := do(ta, "GET", b+"k", "", "X-Nebula-Ext", "acme.b"); c != 403 || !strings.Contains(body, "ext_claim_mismatch") {
		t.Fatalf("header forgery %d %s", c, body)
	}
	// forgery 2: the same header on A's own path does not change anything either
	if c, body := do(ta, "GET", a+"k", "", "X-Nebula-Ext", "acme.b"); c != 403 {
		t.Fatalf("header forgery on own path %d %s", c, body)
	}
	// B's token never reads A's private data
	if c, _ := do(tb, "GET", a+"k", ""); c != 403 {
		t.Fatalf("B read A: %d", c)
	}
	// forgery 3: a token edited to name another extension (signature no longer matches) is not a credential at all
	parts := strings.Split(ta, ".")
	if c, _ := do("nbx1."+parts[1]+"."+strings.Split(tb, ".")[2], "GET", a+"k", ""); c != 401 {
		t.Fatalf("spliced signature: %d", c)
	}
	// a token of tenant A cannot be replayed to look into tenant B's namespace: tenant comes from the token
	if c, body := do(ta, "GET", "/v1/ext-storage/acme.a/tenant/k", ""); c != 404 {
		t.Fatalf("tenant scope read of own key space: %d %s", c, body)
	}
	// tenant scope write needs the admin role, which a token never carries (even when minted by an admin)
	ad := mintFor(t, do, "adm", "acme.a")
	if c, body := do(ad, "PUT", "/v1/ext-storage/acme.a/tenant/k", `{"value":1}`); c != 403 {
		t.Fatalf("an admin's extension token wrote tenant scope: %d %s", c, body)
	}
}

func TestExtensionBoundTokenReachesOnlyMarkedOperations(t *testing.T) {
	_, do := newTokenEnv(t)
	ta := mintFor(t, do, "u", "acme.a")
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/v1/visualizations", ""},
		{"GET", "/v1/extensions", ""},
		{"POST", "/v1/extensions/acme.a/sandbox-token", `{}`}, // no token minting from a token
		{"GET", "/v1/boot", ""},
		{"POST", "/mcp", `{}`},
		{"POST", "/ext/_session", ""},
	} {
		if code, body := do(ta, c.method, c.path, c.body); code != 401 && code != 404 {
			t.Errorf("%s %s with an extension token: %d %s", c.method, c.path, code, body)
		}
	}
}

func TestMintNeedsInstalledKvAndIsPerTenant(t *testing.T) {
	_, do := newTokenEnv(t)
	if c, _ := do("u", "POST", "/v1/extensions/acme.novizkv/sandbox-token", `{}`); c != 403 {
		t.Errorf("no kv grant: %d", c)
	}
	if c, _ := do("u", "POST", "/v1/extensions/acme.ghost/sandbox-token", `{}`); c != 404 {
		t.Errorf("not installed: %d", c)
	}
	if c, _ := do("", "POST", "/v1/extensions/acme.a/sandbox-token", `{}`); c != 401 {
		t.Errorf("anonymous: %d", c)
	}
	// the token carries the tenant of the session that minted it
	tb := mintFor(t, do, "v", "acme.a")
	if c, body := do(tb, "PUT", "/v1/ext-storage/acme.a/user/k", `{"value":"b-data"}`); c != 200 {
		t.Fatal(c, body)
	}
	ta := mintFor(t, do, "u", "acme.a")
	if c, _ := do(ta, "GET", "/v1/ext-storage/acme.a/user/k", ""); c != 404 {
		t.Errorf("tenant A saw tenant B's key: %d", c)
	}
	_ = http.StatusOK
}

type failingAudit struct{}

func (failingAudit) Record(context.Context, audit.Entry) error { return errors.New("disk full") }

// R49-08: a token is never minted when its audit row cannot be written.
func TestMintIsRefusedWhenTheAuditWriteFails(t *testing.T) {
	_, do := newTokenEnvRec(t, failingAudit{})
	code, body := do("u", "POST", "/v1/extensions/acme.a/sandbox-token", "")
	if code < 500 || strings.Contains(body, "token\":\"") {
		t.Fatalf("mint with a failing audit log: %d %s", code, body)
	}
}

// X32.2c: the permission to operation map. A token reaches an operation only when the operation names a permission and the token holds
// exactly that permission; the mint answer lists what the permissions open; permissions that are not granted, or open nothing, are refused.
func TestPermissionMapIsEnforcedOnEveryRequest(t *testing.T) {
	_, sb, do := newTokenEnvSb(t, nil)
	const a = "/v1/ext-storage/acme.a/user/"
	// A token the server signed with another permission (the mint handler would not issue it, the claims are all a request has) does not
	// open storage, and one with kv alongside does.
	mk := func(perms ...string) string {
		tok, _, err := sb.Minter().Mint(sbx.Claims{Tenant: "A", User: "u", Ext: "acme.a", Scopes: []string{"read", "write"}, Perms: perms})
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	for _, c := range []struct{ method, path, body string }{{"GET", a + "k", ""}, {"PUT", a + "k", `{"value":1}`}, {"DELETE", a + "k", ""}, {"GET", strings.TrimSuffix(a, "/"), ""}} {
		if code, body := do(mk("alerts:read"), c.method, c.path, c.body); code != 401 {
			t.Errorf("%s %s with a token that holds only alerts:read: %d %s", c.method, c.path, code, body)
		}
		if code, body := do(mk("alerts:read", "kv"), c.method, c.path, c.body); code == 401 {
			t.Errorf("%s %s with kv among the permissions: %d %s", c.method, c.path, code, body)
		}
	}
	// The mint answer is the map for the permissions asked for.
	code, body := do("u", "POST", "/v1/extensions/acme.a/sandbox-token", `{"permissions":["kv"]}`)
	if code != 200 {
		t.Fatalf("mint: %d %s", code, body)
	}
	var m struct {
		Permissions []string
		Operations  []struct{ ID, Method, Path, Permission string }
	}
	_ = json.Unmarshal([]byte(body), &m)
	got := map[string]bool{}
	for _, o := range m.Operations {
		got[o.ID] = o.Permission == "kv" && o.Method != "" && (strings.HasPrefix(o.Path, "/v1/ext-storage/") || strings.HasPrefix(o.Path, "/v1/ext-objects/"))
	}
	for _, id := range []string{"extStorageList", "extStorageGet", "extStoragePut", "extStorageDelete", "extObjectKinds", "extObjectList", "extObjectExport", "extObjectImport"} {
		if !got[id] {
			t.Errorf("%s is missing from the map: %s", id, body)
		}
	}
	if len(m.Operations) != 8 || strings.Join(m.Permissions, ",") != "kv" {
		t.Errorf("the map holds exactly the kv operations: %s", body)
	}
	if code, body := do("u", "POST", "/v1/extensions/acme.a/sandbox-token", `{"permissions":["alerts:read"]}`); code != 403 || !strings.Contains(body, "ext_token_not_granted") {
		t.Errorf("a permission that was not granted: %d %s", code, body)
	}
	if code, body := do("u", "POST", "/v1/extensions/acme.a/sandbox-token", `{"permissions":["viz:render"]}`); code != 422 {
		t.Errorf("a granted permission that opens no operation: %d %s", code, body)
	}
	if code, _ := do("u", "POST", "/v1/extensions/acme.a/sandbox-token", `{"permissions":["kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv","kv"]}`); code != 422 {
		t.Errorf("more than 16 permissions: %d", code)
	}
}

// Every x-nebula-ext-permission in the spec is a permission an extension manifest can be granted, and an operation an extension token may
// call is checked as the caller's own data (authz check self), so a new entry in the map cannot open an administrative route by accident.
func TestSpecPermissionMapNamesRealPermissionsOnSelfOperations(t *testing.T) {
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, op := range sp.Ops {
		if op.ExtPermission == "" {
			continue
		}
		n++
		if !manifest.ValidPermission(op.ExtPermission) {
			t.Errorf("%s: %q is not a permission the manifest schema allows", op.ID, op.ExtPermission)
		}
		if op.Authz == nil || op.Authz.Check != "self" {
			t.Errorf("%s: an operation open to extension tokens must be authz check self", op.ID)
		}
		if op.Service || op.Public || op.SessionOnly {
			t.Errorf("%s: an extension operation is neither public, service nor session only", op.ID)
		}
	}
	if n < 4 {
		t.Errorf("the storage operations are in the map, found %d operations", n)
	}
}

// R168-03: the key caps hold under parallel writers, through the real server path (HTTP handler, extension token, sandbox mint). One person with a
// cap of 3 keys and a workspace total of 30 keys: 200 parallel puts from one person never store more than 3, and many people together never more than 30.
func TestParallelPutsNeverExceedTheCaps(t *testing.T) {
	const people, perPerson = 12, 40
	_, _, kv, do := newTokenEnvL(t, nil, func() (int, int) { return 1 << 20, 3 }, people)
	toks := make([]string, people)
	for i := range toks {
		toks[i] = mintFor(t, do, "p"+strconv.Itoa(i), "acme.a")
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused := map[string]int{}
	for i := 0; i < people; i++ {
		for j := 0; j < perPerson; j++ {
			wg.Add(1)
			go func(i, j int) {
				defer wg.Done()
				c, b := do(toks[i], "PUT", "/v1/ext-storage/acme.a/user/k"+strconv.Itoa(j), `{"value":1}`)
				mu.Lock()
				defer mu.Unlock()
				if c == 200 {
					return
				}
				if c != 409 {
					t.Errorf("unexpected %d %s", c, b)
				}
				refused[b[strings.Index(b, `"code":"`)+8:][:strings.Index(b[strings.Index(b, `"code":"`)+8:], `"`)]]++
			}(i, j)
		}
	}
	wg.Wait()
	var total int
	if err := kv.db.QueryRow(`SELECT COUNT(*) FROM ext_kv WHERE tenant='A' AND ext='acme.a'`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total > 30 || total < 30 {
		t.Fatalf("keys stored by %d people against a total of 30: %d (refusals %v)", people, total, refused)
	}
	rows, _ := kv.db.Query(`SELECT owner, COUNT(*) FROM ext_kv WHERE tenant='A' AND ext='acme.a' GROUP BY owner`)
	defer rows.Close()
	for rows.Next() {
		var o string
		var n int
		_ = rows.Scan(&o, &n)
		if n > 3 {
			t.Fatalf("%s stored %d keys against a per person cap of 3", o, n)
		}
	}
}

// the same for one person alone: 200 parallel puts, per person cap 3 (a gap that predates the workspace total)
func TestParallelPutsOfOnePersonNeverExceedTheirCap(t *testing.T) {
	var wg sync.WaitGroup
	_, _, kv2, do2 := newTokenEnvL(t, nil, func() (int, int) { return 1 << 20, 3 }, 1)
	tok := mintFor(t, do2, "p0", "acme.a")
	for j := 0; j < 200; j++ {
		wg.Add(1)
		go func(j int) {
			defer wg.Done()
			do2(tok, "PUT", "/v1/ext-storage/acme.a/user/k"+strconv.Itoa(j), `{"value":1}`)
		}(j)
	}
	wg.Wait()
	var one int
	_ = kv2.db.QueryRow(`SELECT COUNT(*) FROM ext_kv WHERE ext='acme.a'`).Scan(&one)
	if one != 3 {
		t.Fatalf("one person with 200 parallel puts stored %d keys, cap 3", one)
	}
}
