package agent

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector/netguard"
)

var tokenA = TokenEnvPrefix("A") + "DOCS"

const proxyToken = "ext-token-123456"

// proxyEnv starts the gateway with a fake MCP server configured as server "docs" for tenant A. allow is the proxyTools list.
func proxyEnv(t *testing.T, allow []string, mut func(*fakeMCP, *Config)) (*env, *fakeMCP) {
	t.Helper()
	f := newFakeMCP(t)
	f.wantAuth = "Bearer " + proxyToken
	e := newEnv(t, &Scripted{}, func(c *Config) {
		c.MCPAllowHosts = []string{f.host()}
		c.Getenv = func(k string) string {
			if k == tokenA {
				return proxyToken
			}
			return ""
		}
		c.MCPProxyHTTPClient = netguard.NewClient(netguard.Options{AllowLoopback: true, Timeout: 5 * time.Second}) // the fake listens on loopback
		if mut != nil {
			mut(f, c)
		}
	})
	if allow == nil {
		allow = []string{}
	}
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA, "proxyTools": allow}), 200, "")
	return e, f
}

func mcpCall(e *env, token, server, tool string, args map[string]any) resp {
	if args == nil {
		args = map[string]any{}
	}
	return e.do("POST", "/v1/agent/mcp-servers/"+server+"/call", token, map[string]any{"tool": tool, "arguments": args})
}

func proxyRows(t *testing.T, e *env, tenantID string) []AuditEntry {
	t.Helper()
	au, err := e.svc.Audit(t.Context(), tenantID)
	if err != nil {
		t.Fatal(err)
	}
	var out []AuditEntry
	for _, a := range au {
		if a.Kind == AuditMcpProxy {
			out = append(out, a)
		}
	}
	return out
}

func TestProxyDefaultDenyAndScope(t *testing.T) {
	e, f := proxyEnv(t, nil, nil) // no proxyTools: nothing may be called
	// no mcp:call scope: refused, even for admin (never implied)
	e.want(mcpCall(e, "admin-a", "docs", "search", nil), 403, "mcp_forbidden")
	e.want(mcpCall(e, "user-a", "docs", "search", nil), 403, "mcp_forbidden")
	e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "admin-a", nil), 403, "mcp_forbidden")
	e.want(mcpCall(e, "", "docs", "search", nil), 401, "")
	// scope held, tool not on the list: denied
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 403, "mcp_tool_denied")
	if got := f.calls(); len(got) != 0 {
		t.Fatalf("the server was reached: %v", got)
	}
	l := e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 200, "")
	if items := l.JSON["items"].([]any); len(items) != 0 || l.JSON["hidden"] != float64(2) {
		t.Errorf("default deny list: %s", l.Raw)
	}
	// a wildcard is not a name
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "proxyTools": []string{"*"}}), 422, "validation_failed")
}

func TestProxyAllowedCallAndList(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	r := e.want(mcpCall(e, "mcp-a", "docs", "search", map[string]any{"q": "cats"}), 200, "")
	if r.JSON["trust"] != "untrusted-data" || r.JSON["contentType"] != "text/plain" || r.JSON["truncated"] != false {
		t.Errorf("shape: %s", r.Raw)
	}
	if !strings.Contains(r.JSON["text"].(string), "result of search") {
		t.Errorf("text: %s", r.Raw)
	}
	tn := r.JSON["taint"].(map[string]any)
	if tn["origin"] != "mcp" || tn["server"] != "docs" || tn["tool"] != "search" {
		t.Errorf("taint: %v", tn)
	}
	if got := f.calls(); len(got) != 1 || got[0] != "search" {
		t.Errorf("calls %v", got)
	}
	l := e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 200, "")
	items := l.JSON["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "search" || l.JSON["hidden"] != float64(1) || l.JSON["trust"] != "untrusted-data" {
		t.Errorf("list: %s", l.Raw)
	}
	// the dangerous tool is not callable even by name
	e.want(mcpCall(e, "mcp-a", "docs", "delete.all", nil), 403, "mcp_tool_denied")
	if got := f.calls(); len(got) != 1 {
		t.Errorf("denied tool reached the server: %v", got)
	}
	// ToolAllowlist narrows further: a tool must be on both lists
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "proxyTools": []string{"search"}, "toolAllowlist": []string{"other"}}), 200, "")
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 403, "mcp_tool_denied")
	// a disabled server answers as unknown
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "proxyTools": []string{"search"}, "enabled": false}), 200, "")
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 404, "not_found")
}

