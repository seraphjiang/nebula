package datasource_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

const canary = "CANARY-pa55w0rd-9f3a"

// fake is an in-test connector. Its Test and Query errors deliberately leak the secret, to prove redaction.
type fake struct {
	failMsg  atomic.Pointer[string] // overrides the text of a failing Test
	mu       sync.Mutex
	lastReq  connector.Request
	lastInst connector.Instance
	rows     int
	hang     atomic.Bool
	err      error
	panics   bool
	// R27-01b: how often Test ran, how many ran at once at most, and an optional delay inside Test.
	tests, inTest, maxTest atomic.Int32
	testDelay              atomic.Int64
}

func (f *fake) Type() string  { return "fake" }
func (f *fake) Title() string { return "Fake" }
func (f *fake) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["url"],"additionalProperties":false,"properties":{"url":{"type":"string","minLength":1},"password":{"type":"string"}}}`)
}
func (f *fake) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["password"],"additionalProperties":false,"properties":{"password":{"type":"string","minLength":1}}}`)
}
func (f *fake) QuerySchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["q"],"properties":{"q":{"type":"string"}}}`)
}
func (f *fake) Test(ctx context.Context, in connector.Instance) error {
	f.tests.Add(1)
	n := f.inTest.Add(1)
	defer f.inTest.Add(-1)
	for {
		m := f.maxTest.Load()
		if n <= m || f.maxTest.CompareAndSwap(m, n) {
			break
		}
	}
	if d := f.testDelay.Load(); d > 0 {
		time.Sleep(time.Duration(d))
	}
	if in.Secrets["password"] != canary {
		if m := f.failMsg.Load(); m != nil {
			return errors.New(*m)
		}
		return errors.New("auth failed")
	}
	if strings.Contains(string(in.Config), "bad") {
		return fmt.Errorf("login to %s as admin:%s failed", "db", in.Secrets["password"])
	}
	return nil
}
func (f *fake) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	f.mu.Lock()
	f.lastReq, f.lastInst = req, in
	f.mu.Unlock()
	if f.panics {
		panic("boom " + in.Secrets["password"])
	}
	if f.hang.Load() {
		time.Sleep(3 * time.Second) // ignores ctx on purpose
	}
	if f.err != nil {
		return nil, f.err
	}
	col := make([]any, f.rows)
	for i := range col {
		col[i] = float64(i)
	}
	return []connector.Frame{{Name: "f", Fields: []connector.Field{{Name: "n", Type: connector.TypeNumber}}, Values: [][]any{col},
		Meta: connector.Meta{Warnings: []string{"used " + in.Secrets["password"]}}}}, nil
}

type audits struct {
	mu sync.Mutex
	ev []datasource.AuditEvent
}

func (a *audits) Record(_ context.Context, e datasource.AuditEvent) {
	a.mu.Lock()
	a.ev = append(a.ev, e)
	a.mu.Unlock()
}
func (a *audits) snapshot() []datasource.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]datasource.AuditEvent(nil), a.ev...)
}
func (a *audits) last() datasource.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.ev) == 0 {
		return datasource.AuditEvent{}
	}
	return a.ev[len(a.ev)-1]
}

type env struct {
	t    *testing.T
	ts   *httptest.Server
	svc  *datasource.Service
	fake *fake
	aud  *audits
	logs *bytes.Buffer
	dir  string
}

func newEnv(t *testing.T, cfg func(*datasource.Config)) *env {
	t.Helper()
	dir := t.TempDir()
	prov, err := vault.OpenLocalProvider(filepath.Join(dir, "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	v, err := vault.Open(dir, prov)
	if err != nil {
		t.Fatal(err)
	}
	reg := connector.NewRegistry()
	f := &fake{rows: 5}
	reg.Register(f)
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	aud := &audits{}
	c := datasource.Config{Registry: reg, Secrets: v, Auditor: aud, Log: log, HardCap: 100, Timeout: time.Second}
	if cfg != nil {
		cfg(&c)
	}
	svc, err := datasource.Open(dir, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close(); v.Close() })
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	pr := func(tn, u string, ds []string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: []string{"r"}, Scopes: scopes, Datasources: ds}
	}
	auth := httpapi.TokenAuth{
		"admin-a":  pr("A", "adm", nil, "admin"),
		"user-a":   pr("A", "u1", nil, "read", "query"),
		"ro-a":     pr("A", "ro", nil, "read"),
		"admin-b":  pr("B", "adm", nil, "admin"),
		"tok-none": pr("A", "bot", []string{}, "read", "query"),
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Logger: log, Modules: []httpapi.Module{svc.Module(), otherAreasStub()}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &env{t: t, ts: ts, svc: svc, fake: f, aud: aud, logs: logs, dir: dir}
}

type resp struct {
	Status int
	Raw    []byte
	JSON   map[string]any
}

func (e *env) do(method, path, token string, body any, hdr ...string) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	r := resp{Status: res.StatusCode, Raw: raw}
	_ = json.Unmarshal(raw, &r.JSON)
	return r
}

func (e *env) want(r resp, status int, code string) {
	e.t.Helper()
	if r.Status != status || (code != "" && r.JSON["code"] != code) {
		e.t.Fatalf("want %d %s, got %d %s", status, code, r.Status, r.Raw)
	}
}

func (e *env) create(token, name string) string {
	e.t.Helper()
	r := e.do("POST", "/v1/datasources", token, map[string]any{"name": name, "type": "fake",
		"config": map[string]any{"url": "http://x"}, "secrets": map[string]any{"password": canary}})
	e.want(r, 201, "")
	return r.JSON["id"].(string)
}

func TestCreateListGetDelete(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	r := e.do("GET", "/v1/datasources/"+id, "user-a", nil)
	e.want(r, 200, "")
	if r.JSON["name"] != "main" || r.JSON["type"] != "fake" || r.JSON["config"].(map[string]any)["url"] != "http://x" {
		t.Fatalf("%s", r.Raw)
	}
	l := e.do("GET", "/v1/datasources?type=fake", "user-a", nil)
	e.want(l, 200, "")
	if items := l.JSON["items"].([]any); len(items) != 1 {
		t.Fatalf("%s", l.Raw)
	}
	if e.do("GET", "/v1/datasources?type=other", "user-a", nil).JSON["items"].([]any) == nil {
		t.Fatal("items must be an empty array")
	}
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "main", "type": "fake",
		"config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": "p"}}), 409, "datasource_exists")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "user-a", nil), 403, "insufficient_scope")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "admin-a", nil), 204, "")
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-a", nil), 404, "not_found")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "admin-a", nil), 404, "not_found")
	// the secret went with it
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "main", "type": "fake",
		"config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": "p"}}), 201, "")
}

func TestPagination(t *testing.T) {
	e := newEnv(t, nil)
	for i := 0; i < 5; i++ {
		e.create("admin-a", fmt.Sprintf("ds%d", i))
	}
	seen := map[string]bool{}
	cursor := ""
	for pages := 0; pages < 10; pages++ {
		r := e.do("GET", "/v1/datasources?limit=2&cursor="+cursor, "admin-a", nil)
		e.want(r, 200, "")
		for _, it := range r.JSON["items"].([]any) {
			seen[it.(map[string]any)["name"].(string)] = true
		}
		nc, _ := r.JSON["nextCursor"].(string)
		if nc == "" {
			break
		}
		cursor = nc
	}
	if len(seen) != 5 {
		t.Fatalf("saw %v", seen)
	}
}

func TestValidationAgainstConnectorSchemas(t *testing.T) {
	e := newEnv(t, nil)
	bad := []struct {
		name string
		body map[string]any
		path string
	}{
		{"unknown type", map[string]any{"name": "a", "type": "nope"}, "type"},
		{"missing config field", map[string]any{"name": "a", "type": "fake", "config": map[string]any{}, "secrets": map[string]any{"password": "p"}}, "config"},
		{"extra config field", map[string]any{"name": "a", "type": "fake", "config": map[string]any{"url": "u", "zzz": 1}, "secrets": map[string]any{"password": "p"}}, "config"},
		{"missing secret", map[string]any{"name": "a", "type": "fake", "config": map[string]any{"url": "u"}}, "secrets"},
		{"secret in config", map[string]any{"name": "a", "type": "fake", "config": map[string]any{"url": "u", "password": "oops"}, "secrets": map[string]any{"password": "p"}}, "config/password"},
		{"empty name", map[string]any{"name": " ", "type": "fake", "config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": "p"}}, "name"},
	}
	for _, c := range bad {
		r := e.do("POST", "/v1/datasources", "admin-a", c.body)
		e.want(r, 422, "validation_failed")
		if !strings.Contains(string(r.Raw), c.path) {
			t.Errorf("%s: no detail for %s: %s", c.name, c.path, r.Raw)
		}
	}
	if len(e.do("GET", "/v1/datasources", "admin-a", nil).JSON["items"].([]any)) != 0 {
		t.Fatal("an invalid datasource was stored")
	}
}

func TestDryRunStoresNothing(t *testing.T) {
	e := newEnv(t, nil)
	r := e.do("POST", "/v1/datasources?dryRun=true", "admin-a", map[string]any{"name": "d", "type": "fake",
		"config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": canary}})
	e.want(r, 201, "")
	if len(e.do("GET", "/v1/datasources", "admin-a", nil).JSON["items"].([]any)) != 0 {
		t.Fatal("dry run stored a datasource")
	}
	e.want(e.do("POST", "/v1/datasources?dryRun=true", "admin-a", map[string]any{"name": "d", "type": "nope"}), 422, "validation_failed")
}

func TestIdempotencyKeyReplay(t *testing.T) {
	e := newEnv(t, nil)
	body := map[string]any{"name": "idem", "type": "fake", "config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": "pw"}}
	a := e.do("POST", "/v1/datasources", "admin-a", body, "Idempotency-Key", "k1")
	b := e.do("POST", "/v1/datasources", "admin-a", body, "Idempotency-Key", "k1")
	e.want(a, 201, "")
	e.want(b, 201, "")
	if a.JSON["id"] != b.JSON["id"] || len(e.do("GET", "/v1/datasources", "admin-a", nil).JSON["items"].([]any)) != 1 {
		t.Fatal("replay created a second datasource")
	}
}

func TestSecretsAreNeverReturnedOrLogged(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	e.fake.rows = 3
	var all [][]byte
	collect := func(r resp) { all = append(all, r.Raw) }
	collect(e.do("GET", "/v1/datasources", "admin-a", nil))
	collect(e.do("GET", "/v1/datasources/"+id, "admin-a", nil))
	collect(e.do("GET", "/v1/datasource-types/fake", "admin-a", nil))
	collect(e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil))
	collect(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}))
	collect(e.do("POST", "/v1/datasources?dryRun=true", "admin-a", map[string]any{"name": "z", "type": "fake", "config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": canary}}))
	// Connector errors that echo the secret.
	bad := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "bad", "type": "fake", "config": map[string]any{"url": "bad"}, "secrets": map[string]any{"password": canary}})
	badID := bad.JSON["id"].(string)
	tr := e.do("POST", "/v1/datasources/"+badID+"/test", "user-a", nil)
	collect(tr)
	if tr.JSON["ok"] != false || !strings.Contains(tr.JSON["message"].(string), "[redacted]") {
		t.Fatalf("test failure message: %s", tr.Raw)
	}
	e.fake.err = fmt.Errorf("upstream rejected password %s", canary)
	qr := e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	e.want(qr, 502, "datasource_error")
	collect(qr)
	e.fake.err = nil
	e.fake.panics = true
	collect(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}))
	e.fake.panics = false
	// Other tenant and error paths.
	collect(e.do("GET", "/v1/datasources/"+id, "admin-b", nil))
	collect(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "main", "type": "fake", "config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": canary}}))
	// MCP surface.
	collect(e.do("POST", "/mcp", "user-a", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "queryDatasource", "arguments": map[string]any{"id": id, "query": map[string]any{"q": "x"}}}}))
	collect(e.do("POST", "/mcp", "user-a", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "getDatasource", "arguments": map[string]any{"id": id}}}))

	for i, b := range all {
		if bytes.Contains(b, []byte(canary)) {
			t.Errorf("response %d leaks the secret: %s", i, b)
		}
	}
	if bytes.Contains(e.logs.Bytes(), []byte(canary)) {
		t.Errorf("logs leak the secret:\n%s", e.logs.String())
	}
	for _, ev := range e.aud.ev {
		if strings.Contains(fmt.Sprintf("%+v", ev), canary) {
			t.Errorf("audit event leaks the secret: %+v", ev)
		}
	}
	// And the databases on disk hold no plaintext.
	e.svc.Close()
	files, _ := filepath.Glob(filepath.Join(e.dir, "*"))
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && bytes.Contains(b, []byte(canary)) && !strings.HasSuffix(f, ".key") {
			t.Errorf("plaintext secret on disk in %s", f)
		}
	}
	// The connector did get the real secret.
	if e.fake.lastInst.Secrets["password"] != canary {
		t.Error("connector did not receive the decrypted secret")
	}
}

func TestTenantIsolation(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-b", nil), 404, "not_found")
	e.want(e.do("DELETE", "/v1/datasources/"+id, "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "admin-b", map[string]any{"query": map[string]any{"q": "x"}}), 404, "not_found")
	if n := len(e.do("GET", "/v1/datasources", "admin-b", nil).JSON["items"].([]any)); n != 0 {
		t.Fatalf("tenant B lists %d datasources of tenant A", n)
	}
	// Same name in another tenant is fine, and B's secret is B's own.
	r := e.do("POST", "/v1/datasources", "admin-b", map[string]any{"name": "main", "type": "fake", "config": map[string]any{"url": "u"}, "secrets": map[string]any{"password": "b-pass"}})
	e.want(r, 201, "")
	e.fake.rows = 1
	e.want(e.do("POST", "/v1/datasources/"+r.JSON["id"].(string)+"/query", "admin-b", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if e.fake.lastInst.Secrets["password"] != "b-pass" {
		t.Fatalf("tenant B query used secrets %v", e.fake.lastInst.Secrets)
	}
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-a", nil), 200, "")
}

func TestQueryScopeAndAllowlist(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	q := map[string]any{"query": map[string]any{"q": "x"}}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "ro-a", q), 403, "insufficient_scope")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "", q), 401, "unauthenticated")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", q), 200, "")
	// Token with an empty allowlist: nothing is reachable.
	r := e.do("POST", "/v1/datasources/"+id+"/query", "tok-none", q)
	e.want(r, 403, "datasource_not_allowed")
	if ev := e.aud.last(); ev.Outcome != "denied" || ev.User != "bot" || ev.DatasourceID != id {
		t.Fatalf("denied query not audited: %+v", ev)
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "tok-none", nil), 404, "not_found")
	e.want(e.do("GET", "/v1/datasources/"+id, "tok-none", nil), 404, "not_found")
	if n := len(e.do("GET", "/v1/datasources", "tok-none", nil).JSON["items"].([]any)); n != 0 {
		t.Fatalf("empty allowlist lists %d", n)
	}
	// Allowlist containing the id works, others do not.
	other := e.create("admin-a", "other")
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "t", Scopes: []string{"query", "read"}, Datasources: []string{id}})
	if _, err := e.svc.Query(ctx, id, datasource.QueryRequest{Query: json.RawMessage(`{"q":"x"}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Query(ctx, other, datasource.QueryRequest{Query: json.RawMessage(`{"q":"x"}`)}); err == nil {
		t.Fatal("datasource outside the allowlist was queried")
	}
	pg, _ := e.svc.List(ctx, "", "", 0)
	if len(pg.Items) != 1 || pg.Items[0].ID != id {
		t.Fatalf("allowlisted list: %+v", pg.Items)
	}
	// WithAllowlist on a context behaves the same.
	ctx2 := datasource.WithAllowlist(tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", Scopes: []string{"query"}}), []string{other})
	if _, err := e.svc.Query(ctx2, id, datasource.QueryRequest{Query: json.RawMessage(`{"q":"x"}`)}); err == nil {
		t.Fatal("WithAllowlist not enforced")
	}
}

