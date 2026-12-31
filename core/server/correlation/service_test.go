package correlation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type memAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
}

func (a *memAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	a.rows = append(a.rows, e)
	a.mu.Unlock()
	return nil
}

func (a *memAudit) actions(action string) []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []audit.Entry
	for _, e := range a.rows {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

type env struct {
	t   *testing.T
	ts  *httptest.Server
	svc *Service
	aud *memAudit
}

func newEnv(t *testing.T, o Options) *env {
	t.Helper()
	e := &env{t: t, aud: &memAudit{}}
	o.Audit = e.aud
	o.Now = func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) }
	svc, err := Open(t.TempDir(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	e.svc = svc
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat := manifest.NewCatalog()
	pr := func(tn, u string, roles []string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: roles, Scopes: scopes}
	}
	auth := httpapi.TokenAuth{
		"admin-a": pr("A", "adm", []string{"admin"}, "admin"),
		"user-a":  pr("A", "u1", []string{"analyst"}, "read", "query"),
		"admin-b": pr("B", "admb", []string{"admin"}, "admin"),
		"user-b":  pr("B", "u2", []string{"analyst"}, "read"),
	}
	srv, err := httpapi.New(httpapi.Config{Version: "test", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{svc.Module()}}, sp, extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true}), cat)
	if err != nil {
		t.Fatal(err)
	}
	e.ts = httptest.NewServer(srv)
	t.Cleanup(e.ts.Close)
	return e
}

type resp struct {
	Status int
	Raw    []byte
	JSON   map[string]any
}

func (e *env) do(method, path, token string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Raw: raw}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

func (e *env) want(r resp, status int) resp {
	e.t.Helper()
	if r.Status != status {
		e.t.Fatalf("status %d want %d: %s", r.Status, status, r.Raw)
	}
	return r
}

func items(r resp) []any { l, _ := r.JSON["items"].([]any); return l }

func TestAdminWritesReadersListAndWorkspacesAreSeparate(t *testing.T) {
	e := newEnv(t, Options{})
	e.want(e.do("PUT", "/v1/correlations/trace-to-logs", "admin-a", good()), 200)
	r := e.want(e.do("GET", "/v1/correlations", "user-a", nil), 200)
	l := items(r)
	if len(l) != 1 || l[0].(map[string]any)["name"] != "trace-to-logs" {
		t.Fatalf("%s", r.Raw)
	}
	if _, has := l[0].(map[string]any)["updatedBy"]; has {
		t.Fatalf("R175-05: a reader without admin sees who changed a record: %s", r.Raw)
	}
	if ra := items(e.want(e.do("GET", "/v1/correlations", "admin-a", nil), 200)); len(ra) != 1 || ra[0].(map[string]any)["updatedBy"] != "adm" {
		t.Fatalf("an administrator sees the attribution: %v", ra)
	}
	if got := items(e.want(e.do("GET", "/v1/correlations", "user-b", nil), 200)); len(got) != 0 {
		t.Errorf("workspace B sees A's record: %v", got)
	}
	// a reader cannot write or delete; no credentials is 401
	e.want(e.do("PUT", "/v1/correlations/x", "user-a", good()), 403)
	e.want(e.do("DELETE", "/v1/correlations/trace-to-logs", "user-a", nil), 403)
	e.want(e.do("GET", "/v1/correlations", "", nil), 401)
	e.want(e.do("PUT", "/v1/correlations/x", "", good()), 401)
	// another workspace's admin cannot delete it (404, not 403: nothing to reveal) and cannot replace it
	e.want(e.do("DELETE", "/v1/correlations/trace-to-logs", "admin-b", nil), 404)
	e.want(e.do("PUT", "/v1/correlations/trace-to-logs", "admin-b", good()), 200) // B's own record of the same name
	if got := items(e.do("GET", "/v1/correlations", "user-a", nil)); len(got) != 1 {
		t.Fatalf("A's list changed: %v", got)
	}
	// replace and delete in A
	in := good()
	in.Title = "Changed"
	e.want(e.do("PUT", "/v1/correlations/trace-to-logs", "admin-a", in), 200)
	if l := items(e.do("GET", "/v1/correlations", "user-a", nil)); len(l) != 1 || l[0].(map[string]any)["title"] != "Changed" {
		t.Errorf("%v", l)
	}
	e.want(e.do("DELETE", "/v1/correlations/trace-to-logs", "admin-a", nil), 204)
	e.want(e.do("DELETE", "/v1/correlations/trace-to-logs", "admin-a", nil), 404)
	if got := items(e.do("GET", "/v1/correlations", "user-b", nil)); len(got) != 1 {
		t.Errorf("B lost its record: %v", got)
	}
}

func TestEveryWriteIsAudited(t *testing.T) {
	e := newEnv(t, Options{})
	e.want(e.do("PUT", "/v1/correlations/a", "admin-a", good()), 200)
	bad := good()
	bad.Target.Params = map[string]string{"q": "{{nope}}"}
	e.want(e.do("PUT", "/v1/correlations/b", "admin-a", bad), 422)
	e.want(e.do("DELETE", "/v1/correlations/a", "admin-a", nil), 204)
	if r := e.aud.actions("correlation.put"); len(r) != 2 || r[0].Outcome != "ok" || r[0].Tenant != "A" || r[0].Actor != "adm" || r[0].Target != "a" || r[1].Outcome != "denied" || r[1].Target != "b" {
		t.Errorf("put rows %+v", r)
	}
	if r := e.aud.actions("correlation.delete"); len(r) != 1 || r[0].Outcome != "ok" || r[0].Target != "a" {
		t.Errorf("delete rows %+v", r)
	}
	for _, row := range e.aud.rows {
		if b, _ := json.Marshal(row); strings.Contains(string(b), "{{nope}}") {
			t.Errorf("a template went into an audit row: %s", b)
		}
	}
}