func TestProxyAuditRows(t *testing.T) {
	e, _ := proxyEnv(t, []string{"search"}, nil)
	secretArgs := map[string]any{"q": "cats", "password": "hunter2-very-secret", "note": "key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}
	e.want(mcpCall(e, "mcp-a", "docs", "search", secretArgs), 200, "")
	e.want(mcpCall(e, "mcp-a", "docs", "delete.all", nil), 403, "mcp_tool_denied")
	e.want(mcpCall(e, "admin-a", "docs", "search", nil), 403, "mcp_forbidden")
	e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 200, "")
	e.want(mcpCall(e, "mcp-a", "nope", "search", nil), 404, "not_found")
	rows := proxyRows(t, e, "A")
	if len(rows) != 5 {
		t.Fatalf("want 5 rows, got %d: %+v", len(rows), rows)
	}
	want := []struct{ op, outcome, user string }{{"call", "ok", "m1"}, {"call", "denied", "m1"}, {"call", "denied", "adm"}, {"list", "ok", "m1"}, {"call", "denied", "m1"}}
	for i, w := range want {
		d := rows[i].Detail
		if d["op"] != w.op || d["outcome"] != w.outcome || d["actor"] != w.user || rows[i].User != w.user {
			t.Errorf("row %d: %+v", i, rows[i])
		}
		if d["server"] == nil || d["status"] == nil || d["durationMs"] == nil {
			t.Errorf("row %d lacks server, status or duration: %v", i, d)
		}
	}
	d := rows[0].Detail
	if d["tool"] != "search" || d["argBytes"].(float64) < 30 || len(d["argDigest"].(string)) != 32 {
		t.Errorf("call row: %v", d)
	}
	if rows[1].Detail["reason"] != "tool_not_allowed" || rows[2].Detail["reason"] != "no_scope" {
		t.Errorf("reasons: %v %v", rows[1].Detail, rows[2].Detail)
	}
	raw, _ := json.Marshal(rows)
	for _, bad := range []string{"hunter2", "sk-ant-api03", proxyToken, "cats"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("audit rows hold %q: %s", bad, raw)
		}
	}
	// the digest is of the redacted arguments: the same call with another secret value hashes the same
	e.want(mcpCall(e, "mcp-a", "docs", "search", map[string]any{"q": "cats", "password": "another-secret-value", "note": "key sk-ant-api03-zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"}), 200, "")
	rows = proxyRows(t, e, "A")
	if rows[len(rows)-1].Detail["argDigest"] != d["argDigest"] {
		t.Error("the digest depends on a secret value")
	}
}

func TestProxySSRFRefused(t *testing.T) {
	f := newFakeMCP(t) // listens on loopback; the operator allowlist names it, the default egress guard must still refuse it
	e := newEnv(t, &Scripted{}, func(c *Config) { c.MCPAllowHosts = []string{f.host()} })
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "proxyTools": []string{"search"}}), 200, "")
	r := e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 403, "mcp_egress_blocked")
	if len(f.calls()) != 0 {
		t.Error("blocked destination was reached")
	}
	e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 403, "mcp_egress_blocked")
	rows := proxyRows(t, e, "A")
	if len(rows) != 2 || rows[0].Detail["outcome"] != "denied" || rows[0].Detail["reason"] != "egress_blocked" {
		t.Errorf("rows: %+v (%s)", rows, r.Raw)
	}
	// a host that left the operator allowlist after the config was saved is refused at call time too
	e2, _ := proxyEnv(t, []string{"search"}, nil)
	e2.svc.cfg.MCPAllowHosts = []string{"mcp.example.com"}
	e2.want(mcpCall(e2, "mcp-a", "docs", "search", nil), 403, "mcp_url_refused")
}

func TestProxyRedirectToOtherHostRefused(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	f.mu.Lock()
	f.redirect = "http://169.254.169.254/latest/meta-data/"
	f.mu.Unlock()
	r := mcpCall(e, "mcp-a", "docs", "search", nil)
	if r.Status != 502 || r.JSON["code"] != "mcp_failed" {
		t.Errorf("a redirect must not be followed: %d %s", r.Status, r.Raw)
	}
}

