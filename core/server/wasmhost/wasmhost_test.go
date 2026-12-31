package wasmhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/tenant"
)

var (
	hostileWasm, helloWasm []byte
	sharedCache            string
	buildErr               error
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wasmhost-test")
	if err != nil {
		panic(err)
	}
	sharedCache = filepath.Join(dir, "cache")
	build := func(pkg, out string) []byte {
		cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", filepath.Join(dir, out), pkg)
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
		if b, err := cmd.CombinedOutput(); err != nil {
			buildErr = fmt.Errorf("building %s: %v\n%s", pkg, err, b)
			return nil
		}
		b, _ := os.ReadFile(filepath.Join(dir, out))
		return b
	}
	hostileWasm = build("./testdata/hostile", "hostile.wasm")
	helloWasm = build("../../../extensions/hello-ext/server", "hello.wasm")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func need(t *testing.T) {
	t.Helper()
	if buildErr != nil {
		t.Fatal(buildErr)
	}
}

func ctxFor(tenantID string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: "u", Scopes: []string{"admin"}})
}

type fakes struct {
	mu      sync.Mutex
	queries []string
	events  []string
}

func (f *fakes) Query(ctx context.Context, id string, req connector.Request) ([]connector.Frame, error) {
	t, _ := tenant.ID(ctx)
	f.mu.Lock()
	f.queries = append(f.queries, t+"/"+id+"/"+string(req.Query))
	f.mu.Unlock()
	return []connector.Frame{{Name: "f-" + t}}, nil
}

func (f *fakes) Publish(ctx context.Context, t, topic string, p json.RawMessage) error {
	f.mu.Lock()
	f.events = append(f.events, t+"/"+topic+"/"+string(p))
	f.mu.Unlock()
	return nil
}

func newHost(t *testing.T, mod func(*Options)) (*Host, *fakes, *MemoryKV) {
	t.Helper()
	need(t)
	f, kv := &fakes{}, NewMemoryKV()
	o := Options{KV: kv, Datasources: f, Events: f, CacheDir: sharedCache}
	if os.Getenv("WASMHOST_DEBUG") != "" {
		o.Logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	if mod != nil {
		mod(&o)
	}
	h, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return h, f, kv
}

func loadHostile(t *testing.T, h *Host, perms []string, lim Limits) *Extension {
	t.Helper()
	return loadHostileAs(t, h, "t.hostile", perms, lim)
}

func loadHostileAs(t *testing.T, h *Host, id string, perms []string, lim Limits) *Extension {
	t.Helper()
	e, err := h.Load(context.Background(), id, perms, hostileWasm, lim)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func call(e *Extension, tenantID, path string, body any) (*GuestResponse, error) {
	var raw json.RawMessage
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	return e.Call(ctxFor(tenantID), GuestRequest{Method: "POST", Path: path, Body: raw})
}

func mustCall(t *testing.T, e *Extension, tenantID, path string, body any) map[string]any {
	t.Helper()
	r, err := call(e, tenantID, path, body)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		t.Fatalf("%s: body %s: %v", path, r.Body, err)
	}
	return out
}

func wantCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) {
		t.Fatalf("want apierr %d/%s, got %v", status, code, err)
	}
	if ae.Status != status || ae.Code != code {
		t.Fatalf("want %d/%s, got %d/%s (%s)", status, code, ae.Status, ae.Code, ae.Message)
	}
}