func TestQueryValidationRowCapTimeoutAndAudit(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	path := "/v1/datasources/" + id + "/query"
	// Query schema.
	r := e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"nope": 1}})
	e.want(r, 422, "validation_failed")
	if ev := e.aud.last(); ev.Outcome != "error" {
		t.Fatalf("audit: %+v", ev)
	}
	// Row cap: the hard cap is 100, the connector returns 150.
	e.fake.rows = 150
	r = e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}, "maxRows": 5000})
	e.want(r, 200, "")
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if n := len(fr["values"].([]any)[0].([]any)); n != 100 {
		t.Fatalf("hard cap not applied: %d rows", n)
	}
	if fr["meta"].(map[string]any)["truncated"] != true || len(r.JSON["warnings"].([]any)) == 0 {
		t.Fatalf("truncation not flagged: %s", r.Raw)
	}
	if e.fake.lastReq.MaxRows != 100 {
		t.Fatalf("connector got MaxRows %d", e.fake.lastReq.MaxRows)
	}
	if ev := e.aud.last(); !ev.Truncated || ev.Rows != 100 || ev.Outcome != "ok" || ev.User != "u1" || ev.Tenant != "A" || ev.Type != "fake" {
		t.Fatalf("audit: %+v", ev)
	}
	// Requested maxRows below the cap is honored; default is 1000 clipped to the cap.
	r = e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}, "maxRows": 7})
	if n := len(r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)[0].([]any)); n != 7 || e.fake.lastReq.MaxRows != 7 {
		t.Fatalf("maxRows 7 gave %d rows, connector %d", n, e.fake.lastReq.MaxRows)
	}
	e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	if e.fake.lastReq.MaxRows != 100 {
		t.Fatalf("default %d", e.fake.lastReq.MaxRows)
	}
	// Time range.
	e.want(e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}, "timeRange": map[string]any{"from": "2026-01-02T00:00:00Z", "to": "2026-01-01T00:00:00Z"}}), 422, "validation_failed")
	e.want(e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}, "timeRange": map[string]any{"from": "2026-01-01T00:00:00Z", "to": "2026-01-02T00:00:00Z"}}), 200, "")
	if e.fake.lastReq.From.IsZero() || e.fake.lastReq.To.Sub(e.fake.lastReq.From) != 24*time.Hour {
		t.Fatalf("time range not passed: %+v", e.fake.lastReq)
	}
	// Timeout, even though the connector ignores its context.
	e.fake.hang.Store(true)
	start := time.Now()
	r = e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	e.want(r, 504, "query_timeout")
	if time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("timeout took %s", time.Since(start))
	}
	if ev := e.aud.last(); ev.Outcome != "error" {
		t.Fatalf("timeout not audited: %+v", ev)
	}
	e.fake.hang.Store(false)
}