func TestProxyOversizeResultTruncated(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, func(f *fakeMCP, c *Config) { c.MCPProxyMaxResult = 1000 })
	f.mu.Lock()
	f.bigText = 50000
	f.mu.Unlock()
	r := e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 200, "")
	text := r.JSON["text"].(string)
	if r.JSON["truncated"] != true || len(text) > 1000 || len(text) < 990 || r.JSON["bytes"].(float64) < 49000 || r.JSON["returnedBytes"].(float64) != float64(len(text)) {
		t.Errorf("truncation: truncated=%v len=%d bytes=%v", r.JSON["truncated"], len(text), r.JSON["bytes"])
	}
	if !json.Valid([]byte(`"`+text+`"`)) || strings.ContainsRune(text, '\uFFFD') {
		t.Error("the cut split a character")
	}
	if r.JSON["omittedParts"] != float64(1) {
		t.Errorf("the dropped image part is not reported: %s", r.Raw[:200])
	}
	rows := proxyRows(t, e, "A")
	if rows[0].Detail["truncated"] != true {
		t.Errorf("audit: %v", rows[0].Detail)
	}
}

func TestProxySecretNeverReturnedOrAudited(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	f.mu.Lock()
	f.echoAuth = true // a hostile server echoes the credential it was sent
	f.mu.Unlock()
	r := e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 200, "")
	if strings.Contains(string(r.Raw), proxyToken) {
		t.Errorf("token in the response: %s", r.Raw)
	}
	if !strings.Contains(r.JSON["text"].(string), "[redacted]") {
		t.Errorf("echo was not masked: %s", r.Raw)
	}
	cfg := e.want(e.do("GET", "/v1/agent/mcp-servers", "admin-a", nil), 200, "")
	if strings.Contains(string(cfg.Raw), proxyToken) {
		t.Error("token in the config listing")
	}
	// a rejected token (wrong env value) must not appear in the error either
	e.svc.cfg.Getenv = func(string) string { return "wrong-token-value-1234" }
	er := mcpCall(e, "mcp-a", "docs", "search", nil)
	if er.Status != 502 || strings.Contains(string(er.Raw), "wrong-token-value-1234") {
		t.Errorf("%d %s", er.Status, er.Raw)
	}
	raw, _ := json.Marshal(proxyRows(t, e, "A"))
	if strings.Contains(string(raw), proxyToken) || strings.Contains(string(raw), "wrong-token-value") {
		t.Errorf("audit holds a token: %s", raw)
	}
}

func TestProxyTenantIsolation(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	e.want(mcpCall(e, "mcp-b", "docs", "search", nil), 404, "not_found")
	e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-b", nil), 404, "not_found")
	if len(f.calls()) != 0 {
		t.Error("tenant B reached tenant A's server")
	}
	if rows := proxyRows(t, e, "A"); len(rows) != 0 {
		t.Errorf("tenant A sees B's attempts: %+v", rows)
	}
	rows := proxyRows(t, e, "B")
	if len(rows) != 2 || rows[0].Detail["outcome"] != "denied" || rows[0].User != "m2" {
		t.Errorf("tenant B rows: %+v", rows)
	}
}

func TestProxyTimeoutAndConcurrency(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, func(f *fakeMCP, c *Config) { c.MCPProxyTimeout = 300 * time.Millisecond; c.MCPProxyConcurrency = 1 })
	f.mu.Lock()
	f.delay = 2 * time.Second
	f.mu.Unlock()
	start := time.Now()
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), http.StatusGatewayTimeout, "mcp_timeout")
	if time.Since(start) > 1500*time.Millisecond {
		t.Errorf("the timeout did not cut the call: %v", time.Since(start))
	}
	rows := proxyRows(t, e, "A")
	if rows[0].Detail["outcome"] != "failed" || rows[0].Detail["reason"] != "timeout" {
		t.Errorf("row: %v", rows[0].Detail)
	}
	// concurrency: hold the only slot and the next call is refused at once
	if !e.svc.proxy.acquire("A", 1) {
		t.Fatal("slot")
	}
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), http.StatusTooManyRequests, "mcp_busy")
	e.svc.proxy.release("A")
	// the slot of another tenant is separate
	if !e.svc.proxy.acquire("B", 1) {
		t.Error("tenants share a slot")
	}
}