func TestHelloSampleEchoKVAndForbidden(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e, err := h.Load(context.Background(), "nebula.hello", []string{"kv"}, helloWasm, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := e.Call(ctxFor("A"), GuestRequest{Method: "POST", Path: "echo", Body: json.RawMessage(`{"x":[1,2]}`), DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if string(r.Body) != `{"dryRun":true,"echo":{"x":[1,2]},"tenant":"A"}` {
		t.Fatalf("echo: %s", r.Body)
	}
	for want := 1; want <= 3; want++ {
		r, err = e.Call(ctxFor("A"), GuestRequest{Method: "GET", Path: "counter"})
		if err != nil || string(r.Body) != fmt.Sprintf(`{"counter":%d}`, want) {
			t.Fatalf("counter %d: %v %s", want, err, r.Body)
		}
	}
	r, _ = e.Call(ctxFor("B"), GuestRequest{Method: "GET", Path: "counter"})
	if string(r.Body) != `{"counter":1}` {
		t.Fatalf("tenant B must have its own counter, got %s", r.Body)
	}
	r, err = e.Call(ctxFor("A"), GuestRequest{Method: "GET", Path: "forbidden"})
	if err != nil || !strings.Contains(string(r.Body), "permission_denied") {
		t.Fatalf("forbidden call must be refused by the host: %v %s", err, r.Body)
	}
	r, _ = e.Call(ctxFor("A"), GuestRequest{Method: "GET", Path: "nope"})
	if r.Status != 404 || r.Error == nil || r.Error.Code != "not_found" {
		t.Fatalf("guest 404: %+v", r)
	}
}

func TestCrossTenantKVAndMemoryIsolation(t *testing.T) {
	h, _, kv := newHost(t, nil)
	e := loadHostile(t, h, []string{"kv"}, Limits{})
	mustCall(t, e, "A", "kvset", map[string]string{"K": "secret", "V": "a-data"})
	if got := mustCall(t, e, "A", "kvget", "secret"); got["v"] != "a-data" || got["found"] != true {
		t.Fatalf("A must read its own key: %v", got)
	}
	// the guest cannot name another tenant: same key as B finds nothing
	if got := mustCall(t, e, "B", "kvget", "secret"); got["found"] != false || got["v"] != "" {
		t.Fatalf("B read A's key: %v", got)
	}
	// even a hand-crafted key cannot reach across tenants
	if got := mustCall(t, e, "B", "kvget", "A/secret"); got["found"] != false {
		t.Fatalf("crafted key crossed tenants: %v", got)
	}
	if _, found, _ := kv.Get(context.Background(), "A", "t.hostile", "secret"); !found {
		t.Fatal("value should be stored under tenant A and the extension id")
	}
	if _, found, _ := kv.Get(context.Background(), "B", "t.hostile", "secret"); found {
		t.Fatal("tenant B must have no such key")
	}
	// a second extension of the same tenant has its own namespace
	e2, err := h.Load(context.Background(), "t.other", []string{"kv"}, hostileWasm, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustCall(t, e2, "A", "kvget", "secret"); got["found"] != false {
		t.Fatalf("other extension read this extension's key: %v", got)
	}

	// no shared wasm memory between tenants
	mustCall(t, e, "A", "mark", "A-private")
	if got := mustCall(t, e, "B", "ok", nil); got["mark"] != "" {
		t.Fatalf("tenant B observed tenant A's guest memory: %v", got)
	}
	if got := mustCall(t, e, "A", "ok", nil); got["mark"] != "A-private" {
		t.Fatalf("tenant A lost its instance state: %v", got)
	}
	if e.Instances() != 2 {
		t.Fatalf("want one instance per tenant, got %d", e.Instances())
	}
}

func TestKVRequiresPermission(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{})
	got := mustCall(t, e, "A", "kvset", map[string]string{"K": "k", "V": "v"})
	if !strings.Contains(got["err"].(string), "permission_denied") {
		t.Fatalf("kv without permission must be denied: %v", got)
	}
}

func TestInfiniteLoopIsKilledAndExtensionRecovers(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{Timeout: 400 * time.Millisecond})
	start := time.Now()
	_, err := call(e, "A", "loop", nil)
	wantCode(t, err, 504, "extension_timeout")
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("loop was not stopped promptly: %v", d)
	}
	if got := mustCall(t, e, "A", "ok", nil); got["tenant"] != "A" {
		t.Fatal("extension must serve again after a timeout")
	}
}

func TestMemoryBombIsContained(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{MemoryPages: 640}) // 40 MiB cap
	_, err := call(e, "A", "membomb", nil)
	if err == nil {
		t.Fatal("memory bomb must fail")
	}
	var ae *apierr.Error
	if !errors.As(err, &ae) || (ae.Code != "extension_crashed" && ae.Code != "extension_timeout") {
		t.Fatalf("unexpected error %v", err)
	}
	if got := mustCall(t, e, "A", "ok", nil); got["tenant"] != "A" {
		t.Fatal("host and extension must survive a memory bomb")
	}
}

func TestGuestPanicDoesNotCrashHost(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{})
	_, err := call(e, "A", "panic", nil)
	wantCode(t, err, 502, "extension_crashed")
	if got := mustCall(t, e, "A", "ok", nil); got["mark"] != "" {
		t.Fatal("instance must have been reset after the crash")
	}
	// a crash in tenant A must not affect tenant B's state
	mustCall(t, e, "B", "mark", "B-state")
	_, err = call(e, "A", "panic", nil)
	wantCode(t, err, 502, "extension_crashed")
	if got := mustCall(t, e, "B", "ok", nil); got["mark"] != "B-state" {
		t.Fatalf("tenant B instance was disturbed by A's crash: %v", got)
	}
}