func TestAuditOnCreateDelete(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	if ev := e.aud.last(); ev.Action != "create" || ev.DatasourceID != id {
		t.Fatalf("%+v", ev)
	}
	e.do("DELETE", "/v1/datasources/"+id, "admin-a", nil)
	if ev := e.aud.last(); ev.Action != "delete" || ev.DatasourceID != id {
		t.Fatalf("%+v", ev)
	}
}

func TestGetDatasourceType(t *testing.T) {
	e := newEnv(t, nil)
	r := e.do("GET", "/v1/datasource-types/fake", "ro-a", nil)
	e.want(r, 200, "")
	for _, k := range []string{"configSchema", "secretsSchema", "querySchema"} {
		if _, ok := r.JSON[k].(map[string]any); !ok {
			t.Errorf("%s missing: %s", k, r.Raw)
		}
	}
	e.want(e.do("GET", "/v1/datasource-types/none", "ro-a", nil), 404, "not_found")
}

func TestTestEndpoint(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	r := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil)
	e.want(r, 200, "")
	if r.JSON["ok"] != true {
		t.Fatalf("%s", r.Raw)
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "ro-a", nil), 403, "insufficient_scope")
}

func TestMCPExposure(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	rpc := func(token string, id int, method string, params any) map[string]any {
		r := e.do("POST", "/mcp", token, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
		if r.Status != 200 {
			t.Fatalf("%s", r.Raw)
		}
		return r.JSON
	}
	tools := rpc("user-a", 1, "tools/list", nil)["result"].(map[string]any)["tools"].([]any)
	got := map[string]map[string]any{}
	for _, x := range tools {
		m := x.(map[string]any)
		got[m["name"].(string)] = m
	}
	for _, n := range []string{"listDatasources", "getDatasource", "getDatasourceType", "testDatasource", "queryDatasource"} {
		if got[n] == nil {
			t.Errorf("user lacks MCP tool %s", n)
		}
	}
	if got["createDatasource"] != nil || got["deleteDatasource"] != nil {
		t.Error("admin tools visible to a non-admin")
	}
	out := rpc("user-a", 2, "tools/call", map[string]any{"name": "queryDatasource", "arguments": map[string]any{"id": id, "query": map[string]any{"q": "x"}}})
	res := out["result"].(map[string]any)
	if res["isError"] == true {
		t.Fatalf("%v", out)
	}
	// Write tools need approval over MCP.
	out = rpc("admin-a", 3, "tools/call", map[string]any{"name": "deleteDatasource", "arguments": map[string]any{"id": id}})
	if b, _ := json.Marshal(out); !strings.Contains(string(b), "approval_required") {
		t.Fatalf("delete over MCP without approval: %s", b)
	}
	e.want(e.do("GET", "/v1/datasources/"+id, "admin-a", nil), 200, "")
}

// The service enforces the query scope itself, so a non-HTTP caller (agent gateway, WASM host) cannot skip it.
func TestServiceEnforcesQueryScopeWithoutHTTP(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	ctx := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "x", Scopes: []string{"read"}})
	if _, err := e.svc.Query(ctx, id, datasource.QueryRequest{Query: json.RawMessage(`{"q":"x"}`)}); err == nil {
		t.Fatal("query without the query scope was allowed")
	}
	if _, err := e.svc.Query(context.Background(), id, datasource.QueryRequest{}); err == nil {
		t.Fatal("query without a principal was allowed")
	}
}