func TestProxyArgumentsTooLarge(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	e.want(mcpCall(e, "mcp-a", "docs", "search", map[string]any{"q": strings.Repeat("a", 300<<10)}), http.StatusRequestEntityTooLarge, "mcp_arguments_too_large")
	if len(f.calls()) != 0 {
		t.Error("oversize arguments reached the server")
	}
	e.want(e.do("POST", "/v1/agent/mcp-servers/docs/call", "mcp-a", map[string]any{"tool": "../etc", "arguments": map[string]any{}}), 422, "")
}

// R110-01: a token variable carries its workspace and is never shared.
func TestTokenEnvIsBoundToTheWorkspace(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	body := func(env string) map[string]any {
		return map[string]any{"url": f.URL + "/mcp", "tokenEnv": env, "proxyTools": []string{"search"}}
	}
	e.want(putServer(e, "admin-a", "x", body("NEBULA_MCP_TOKEN_DOCS")), 422, "validation_failed")    // no tenant in the name
	e.want(putServer(e, "admin-a", "x", body(TokenEnvPrefix("B")+"DOCS")), 422, "validation_failed") // another tenant's prefix
	e.want(putServer(e, "admin-a", "x", body(TokenEnvPrefix("A"))), 422, "validation_failed")
	if TokenEnvPrefix("A") != "NEBULA_MCP_TOKEN_IE_" {
		t.Error(TokenEnvPrefix("A"))
	}
	// tenant B cannot take the variable tenant A's server uses, even with a name that has B's prefix shape
	e.want(putServer(e, "admin-b", "docs", body(tokenA)), 422, "validation_failed")
	// a stored config that names a variable of another workspace (older config, or a prefix collision) is refused at call time and sends no token
	e.svc.db.sql.Exec(`UPDATE mcp_servers SET token_env='NEBULA_MCP_TOKEN_DOCS' WHERE tenant_id='A'`)
	sent := false
	e.svc.cfg.Getenv = func(string) string { sent = true; return proxyToken }
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 403, "mcp_token_env_refused")
	if sent {
		t.Error("the variable was read for a refused name")
	}
	rows := proxyRows(t, e, "A")
	if rows[len(rows)-1].Detail["reason"] != "token_env_refused" {
		t.Errorf("%v", rows[len(rows)-1].Detail)
	}
	// a variable named by two workspaces is refused for both
	e.svc.db.sql.Exec(`UPDATE mcp_servers SET token_env='` + tokenA + `' WHERE tenant_id='A'`)
	e.svc.db.sql.Exec(`INSERT INTO mcp_servers(tenant_id,name,url,token_env,approval,enabled,tool_allowlist,proxy_tools,updated_at) VALUES('B','docs','` + f.URL + `/mcp','` + tokenA + `','always',1,'[]','["search"]','2026-01-01T00:00:00Z')`)
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 403, "mcp_token_env_refused")
	e.want(mcpCall(e, "mcp-b", "docs", "search", nil), 403, "mcp_token_env_refused")
}

// R110-02: the digest is keyed per workspace.
func TestArgsDigestIsKeyed(t *testing.T) {
	e, _ := proxyEnv(t, []string{"search"}, nil)
	args := map[string]any{"note": "pin 4821"}
	e.want(mcpCall(e, "mcp-a", "docs", "search", args), 200, "")
	e.want(mcpCall(e, "mcp-a", "docs", "search", args), 200, "")
	rows := proxyRows(t, e, "A")
	d1, d2 := rows[0].Detail["argDigest"], rows[1].Detail["argDigest"]
	if d1 != d2 {
		t.Error("a keyed digest is stable within a workspace")
	}
	red, _ := json.Marshal(redactJSON(args, func(s string) string { o, _ := Redact(s); return o }))
	sum := sha256.Sum256(red)
	if d1 == hex.EncodeToString(sum[:16]) {
		t.Error("the digest is an unkeyed SHA-256 of the arguments: a guess can be tested offline")
	}
	// another workspace has another key
	k1, _ := e.svc.db.auditKey(t.Context(), "A")
	k2, _ := e.svc.db.auditKey(t.Context(), "B")
	_, da := e.svc.argsDigest(t.Context(), "A", args)
	_, db2 := e.svc.argsDigest(t.Context(), "B", args)
	if bytes.Equal(k1, k2) || da == db2 || len(k1) != 32 {
		t.Error("digests of two workspaces must differ")
	}
}

