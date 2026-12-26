package wasmhost

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/events"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

// ---- M4.6: KV key-count quota ----

func TestKVKeyQuota(t *testing.T) {
	sq, err := OpenSQLiteKV(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	for name, kv := range map[string]KV{"memory": NewMemoryKV(), "sqlite": sq} {
		t.Run(name, func(t *testing.T) {
			h, _, _ := newHost(t, func(o *Options) { o.KV = kv })
			e := loadHostile(t, h, []string{"kv"}, Limits{MaxKVKeys: 3})
			set := func(tn, k string) string {
				return mustCall(t, e, tn, "hostcall", map[string]any{"Op": "kv.set", "Args": map[string]any{"key": k, "value": "v"}})["err"].(string)
			}
			for i := 0; i < 3; i++ {
				if got := set("A", fmt.Sprintf("k%d", i)); got != "" {
					t.Fatalf("key %d within quota refused: %s", i, got)
				}
			}
			if got := set("A", "k3"); !strings.Contains(got, "quota_exceeded") {
				t.Fatalf("4th key must hit the quota, got %q", got)
			}
			if got := set("A", "k1"); got != "" {
				t.Fatalf("overwriting an existing key must not count: %s", got)
			}
			if got := set("B", "k0"); got != "" {
				t.Fatalf("quota is per tenant: %s", got)
			}
			mustCall(t, e, "A", "hostcall", map[string]any{"Op": "kv.delete", "Args": map[string]any{"key": "k0"}})
			if got := set("A", "k3"); got != "" {
				t.Fatalf("delete must free a slot: %s", got)
			}
			// a second extension has its own quota
			e2 := loadHostileAs(t, h, "t.other", []string{"kv"}, Limits{MaxKVKeys: 3})
			if got := mustCall(t, e2, "A", "hostcall", map[string]any{"Op": "kv.set", "Args": map[string]any{"key": "z", "value": "v"}})["err"]; got != "" {
				t.Fatalf("quota is per extension: %v", got)
			}
		})
	}
}

func TestKVQuotaHoldsUnderConcurrency(t *testing.T) {
	kv, err := OpenSQLiteKV(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer kv.Close()
	done := make(chan error, 40)
	for i := 0; i < 40; i++ {
		go func(i int) { done <- kv.SetLimited(context.Background(), "A", "x", fmt.Sprintf("k%d", i), "v", 5) }(i)
	}
	ok := 0
	for i := 0; i < 40; i++ {
		if err := <-done; err == nil {
			ok++
		}
	}
	keys, _ := kv.List(context.Background(), "A", "x", "", 100)
	if ok != 5 || len(keys) != 5 {
		t.Fatalf("quota 5 but %d writes succeeded and %d keys stored", ok, len(keys))
	}
}

// ---- M4.6: datasource and events through the real services ----

type hostEnv struct {
	h   *Host
	svc *datasource.Service
	bus *events.Bus
	id  string // datasource id in tenant A
}

type stubConn struct{}

func (stubConn) Type() string                                   { return "stub" }
func (stubConn) Title() string                                  { return "Stub" }
func (stubConn) ConfigSchema() json.RawMessage                  { return json.RawMessage(`{"type":"object"}`) }
func (stubConn) SecretsSchema() json.RawMessage                 { return json.RawMessage(`{"type":"object"}`) }
func (stubConn) QuerySchema() json.RawMessage                   { return json.RawMessage(`{"type":"object"}`) }
func (stubConn) Test(context.Context, connector.Instance) error { return nil }
func (stubConn) Query(_ context.Context, in connector.Instance, _ connector.Request) ([]connector.Frame, error) {
	return []connector.Frame{{Name: "ok-" + in.ID}}, nil
}

func newHostEnv(t *testing.T, guard *datasource.Guard) *hostEnv {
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
	reg.Register(stubConn{})
	svc, err := datasource.Open(dir, datasource.Config{Registry: reg, Secrets: v, Guard: guard, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close(); v.Close() })
	adminA := tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "adm", Scopes: []string{"admin"}})
	ds, err := svc.Create(adminA, datasource.CreateRequest{Name: "main", Type: "stub", Config: json.RawMessage(`{}`), Secrets: map[string]string{}}, false)
	if err != nil {
		t.Fatal(err)
	}
	bus := events.New()
	h, _, _ := newHost(t, func(o *Options) {
		o.Datasources = datasource.HostQuerier{S: svc}
		o.Events = bus
	})
	return &hostEnv{h: h, svc: svc, bus: bus, id: ds.ID}
}

func callAs(t *testing.T, e *Extension, p tenant.Principal, op string, args any) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"Op": op, "Args": args})
	r, err := e.Call(tenant.WithPrincipal(context.Background(), p), GuestRequest{Method: "POST", Path: "hostcall", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Err string }
	_ = json.Unmarshal(r.Body, &out)
	if out.Err == "" {
		return "ok:" + string(r.Body)
	}
	return out.Err
}