func TestDryRunStoresNothing(t *testing.T) {
	e := newEnv(t, Options{})
	e.want(e.do("PUT", "/v1/correlations/a?dryRun=true", "admin-a", good()), 200)
	if l := items(e.do("GET", "/v1/correlations", "admin-a", nil)); len(l) != 0 {
		t.Fatalf("dry run stored: %v", l)
	}
	e.want(e.do("PUT", "/v1/correlations/a", "admin-a", good()), 200)
	e.want(e.do("DELETE", "/v1/correlations/a?dryRun=true", "admin-a", nil), 204)
	if l := items(e.do("GET", "/v1/correlations", "admin-a", nil)); len(l) != 1 {
		t.Fatalf("dry run deleted: %v", l)
	}
	e.want(e.do("PUT", "/v1/correlations/b?dryRun=true", "admin-a", map[string]any{"title": ""}), 422)
	if len(e.aud.actions("correlation.delete")) != 0 {
		t.Error("a dry run delete was audited as a delete")
	}
}

func TestHostileBodiesAreRefusedOverHTTP(t *testing.T) {
	e := newEnv(t, Options{})
	bad := map[string]any{
		"deep":          strings.Repeat(`{"a":`, 40) + "1" + strings.Repeat("}", 40),
		"huge":          `{"title":"` + strings.Repeat("a", MaxBody) + `","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer"}}`,
		"unknown field": `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer"},"script":"alert(1)"}`,
		"expression":    `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer","params":{"q":"{{value.toUpperCase()}}"}}}`,
		"credential":    `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"/explorer","params":{"q":"password=hunter2"}}}`,
		"external page": `{"title":"t","source":{"field":"f","match":{"type":"any"}},"target":{"page":"https://evil.example"}}`,
		"empty":         `{}`,
		"array":         `[]`,
		"null":          `null`,
	}
	for name, b := range bad {
		r := e.do("PUT", "/v1/correlations/x", "admin-a", b)
		if r.Status < 400 || r.Status >= 500 {
			t.Errorf("%s: status %d %s", name, r.Status, r.Raw)
		}
	}
	for _, n := range []string{"Bad", "-x", strings.Repeat("a", 65), "a_b", "a.b"} {
		if r := e.do("PUT", "/v1/correlations/"+n, "admin-a", good()); r.Status < 400 || r.Status >= 500 {
			t.Errorf("name %q: status %d", n, r.Status)
		}
	}
	if l := items(e.do("GET", "/v1/correlations", "admin-a", nil)); len(l) != 0 {
		t.Errorf("a refused write stored something: %v", l)
	}
}

func TestTheCapPerWorkspaceHoldsEvenInParallel(t *testing.T) {
	e := newEnv(t, Options{MaxPerTenant: 5})
	var wg sync.WaitGroup
	codes := make([]int, 20)
	for i := range codes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = e.do("PUT", fmt.Sprintf("/v1/correlations/c%02d", i), "admin-a", good()).Status
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == 200 {
			ok++
		} else if c != 409 {
			t.Errorf("status %d", c)
		}
	}
	if ok != 5 {
		t.Fatalf("%d records stored with a cap of 5", ok)
	}
	if l := items(e.do("GET", "/v1/correlations", "admin-a", nil)); len(l) != 5 {
		t.Fatalf("%d in the list", len(l))
	}
	// replacing one at the cap is fine; another workspace has its own cap
	first := items(e.do("GET", "/v1/correlations", "admin-a", nil))[0].(map[string]any)["name"].(string)
	e.want(e.do("PUT", "/v1/correlations/"+first, "admin-a", good()), 200)
	e.want(e.do("PUT", "/v1/correlations/other", "admin-b", good()), 200)
	if r := e.do("PUT", "/v1/correlations/zzz", "admin-a", good()); r.Status != 409 || r.JSON["code"] != "too_many_correlations" {
		t.Errorf("%d %s", r.Status, r.Raw)
	}
}

func TestStoredRecordsComeBackAfterReopen(t *testing.T) {
	dir := t.TempDir()
	svc, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "adm", Scopes: []string{"admin"}})
	raw, _ := json.Marshal(good())
	if _, err := svc.Put(ctx, "keep", raw, false); err != nil {
		t.Fatal(err)
	}
	svc.Close()
	svc, err = Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	l, err := svc.List(ctx)
	if err != nil || len(l) != 1 || l[0].Name != "keep" || l[0].Target.Params["query"] != good().Target.Params["query"] {
		t.Fatalf("%+v %v", l, err)
	}
	// the context of another workspace sees none, and a context without a principal is refused
	other := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "B", UserID: "x"})
	if l, _ := svc.List(other); len(l) != 0 {
		t.Errorf("B sees %v", l)
	}
	if _, err := svc.List(context.Background()); err == nil {
		t.Error("a list without a principal")
	}
}

// The service holds its own rules whatever the router checked first.
func TestServiceRefusesWhatTheRouterWouldHaveStopped(t *testing.T) {
	svc, err := Open("", Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "adm", Scopes: []string{"admin"}})
	raw, _ := json.Marshal(good())
	for _, n := range []string{"", "Bad", "a/b", "../x", strings.Repeat("a", 65), "a b"} {
		if _, err := svc.Put(ctx, n, raw, false); err == nil {
			t.Errorf("name %q stored", n)
		}
	}
	if ok, _ := svc.Delete(ctx, "../x", false); ok {
		t.Error("deleted a bad name")
	}
	if l, _ := svc.List(ctx); len(l) != 0 {
		t.Errorf("%v", l)
	}
}