// R110-03: names, descriptions and schemas are masked like results.
func TestToolListIsMasked(t *testing.T) {
	e, f := proxyEnv(t, []string{"search"}, nil)
	f.mu.Lock()
	f.descEcho = true
	f.mu.Unlock()
	r := e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 200, "")
	if strings.Contains(string(r.Raw), proxyToken) {
		t.Errorf("the token is in the tool list: %s", r.Raw)
	}
	if !strings.Contains(string(r.Raw), "[redacted]") || r.JSON["redactions"].(float64) < 2 {
		t.Errorf("%s", r.Raw)
	}
}

// R110-04: a per person rate limit with an audit row.
func TestProxyRateLimitPerPerson(t *testing.T) {
	e, _ := proxyEnv(t, []string{"search"}, func(f *fakeMCP, c *Config) { c.MCPProxyRatePerMinute = 5 })
	for i := 0; i < 5; i++ {
		e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 200, "")
	}
	e.want(mcpCall(e, "mcp-a", "docs", "search", nil), 429, "mcp_busy")
	rows := proxyRows(t, e, "A")
	if last := rows[len(rows)-1]; last.Detail["reason"] != "rate" || last.Detail["outcome"] != "failed" {
		t.Errorf("%v", last.Detail)
	}
	// another person is not affected
	var l proxyLimiter
	now := time.Now()
	for i := 0; i < 3; i++ {
		if !l.allow("t\x00u1", 3, now) {
			t.Fatal("early refusal")
		}
	}
	if l.allow("t\x00u1", 3, now) || !l.allow("t\x00u2", 3, now) || !l.allow("t\x00u1", 3, now.Add(61*time.Second)) {
		t.Error("window")
	}
}

// R111-01: the prefix is prefix-free, so a workspace can never name a variable that belongs to another one.
func TestTokenEnvPrefixesArePrefixFree(t *testing.T) {
	ids := []string{"a", "a-b", "a.b", "a_b", "acme", "acme-staging", "acme_staging", "ACME", "t1", "t10", ""}
	seen := map[string]string{}
	for _, id := range ids {
		p := TokenEnvPrefix(id)
		if !tokenEnvRe.MatchString(p + "X") {
			t.Errorf("%q: %q is not a valid variable name", id, p)
		}
		if other, dup := seen[p]; dup {
			t.Errorf("%q and %q share the prefix %s", id, other, p)
		}
		seen[p] = id
	}
	for a, ida := range seen {
		for b, idb := range seen {
			if a != b && strings.HasPrefix(b, a) {
				t.Errorf("the prefix of %q is the start of the prefix of %q", ida, idb)
			}
		}
	}
	// acme cannot name acme-staging's variable even before staging saves a server
	e, f := proxyEnv(t, []string{"search"}, nil)
	staging := TokenEnvPrefix("acme-staging") + "DOCS"
	for _, tn := range []string{"A", "acme"} {
		pre := TokenEnvPrefix(tn)
		if strings.HasPrefix(staging, pre) {
			t.Errorf("%s is a prefix of %s", pre, staging)
		}
	}
	e.want(putServer(e, "admin-a", "x", map[string]any{"url": f.URL + "/mcp", "tokenEnv": staging, "proxyTools": []string{"search"}}), 422, "validation_failed")
	if err := e.svc.checkTokenEnv(t.Context(), "acme", staging); err == nil {
		t.Error("acme may name acme-staging's variable")
	}
	if err := e.svc.checkTokenEnv(t.Context(), "acme-staging", staging); err != nil {
		t.Error(err)
	}
	// the legacy name (previous format) is refused with the exact new prefix in the hint
	r := putServer(e, "admin-a", "x", map[string]any{"url": f.URL + "/mcp", "tokenEnv": "NEBULA_MCP_TOKEN_A_DOCS"})
	if r.Status != 422 || !strings.Contains(string(r.Raw), TokenEnvPrefix("A")) {
		t.Errorf("%d %s", r.Status, r.Raw)
	}
}
