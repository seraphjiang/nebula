package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/tenant"
)

type recAudit struct {
	mu sync.Mutex
	es []audit.Entry
}

func (r *recAudit) Record(_ context.Context, e audit.Entry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.es = append(r.es, e)
	return nil
}
func (r *recAudit) actions() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var a []string
	for _, e := range r.es {
		a = append(a, e.Action+":"+e.Outcome)
	}
	return strings.Join(a, ",")
}

type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func tokenEnv(t *testing.T, mut func(*Config)) (*env, *recAudit, *logBuf) {
	au, lb := &recAudit{}, &logBuf{}
	e := newEnv(t, opts{mutate: func(c *Config, _ string) {
		c.Audit = au
		c.Log = slog.New(slog.NewTextHandler(lb, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if mut != nil {
			mut(c)
		}
	}})
	return e, au, lb
}

func TestTokenLifecycleRotateRevokeLastUsed(t *testing.T) {
	e, au, logs := tokenEnv(t, nil)
	admin := e.adminSession()
	e.mkUser(admin, "ed", "editor")
	e.mkUser(admin, "eve", "editor")
	ed, _ := e.login("ed", "a-long-password-ed")
	eve, _ := e.login("eve", "a-long-password-eve")

	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"ds1"}, "ttlSeconds": 3600, "label": "ci"}, ed.opts()...)
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	tok, id := r.JSON["token"].(string), r.JSON["id"].(string)

	// hashed at rest: the secret is nowhere in the database
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM tokens WHERE hash=? OR id=? OR label=?`, tok, tok, tok).Scan(&n)
	if n != 0 {
		t.Fatal("token secret stored in clear")
	}
	// never listed
	l := e.do("GET", "/v1/tokens", nil, ed.opts()...)
	if strings.Contains(string(l.Raw), tok) || l.Status != 200 {
		t.Fatalf("list leaks: %s", l.Raw)
	}
	if it := l.JSON["items"].([]any)[0].(map[string]any); it["lastUsedAt"] != nil {
		t.Errorf("never used yet: %v", it)
	}

	// last used is recorded (to about a minute)
	e.clk.Add(5 * time.Second)
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); g.Status != 200 {
		t.Fatalf("%d", g.Status)
	}
	l = e.do("GET", "/v1/tokens", nil, ed.opts()...)
	it := l.JSON["items"].([]any)[0].(map[string]any)
	if it["lastUsedAt"] == nil {
		t.Fatalf("lastUsedAt missing: %s", l.Raw)
	}

	// another user cannot rotate it (it looks like it does not exist); an admin cannot either
	for _, s := range []session{eve, admin} {
		if x := e.do("POST", "/v1/tokens/"+id+"/rotate", nil, s.opts()...); x.Status != 404 {
			t.Errorf("foreign rotate: %d %s", x.Status, x.Raw)
		}
	}
	// a token cannot rotate itself or mint
	if x := e.do("POST", "/v1/tokens/"+id+"/rotate", nil, withBearer(tok)); x.Status < 400 {
		t.Errorf("token rotated itself: %d", x.Status)
	}
	if x := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, withBearer(tok)); x.Status != 403 {
		t.Errorf("token minted: %d", x.Status)
	}

	// rotate: same grant, new secret, old one dead at once
	x := e.do("POST", "/v1/tokens/"+id+"/rotate", nil, ed.opts()...)
	if x.Status != 201 {
		t.Fatalf("%d %s", x.Status, x.Raw)
	}
	tok2, id2 := x.JSON["token"].(string), x.JSON["id"].(string)
	if tok2 == tok || id2 == id || x.JSON["label"] != "ci" || fmt.Sprint(x.JSON["datasources"]) != "[ds1]" || fmt.Sprint(x.JSON["scopes"]) != "[query read]" {
		t.Fatalf("rotated: %s", x.Raw)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); g.Status != 401 {
		t.Fatalf("old secret still works: %d", g.Status)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok2)); g.Status != 200 {
		t.Fatalf("new secret: %d", g.Status)
	}
	// rotating the already-replaced token fails
	if y := e.do("POST", "/v1/tokens/"+id+"/rotate", nil, ed.opts()...); y.Status != 404 {
		t.Errorf("rotate twice: %d", y.Status)
	}
	// dry run mints nothing
	if y := e.do("POST", "/v1/tokens/"+id2+"/rotate?dryRun=true", nil, ed.opts()...); y.Status >= 300 {
		t.Errorf("dry run: %d %s", y.Status, y.Raw)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok2)); g.Status != 200 {
		t.Fatal("dry run rotated")
	}

	// owner reduced to a read-only role: rotation can no longer carry 'query' (never exceeds the creator's scopes)
	e.s.db.Exec(`INSERT INTO roles(tenant_id,name,scopes,datasources) VALUES('acme','ro','["read"]','["*"]')`)
	e.s.db.Exec(`UPDATE users SET roles='["ro"]' WHERE username='ed'`)
	ed2, lr := e.login("ed", "a-long-password-ed")
	if lr.Status != 200 {
		t.Fatalf("login %d", lr.Status)
	}
	if y := e.do("POST", "/v1/tokens/"+id2+"/rotate", nil, ed2.opts()...); y.Status != 403 || y.JSON["code"] != "scope_escalation" {
		t.Errorf("rotation exceeded creator scopes: %d %s", y.Status, y.Raw)
	}
	// and meanwhile the live token is already capped to what the owner still has
	if me := e.do("GET", "/v1/auth/me", nil, withBearer(tok2)); me.Status != 200 || strings.Contains(fmt.Sprint(me.JSON["scopes"]), "query") {
		t.Errorf("token kept scopes its owner lost: %s", me.Raw)
	}

	// revoke: owner yes, other user no, admin yes
	z := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, ed2.opts()...)
	zid := z.JSON["id"].(string)
	if y := e.do("DELETE", "/v1/tokens/"+zid, nil, eve.opts()...); y.Status != 404 {
		t.Errorf("foreign revoke: %d", y.Status)
	}
	if y := e.do("DELETE", "/v1/tokens/"+zid, nil, admin.opts()...); y.Status != 204 {
		t.Errorf("admin revoke: %d", y.Status)
	}
	// admins list the tenant, users only their own
	all := e.do("GET", "/v1/tokens?all=true", nil, admin.opts()...)
	mine := e.do("GET", "/v1/tokens?all=true", nil, eve.opts()...)
	if len(all.JSON["items"].([]any)) < 3 || len(mine.JSON["items"].([]any)) != 0 {
		t.Errorf("listing scope: all=%d mine=%d", len(all.JSON["items"].([]any)), len(mine.JSON["items"].([]any)))
	}

	// audit: lifecycle recorded, secrets never
	a := au.actions()
	for _, want := range []string{"token.create:ok", "token.rotate:ok", "token.rotate:denied", "token.revoke:ok", "token.revoke:denied"} {
		if !strings.Contains(a, want) {
			t.Errorf("audit lacks %s: %s", want, a)
		}
	}
	au.mu.Lock()
	raw, _ := json.Marshal(au.es)
	au.mu.Unlock()
	for _, secret := range []string{tok, tok2, strings.TrimPrefix(tok, "nbl_")} {
		if strings.Contains(string(raw), secret) || strings.Contains(logs.String(), secret) || strings.Contains(e.out.String(), secret) {
			t.Errorf("token secret found in audit rows or logs")
		}
	}
	// the audit actor is the user, tenant is set
	au.mu.Lock()
	if au.es[0].Tenant != "acme" || au.es[0].Actor == "" {
		t.Errorf("entry %+v", au.es[0])
	}
	au.mu.Unlock()
}

func TestTokenEscalationAttempts(t *testing.T) {
	e, au, _ := tokenEnv(t, nil)
	admin := e.adminSession()
	e.mkUser(admin, "view", "viewer")
	v, _ := e.login("view", "a-long-password-view")
	for _, sc := range [][]string{{"write"}, {"admin"}, {"read", "admin"}, {"approve:auto"}, {"query", "agent", "write"}} {
		if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": sc}, v.opts()...); r.Status != 403 && r.Status != 422 {
			t.Errorf("viewer minted %v: %d", sc, r.Status)
		}
	}
	// an admin cannot grant what a restricted creator cannot either: datasource allowlists narrow only
	e.s.db.Exec(`INSERT INTO roles(tenant_id,name,scopes,datasources) VALUES('acme','dsa','["read","query"]','["ds1"]') ON CONFLICT DO NOTHING`)
	e.mkUser(admin, "dsu", "dsa")
	u, _ := e.login("dsu", "a-long-password-dsu")
	for _, ds := range [][]string{{"ds2"}, {"*"}, {"ds1", "ds2"}} {
		if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "datasources": ds}, u.opts()...); r.Status != 403 {
			t.Errorf("datasource escalation %v: %d %s", ds, r.Status, r.Raw)
		}
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"ds1"}}, u.opts()...); r.Status != 201 {
		t.Errorf("legit: %d %s", r.Status, r.Raw)
	}
	// lifetime bound
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 90*86400 + 1}, u.opts()...); r.Status != 422 {
		t.Errorf("ttl over max: %d", r.Status)
	}
	if !strings.Contains(au.actions(), "token.create:denied") {
		t.Errorf("refusals are audited: %s", au.actions())
	}
	// unauthenticated
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}); r.Status != 401 {
		t.Errorf("anon: %d", r.Status)
	}
	if r := e.do("POST", "/v1/tokens/tk_x/rotate", nil); r.Status != 401 {
		t.Errorf("anon rotate: %d", r.Status)
	}
}

func TestTokenRateLimitAndCap(t *testing.T) {
	e, _, _ := tokenEnv(t, func(c *Config) { c.TokenRate = 3; c.TokenMaxActive = 4 })
	admin := e.adminSession()
	var last resp
	for i := 0; i < 3; i++ {
		last = e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...)
		if last.Status != 201 {
			t.Fatalf("%d: %d %s", i, last.Status, last.Raw)
		}
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 429 {
		t.Fatalf("rate limit: %d %s", r.Status, r.Raw)
	}
	// rotation counts against the same limit
	if r := e.do("POST", "/v1/tokens/"+last.JSON["id"].(string)+"/rotate", nil, admin.opts()...); r.Status != 429 {
		t.Fatalf("rotate not limited: %d", r.Status)
	}
	e.clk.Add(61 * time.Second)
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 201 {
		t.Fatalf("after window: %d", r.Status)
	}
	e.clk.Add(61 * time.Second)
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 409 {
		t.Fatalf("active cap: %d %s", r.Status, r.Raw)
	}
}

func TestTokensArePerTenant(t *testing.T) {
	e, _, _ := tokenEnv(t, nil)
	admin := e.adminSession()
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...)
	id, tok := r.JSON["id"].(string), r.JSON["token"].(string)
	if _, err := e.s.CreateUser(t.Context(), "globex", "gina", "gina-long-password", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	gina, _ := e.login("gina", "gina-long-password", withHost("globex.test"))
	if x := e.do("DELETE", "/v1/tokens/"+id, nil, append(gina.opts(), withHost("globex.test"))...); x.Status != 404 {
		t.Errorf("cross tenant revoke: %d", x.Status)
	}
	if g := e.do("GET", "/v1/tokens?all=true", nil, append(gina.opts(), withHost("globex.test"))...); len(g.JSON["items"].([]any)) != 0 {
		t.Errorf("cross tenant list: %s", g.Raw)
	}
	me := e.do("GET", "/v1/auth/me", nil, withBearer(tok))
	if me.JSON["tenant"] != "acme" {
		t.Errorf("token tenant: %v", me.JSON["tenant"])
	}
	// the token's tenant comes from the row, a Host header for another tenant does not change it
	me = e.do("GET", "/v1/auth/me", nil, withBearer(tok), withHost("globex.test"))
	if me.JSON["tenant"] != "acme" {
		t.Errorf("host header moved a token across tenants: %v", me.JSON["tenant"])
	}
}

// A scoped token works over MCP: it sees only tools its scopes allow, can list tokens (without secrets), and the
// secret-minting operations are not exposed as tools at all.
func TestTokenOverMCP(t *testing.T) {
	e, _, _ := tokenEnv(t, nil)
	admin := e.adminSession()
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...)
	tok := r.JSON["token"].(string)
	m := e.do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}, withBearer(tok))
	if m.Status != 200 {
		t.Fatalf("%d %s", m.Status, m.Raw)
	}
	body := string(m.Raw)
	if !strings.Contains(body, `"listTokens"`) {
		t.Errorf("listTokens tool missing: %s", body)
	}
	for _, no := range []string{`"createToken"`, `"rotateToken"`} {
		if strings.Contains(body, no) {
			t.Errorf("%s must not be an MCP tool", no)
		}
	}
	call := e.do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": "listTokens", "arguments": map[string]any{}}}, withBearer(tok))
	if call.Status != 200 || strings.Contains(string(call.Raw), tok) || !strings.Contains(string(call.Raw), r.JSON["id"].(string)) {
		t.Errorf("tools/call listTokens: %d %s", call.Status, call.Raw)
	}
	// a revoked token is rejected by /mcp too
	e.do("DELETE", "/v1/tokens/"+r.JSON["id"].(string), nil, admin.opts()...)
	if x := e.do("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}, withBearer(tok)); x.Status != 401 {
		t.Errorf("revoked token on /mcp: %d", x.Status)
	}
}

// R23-01: tokens of identity-provider users cannot outlive the provider's vouching. They are short lived, and stop
// working when the provider has not confirmed the owner within the window (deprovisioned upstream).
func TestExternalOwnerTokensFollowTheIdentityProvider(t *testing.T) {
	e, _, _ := tokenEnv(t, func(c *Config) { c.ExternalTokenTTL = 2 * time.Hour })
	ctx := t.Context()
	admin := e.adminSession()
	e.s.db.Exec(`INSERT INTO users(tenant_id,id,username,pw_hash,roles,groups,ext_issuer,ext_sub,created_at,ext_seen_at) VALUES('acme','u_ext','alice','','["editor"]','[]','https://idp.example','sub-1',?,?)`, e.clk.Now().Unix(), e.clk.Now().Unix())
	eff, err := e.s.effective(ctx, &User{Roles: []string{"editor"}})
	if err != nil {
		t.Fatal(err)
	}
	p := eff
	p.TenantID, p.UserID = "acme", "u_ext"

	// lifetime is capped for external owners (a local user may have 90 days)
	if _, err := e.s.CreateToken(ctx, p, []string{"read"}, nil, 24*time.Hour, "long"); err == nil {
		t.Fatal("external owner got a 24h token")
	}
	tk, err := e.s.CreateToken(ctx, p, []string{"read"}, nil, time.Hour, "short")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := e.s.authToken(ctx, tk.Token); !ok {
		t.Fatal("fresh external token rejected")
	}
	// the provider stops vouching for the owner: a token must die at the window, not at its own expiry
	tk2, err := e.s.CreateToken(ctx, p, []string{"read"}, nil, time.Hour, "second")
	if err != nil {
		t.Fatal(err)
	}
	e.clk.Add(2*time.Hour + time.Minute)                                                                // owner unseen for more than the window
	e.s.db.Exec(`UPDATE tokens SET expires_at=? WHERE id=?`, e.clk.Now().Add(time.Hour).Unix(), tk2.ID) // isolate the freshness guard from expiry
	if _, ok := e.s.authToken(ctx, tk2.Token); ok {
		t.Fatal("token of an owner the identity provider stopped vouching for still works")
	}
	// a new vouching (login or proxied request) revives it
	e.s.touchExternal(ctx, "acme", "u_ext")
	if _, ok := e.s.authToken(ctx, tk2.Token); !ok {
		t.Fatal("token not revived by a fresh confirmation")
	}
	// local users are unaffected by the window
	e.mkUser(admin, "loc", "editor")
	loc, _ := e.login("loc", "a-long-password-loc")
	lt := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 86400}, loc.opts()...)
	if lt.Status != 201 {
		t.Fatalf("local user: %d %s", lt.Status, lt.Raw)
	}
	e.clk.Add(10 * time.Hour)
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(lt.JSON["token"].(string))); g.Status != 200 {
		t.Fatalf("local token: %d", g.Status)
	}
}

// R23-02: a tenant can lower the token lifetime cap for itself, never raise it.
func TestTenantCanLowerTokenMaxTTL(t *testing.T) {
	var perTenant sync.Map
	perTenant.Store("acme", 2*time.Hour)
	e, _, _ := tokenEnv(t, func(c *Config) {
		c.TokenMaxTTLFor = func(ctx context.Context) time.Duration {
			if p, ok := tenantFrom(ctx); ok {
				if d, ok := perTenant.Load(p); ok {
					return d.(time.Duration)
				}
			}
			return 0
		}
	})
	admin := e.adminSession()
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 3 * 3600}, admin.opts()...); r.Status != 422 {
		t.Fatalf("over the tenant cap: %d %s", r.Status, r.Raw)
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 3600}, admin.opts()...); r.Status != 201 {
		t.Fatalf("within: %d %s", r.Status, r.Raw)
	}
	// a larger tenant value never raises the platform cap (90 days)
	perTenant.Store("acme", 1000*24*time.Hour)
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 7776000}, admin.opts()...); r.Status != 201 {
		t.Fatalf("platform cap: %d", r.Status)
	}
}

func tenantFrom(ctx context.Context) (string, bool) {
	p, ok := tenant.PrincipalFrom(ctx)
	return p.TenantID, ok
}

// X38.1: an expired token is a 401 at the HTTP surface on every kind of call (the matrix test against the real binary
// cannot wait for a minimum lifetime of 60 s, so the clock is moved here), and an expired token cannot be revived by use.
func TestExpiredTokenIsRefusedOverHTTP(t *testing.T) {
	e, _, _ := tokenEnv(t, nil)
	admin := e.adminSession()
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"admin"}, "ttlSeconds": 60, "label": "short"}, admin.opts()...)
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	tok := r.JSON["token"].(string)
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); g.Status != 200 {
		t.Fatalf("fresh token: %d %s", g.Status, g.Raw)
	}
	e.clk.Add(61 * time.Second)
	for _, c := range []struct{ method, path string }{{"GET", "/v1/config"}, {"GET", "/v1/auth/me"}, {"POST", "/v1/tokens"}, {"POST", "/mcp"}, {"DELETE", "/v1/flags/x"}} {
		g := e.do(c.method, c.path, map[string]any{}, withBearer(tok))
		if g.Status != 401 || g.code() != "unauthenticated" {
			t.Errorf("expired token %s %s: want 401 unauthenticated, got %d %s", c.method, c.path, g.Status, g.Raw)
		}
	}
}