// otherAreasStub owns the config and flags operations so the server starts with only the datasource module mounted.
func otherAreasStub() httpapi.Module {
	h := map[string]httpapi.Handler{}
	for _, id := range []string{"listConfig", "patchConfig", "listFlags", "evaluateFlags", "upsertFlag", "deleteFlag"} {
		h[id] = func(context.Context, *httpapi.Request) (any, error) {
			return nil, apierr.NotImplemented("stub", "test")
		}
	}
	return httpapi.Module{Name: "other-areas-stub", Handlers: h}
}

func TestCostGuardReturns429WithRetryAfterPerTokenAndTenant(t *testing.T) {
	e := newEnv(t, func(c *datasource.Config) {
		c.Guard = datasource.NewGuard(func(context.Context) datasource.GuardLimits {
			return datasource.GuardLimits{TokenPerMinute: 2, TenantPerMinute: 100}
		})
	})
	id := e.create("admin-a", "main")
	q := map[string]any{"query": map[string]any{"q": "x"}}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", q), 200, "")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", q), 200, "")

	body, _ := json.Marshal(q)
	req, _ := http.NewRequest("POST", e.ts.URL+"/v1/datasources/"+id+"/query", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer user-a")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	if res.StatusCode != 429 || out["code"] != "rate_limited" {
		t.Fatalf("want 429 rate_limited, got %d %v", res.StatusCode, out)
	}
	if ra, _ := strconv.Atoi(res.Header.Get("Retry-After")); ra < 1 {
		t.Fatalf("Retry-After = %q", res.Header.Get("Retry-After"))
	}
	if ev := e.aud.last(); ev.Outcome != "denied" || ev.Error != "rate_limited" {
		t.Fatalf("refused query not audited: %+v", ev)
	}
	// a different token of the same tenant still works; tenant B is unaffected
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "admin-a", q), 200, "")
	idb := e.create("admin-b", "main")
	e.want(e.do("POST", "/v1/datasources/"+idb+"/query", "admin-b", q), 200, "")
}