func TestOversizedAndMalformedResponses(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{MaxResponseBytes: 1 << 20})
	_, err := call(e, "A", "huge", nil)
	wantCode(t, err, 502, "extension_response_too_large")
	_, err = call(e, "A", "garbage", nil)
	wantCode(t, err, 502, "extension_bad_response")
	_, err = call(e, "A", "badptr", nil)
	if err == nil {
		t.Fatal("out-of-range response pointer must fail")
	}
	if got := mustCall(t, e, "A", "ok", nil); got["tenant"] != "A" {
		t.Fatal("extension must keep working")
	}
	// request side
	_, err = e.Call(ctxFor("A"), GuestRequest{Method: "POST", Path: "ok", Body: json.RawMessage(`"` + strings.Repeat("x", 2<<20) + `"`)})
	wantCode(t, err, 413, "payload_too_large")
}

func TestGuestHasNoFilesystem(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{})
	if got := mustCall(t, e, "A", "fs", nil); got["err"] == "" || got["err"] == nil {
		t.Fatalf("reading /etc/passwd must fail inside the sandbox: %v", got)
	}
}

func TestHTTPAllowlist(t *testing.T) {
	var hits []string
	var mu sync.Mutex
	secret := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/secret", http.StatusFound)
		default:
			fmt.Fprint(w, "payload:"+r.URL.Path+":"+r.Header.Get("Authorization"))
		}
	}))
	defer secret.Close()
	hostPort := strings.TrimPrefix(secret.URL, "http://")

	h, _, _ := newHost(t, func(o *Options) { o.AllowPrivateNet = true })
	allowed := loadHostileAs(t, h, "t.allowed", []string{"http:" + hostPort}, Limits{})
	denyAll := loadHostileAs(t, h, "t.deny", []string{"kv", "http:api.example.com"}, Limits{})

	fetch := func(e *Extension, u string) map[string]any {
		return mustCall(t, e, "A", "fetch", map[string]string{"URL": u})
	}
	if got := fetch(allowed, secret.URL+"/ok"); got["body"] != "payload:/ok:" {
		t.Fatalf("allowlisted fetch failed: %v", got)
	}
	// not in the allowlist
	if got := fetch(denyAll, secret.URL+"/stolen"); !strings.Contains(got["err"].(string), "permission_denied") {
		t.Fatalf("forbidden host must be denied: %v", got)
	}
	// same host, different port is a different permission
	other := strings.Replace(secret.URL, hostPort[strings.LastIndex(hostPort, ":")+1:], "1", 1)
	if got := fetch(allowed, other+"/x"); !strings.Contains(got["err"].(string), "permission_denied") {
		t.Fatalf("other port must be denied: %v", got)
	}
	// non-http schemes and credentials in URLs
	for _, u := range []string{"file:///etc/passwd", "ftp://" + hostPort + "/x", "http://user:pw@" + hostPort + "/x"} {
		if got := fetch(allowed, u); got["err"] == "" || got["body"] != "" {
			t.Fatalf("%s must be denied: %v", u, got)
		}
	}
	// redirects are not followed, so an allowed host cannot bounce to another one
	if got := fetch(allowed, secret.URL+"/redirect"); strings.Contains(fmt.Sprint(got["body"]), "payload:/secret") {
		t.Fatalf("redirect was followed: %v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, p := range hits {
		if p == "/stolen" || p == "/secret" {
			t.Fatalf("server saw forbidden request %s (hits %v)", p, hits)
		}
	}
}

func TestHTTPBlocksPrivateAddressesByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "internal") }))
	defer srv.Close()
	h, _, _ := newHost(t, nil) // AllowPrivateNet false
	e := loadHostile(t, h, []string{"http:" + strings.TrimPrefix(srv.URL, "http://")}, Limits{})
	got := mustCall(t, e, "A", "fetch", map[string]string{"URL": srv.URL})
	if got["body"] == "internal" || !strings.Contains(got["err"].(string), "not allowed") {
		t.Fatalf("an allowlisted loopback address must still be blocked (SSRF): %v", got)
	}
}

func TestHTTPResponseCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("z", 5000)))
	}))
	defer srv.Close()
	h, _, _ := newHost(t, func(o *Options) { o.AllowPrivateNet = true })
	e := loadHostile(t, h, []string{"http:" + strings.TrimPrefix(srv.URL, "http://")}, Limits{MaxHTTPBytes: 1000})
	got := mustCall(t, e, "A", "fetch", map[string]string{"URL": srv.URL})
	if !strings.Contains(got["err"].(string), "too_large") {
		t.Fatalf("oversized upstream response must be refused: %v", got)
	}
}

func TestDatasourceAndEventsAreGated(t *testing.T) {
	h, f, _ := newHost(t, nil)
	e := loadHostile(t, h, []string{"datasource:prom", "events:alerts"}, Limits{})
	hc := func(tn, op string, args any) map[string]any {
		return mustCall(t, e, tn, "hostcall", map[string]any{"Op": op, "Args": args})
	}
	got := hc("A", "datasource.query", map[string]any{"id": "prom", "query": map[string]string{"q": "up"}})
	if got["err"] != "" || !strings.Contains(string(mustJSON(got["result"])), "f-A") {
		t.Fatalf("permitted datasource query failed: %v", got)
	}
	if got := hc("B", "datasource.query", map[string]any{"id": "prom", "query": 1}); !strings.Contains(string(mustJSON(got["result"])), "f-B") {
		t.Fatalf("tenant for datasource must be the caller's: %v", got)
	}
	if got := hc("A", "datasource.query", map[string]any{"id": "secretdb", "query": 1}); !strings.Contains(got["err"].(string), "permission_denied") {
		t.Fatalf("datasource outside permissions must be denied: %v", got)
	}
	if got := hc("A", "events.publish", map[string]any{"topic": "alerts", "payload": "x"}); got["err"] != "" {
		t.Fatalf("permitted event failed: %v", got)
	}
	if got := hc("A", "events.publish", map[string]any{"topic": "audit", "payload": "x"}); !strings.Contains(got["err"].(string), "permission_denied") {
		t.Fatalf("event topic outside permissions must be denied: %v", got)
	}
	if got := hc("A", "no.such.op", nil); !strings.Contains(got["err"].(string), "invalid_argument") {
		t.Fatalf("unknown op: %v", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queries) != 2 || strings.HasPrefix(f.queries[0], "B") || !strings.HasPrefix(f.queries[1], "B/prom") {
		t.Fatalf("queries recorded %v", f.queries)
	}
	if len(f.events) != 1 || !strings.HasPrefix(f.events[0], "A/alerts/") {
		t.Fatalf("events recorded %v", f.events)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestHostCallQuota(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, []string{"kv"}, Limits{MaxHostCalls: 3})
	if got := mustCall(t, e, "A", "burst", 3); got["err"] != "" {
		t.Fatalf("within budget: %v", got)
	}
	if got := mustCall(t, e, "A", "burst", 50); !strings.Contains(got["err"].(string), "quota_exceeded") {
		t.Fatalf("a request making too many host calls must be cut off: %v", got)
	}
	if got := mustCall(t, e, "A", "burst", 3); got["err"] != "" {
		t.Fatalf("the budget is per request: %v", got)
	}
}

func TestConcurrencyLimit(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{MaxConcurrent: 1, Timeout: 1500 * time.Millisecond})
	done := make(chan error, 1)
	go func() { _, err := call(e, "A", "loop", nil); done <- err }()
	for len(e.sem) == 0 { // wait until the loop call holds the only slot
		time.Sleep(time.Millisecond)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, err := call(e, "B", "ok", nil)
		var ae *apierr.Error
		if errors.As(err, &ae) && ae.Status == 429 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("second concurrent call was never rejected: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	wantCode(t, <-done, 504, "extension_timeout")
}

func TestInstanceCapEvictsIdleTenants(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{MaxInstances: 2})
	for _, tn := range []string{"A", "B", "C", "D"} {
		mustCall(t, e, tn, "ok", nil)
	}
	if e.Instances() != 2 {
		t.Fatalf("instances %d, want 2", e.Instances())
	}
}

func TestCallWithoutTenantIsRejected(t *testing.T) {
	h, _, _ := newHost(t, nil)
	e := loadHostile(t, h, nil, Limits{})
	_, err := e.Call(context.Background(), GuestRequest{Method: "GET", Path: "ok"})
	wantCode(t, err, 401, "unauthenticated")
}

func TestCompileCacheIsPersisted(t *testing.T) {
	dir := t.TempDir()
	h, _, _ := newHost(t, func(o *Options) { o.CacheDir = dir })
	loadHostile(t, h, nil, Limits{})
	var n int
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	if n == 0 {
		t.Fatal("compiled module was not written to the compile cache")
	}
	// the same bytes load again (second extension id) and still work
	h2, _, _ := newHost(t, func(o *Options) { o.CacheDir = dir })
	e := loadHostile(t, h2, nil, Limits{})
	mustCall(t, e, "A", "ok", nil)
}

func TestModuleMustExportABI(t *testing.T) {
	h, _, _ := newHost(t, nil)
	// smallest valid wasm module: no exports
	if _, err := h.Load(context.Background(), "t.empty", nil, []byte{0, 'a', 's', 'm', 1, 0, 0, 0}, Limits{}); err == nil || !strings.Contains(err.Error(), "alloc") {
		t.Fatalf("module without ABI exports must be rejected, got %v", err)
	}
	if _, err := h.Load(context.Background(), "t.junk", nil, []byte("junk"), Limits{}); err == nil {
		t.Fatal("garbage must not load")
	}
}

func TestSQLiteKVTenantScoped(t *testing.T) {
	kv, err := OpenSQLiteKV(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	ctx := context.Background()
	kv.Set(ctx, "A", "x", "k1", "va")
	kv.Set(ctx, "B", "x", "k1", "vb")
	kv.Set(ctx, "A", "y", "k1", "vy")
	kv.Set(ctx, "A", "x", "pre_1", "1")
	kv.Set(ctx, "A", "x", "preX1", "1")
	for _, c := range []struct{ t, e, want string }{{"A", "x", "va"}, {"B", "x", "vb"}, {"A", "y", "vy"}} {
		if v, ok, _ := kv.Get(ctx, c.t, c.e, "k1"); !ok || v != c.want {
			t.Fatalf("%s/%s got %q", c.t, c.e, v)
		}
	}
	if _, ok, _ := kv.Get(ctx, "C", "x", "k1"); ok {
		t.Fatal("unknown tenant read data")
	}
	if keys, _ := kv.List(ctx, "B", "x", "", 10); len(keys) != 1 {
		t.Fatalf("B list leaked: %v", keys)
	}
	if keys, _ := kv.List(ctx, "A", "x", "pre_", 10); len(keys) != 1 || keys[0] != "pre_1" {
		t.Fatalf("LIKE wildcard must be escaped: %v", keys)
	}
	kv.Set(ctx, "A", "x", "k1", "v2")
	if v, _, _ := kv.Get(ctx, "A", "x", "k1"); v != "v2" {
		t.Fatal("upsert failed")
	}
	kv.Delete(ctx, "A", "x", "k1")
	if _, ok, _ := kv.Get(ctx, "A", "x", "k1"); ok {
		t.Fatal("delete failed")
	}
	if v, ok, _ := kv.Get(ctx, "B", "x", "k1"); !ok || v != "vb" {
		t.Fatal("delete crossed tenants")
	}
}

func TestPermsParsing(t *testing.T) {
	p := ParsePerms([]string{"kv", "http:api.example.com", "http:*.cdn.test", "http:localhost:8080", "datasource:prom", "events:a.b", "secret:x", "agent:invoke"})
	cases := []struct {
		url  string
		want bool
	}{
		{"https://api.example.com/x", true},
		{"https://API.example.com/x", true},
		{"http://api.example.com/x", true},
		{"https://api.example.com:8443/x", false},
		{"https://evil.com/api.example.com", false},
		{"https://api.example.com.evil.com/", false},
		{"https://a.cdn.test/", true},
		{"https://cdn.test/", false},
		{"https://xcdn.test/", false},
		{"http://localhost:8080/", true},
		{"http://localhost/", false},
		{"gopher://api.example.com/", false},
	}
	for _, c := range cases {
		u, _ := url.Parse(c.url)
		if got := p.AllowsURL(u); got != c.want {
			t.Errorf("%s: got %v want %v", c.url, got, c.want)
		}
	}
	if !p.KV || !p.Datasources["prom"] || !p.Events["a.b"] || p.Datasources["other"] {
		t.Fatalf("parsed %+v", p)
	}
}