func TestDatasourceHostCallEnforcesPrincipalAndExtensionAllowlist(t *testing.T) {
	he := newHostEnv(t, nil)
	e := loadHostile(t, he.h, []string{"datasource:" + he.id}, Limits{})
	noPerm := loadHostileAs(t, he.h, "t.noperm", nil, Limits{})
	q := map[string]any{"id": he.id, "query": map[string]any{}}
	admin := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"admin"}}

	if got := callAs(t, e, admin, "datasource.query", q); !strings.HasPrefix(got, "ok:") || !strings.Contains(got, "ok-"+he.id) {
		t.Fatalf("permitted query: %s", got)
	}
	// the extension's own manifest allowlist, even for a principal with every scope
	if got := callAs(t, noPerm, admin, "datasource.query", q); !strings.Contains(got, "permission_denied") {
		t.Fatalf("extension without datasource:<id> must be denied: %s", got)
	}
	// the principal's scopes: a read-only user cannot query through an extension
	readOnly := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"read"}}
	if got := callAs(t, e, readOnly, "datasource.query", q); !strings.Contains(got, "insufficient_scope") {
		t.Fatalf("scope must be enforced for host calls: %s", got)
	}
	// the principal's token allowlist
	scoped := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"query"}, Datasources: []string{}}
	if got := callAs(t, e, scoped, "datasource.query", q); !strings.Contains(got, "datasource_not_allowed") {
		t.Fatalf("token allowlist must be enforced for host calls: %s", got)
	}
	allowed := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"query"}, Datasources: []string{he.id}}
	if got := callAs(t, e, allowed, "datasource.query", q); !strings.HasPrefix(got, "ok:") {
		t.Fatalf("allowlisted token: %s", got)
	}
	// another tenant cannot reach tenant A's datasource by id, whatever the extension asks for
	adminB := tenant.Principal{TenantID: "B", UserID: "u", Scopes: []string{"admin"}}
	if got := callAs(t, e, adminB, "datasource.query", q); !strings.Contains(got, "not_found") {
		t.Fatalf("cross-tenant datasource access: %s", got)
	}
	// a guest cannot smuggle a different id, tenant or principal through extra argument fields
	smuggle := map[string]any{"id": he.id, "query": map[string]any{}, "tenant": "A", "scopes": []string{"admin"}, "datasources": []string{"*"}}
	if got := callAs(t, e, adminB, "datasource.query", smuggle); !strings.Contains(got, "not_found") {
		t.Fatalf("guest-supplied tenant must be ignored: %s", got)
	}
	// no principal at all: refused by the service
	r, err := e.Call(context.Background(), GuestRequest{Method: "POST", Path: "hostcall", Body: mustJSON(map[string]any{"Op": "datasource.query", "Args": q})})
	if err == nil && !strings.Contains(string(r.Body), "unauthenticated") && !strings.Contains(string(r.Body), "err") {
		t.Fatalf("anonymous host call: %v %s", err, r.Body)
	}
}

func TestDatasourceHostCallsShareTheQueryBudget(t *testing.T) {
	g := datasource.NewGuard(func(context.Context) datasource.GuardLimits { return datasource.GuardLimits{TenantPerMinute: 2} })
	he := newHostEnv(t, g)
	e := loadHostile(t, he.h, []string{"datasource:" + he.id}, Limits{})
	p := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"query"}}
	q := map[string]any{"id": he.id, "query": map[string]any{}}
	for i := 0; i < 2; i++ {
		if got := callAs(t, e, p, "datasource.query", q); !strings.HasPrefix(got, "ok:") {
			t.Fatalf("query %d: %s", i, got)
		}
	}
	if got := callAs(t, e, p, "datasource.query", q); !strings.Contains(got, "rate_limited") {
		t.Fatalf("a hostile extension must not escape the cost guard: %s", got)
	}
}

func TestEventsHostCallIsTenantScopedAndAllowlisted(t *testing.T) {
	he := newHostEnv(t, nil)
	e := loadHostile(t, he.h, []string{"events:alerts"}, Limits{})
	subA, cancelA := he.bus.Subscribe("A", "alerts", 8)
	defer cancelA()
	subB, cancelB := he.bus.Subscribe("B", "alerts", 8)
	defer cancelB()
	subAudit, cancelX := he.bus.Subscribe("A", "audit", 8)
	defer cancelX()
	pA := tenant.Principal{TenantID: "A", UserID: "u", Scopes: []string{"admin"}}

	// a guest naming another tenant in its arguments still publishes as its caller's tenant
	if got := callAs(t, e, pA, "events.publish", map[string]any{"topic": "alerts", "payload": map[string]any{"n": 1}, "tenant": "B"}); !strings.HasPrefix(got, "ok:") {
		t.Fatalf("publish: %s", got)
	}
	select {
	case ev := <-subA:
		if ev.Tenant != "A" || string(ev.Payload) != `{"n":1}` {
			t.Fatalf("%+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tenant A subscriber got nothing")
	}
	select {
	case ev := <-subB:
		t.Fatalf("tenant B received tenant A's event: %+v", ev)
	default:
	}
	if got := callAs(t, e, pA, "events.publish", map[string]any{"topic": "audit", "payload": 1}); !strings.Contains(got, "permission_denied") {
		t.Fatalf("topic outside the manifest allowlist: %s", got)
	}
	select {
	case ev := <-subAudit:
		t.Fatalf("denied publish was delivered: %+v", ev)
	default:
	}
	big := strings.Repeat("x", maxValueLen+1)
	if got := callAs(t, e, pA, "events.publish", map[string]any{"topic": "alerts", "payload": big}); !strings.Contains(got, "invalid_argument") {
		t.Fatalf("oversized payload: %s", got)
	}
}