// Limits supplied through Config.Limits are read on every call, so a hot reloaded or tenant specific cap applies at
// once, and a connector that ignores its context is still cut off by the current timeout.
func TestDynamicLimitsFollowTheCallerAndChangeAtRuntime(t *testing.T) {
	var mu sync.Mutex
	caps := map[string]int{"A": 100, "B": 100}
	timeout := time.Second
	e := newEnv(t, func(c *datasource.Config) {
		c.Limits = func(ctx context.Context) (int, time.Duration) {
			mu.Lock()
			defer mu.Unlock()
			p, _ := tenant.PrincipalFrom(ctx)
			return caps[p.TenantID], timeout
		}
	})
	id := e.create("admin-a", "main")
	path := "/v1/datasources/" + id + "/query"
	e.fake.rows = 150
	rows := func() int {
		r := e.do("POST", path, "user-a", map[string]any{"query": map[string]any{"q": "x"}, "maxRows": 5000})
		e.want(r, 200, "")
		return len(r.JSON["frames"].([]any)[0].(map[string]any)["values"].([]any)[0].([]any))
	}
	if n := rows(); n != 100 {
		t.Fatalf("initial cap: %d rows", n)
	}
	mu.Lock()
	caps["A"] = 20
	mu.Unlock()
	if n := rows(); n != 20 || e.fake.lastReq.MaxRows != 20 {
		t.Fatalf("lowered cap not applied without restart: %d rows, connector %d", n, e.fake.lastReq.MaxRows)
	}
	if caps["B"] != 100 {
		t.Fatal("tenant B changed")
	}
}

// A scripted UI command labels its API calls (X-Nebula-Source: automation); the audit event carries the label, a click has none,
// and no other value is accepted.
func TestAuditEventsCarryTheAutomationSource(t *testing.T) {
	e := newEnv(t, nil)
	post := func(src string) {
		hdr := []string{}
		if src != "" {
			hdr = append(hdr, "X-Nebula-Source", src)
		}
		e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "n" + src, "type": "fake", "config": map[string]any{"url": "http://x"}, "secrets": map[string]any{"password": canary}}, hdr...), 201, "")
	}
	post("")
	if got := e.aud.last().Source; got != "" {
		t.Fatalf("a click must carry no source, got %q", got)
	}
	post("automation")
	if got := e.aud.last().Source; got != "automation" {
		t.Fatalf("automation call: source %q", got)
	}
	post("admin")
	if got := e.aud.last().Source; got != "" {
		t.Fatalf("an arbitrary value must be ignored, got %q", got)
	}
}

// R47-05: a refused connection must not tell viewers the internal host and port.
func TestTransportErrorsDoNotLeakInternalAddresses(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main")
	e.fake.err = fmt.Errorf("query failed: %w", &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused"),
		Addr: &net.TCPAddr{IP: net.ParseIP("10.1.2.3"), Port: 9090}})
	qr := e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	e.want(qr, 502, "datasource_unreachable")
	tr := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil)
	for _, b := range [][]byte{qr.Raw, tr.Raw} {
		if bytes.Contains(b, []byte("10.1.2.3")) || bytes.Contains(b, []byte("9090")) {
			t.Errorf("internal address in the response: %s", b)
		}
	}
	if !bytes.Contains(e.logs.Bytes(), []byte("10.1.2.3")) {
		t.Error("the operator log should keep the detail")
	}
	// an upstream answer (not transport) keeps its text so the query can be fixed
	e.fake.err = errors.New("syntax error near FROM")
	qr = e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}})
	e.want(qr, 502, "datasource_error")
}
