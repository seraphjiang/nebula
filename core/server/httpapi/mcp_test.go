package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// mcp posts a JSON-RPC request and returns the decoded envelope.
func (e *env) mcp(token string, id any, method string, params any) resp {
	e.t.Helper()
	body := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		body["id"] = id
	}
	if params != nil {
		body["params"] = params
	}
	return e.do("POST", "/mcp", token, body)
}

func result(t *testing.T, r resp) map[string]any {
	t.Helper()
	if r.Status != 200 || r.JSON["error"] != nil {
		t.Fatalf("rpc failed: %d %s", r.Status, r.Raw)
	}
	return r.JSON["result"].(map[string]any)
}

func toolNames(t *testing.T, r resp) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, x := range result(t, r)["tools"].([]any) {
		m := x.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}

func TestMCPRequiresAuth(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.mcp("", 1, "initialize", nil), 401, "unauthenticated")
	e.want(e.mcp("nope", 1, "tools/list", nil), 401, "unauthenticated")
}

func TestMCPInitialize(t *testing.T) {
	e := newEnv(t, "")
	r := result(t, e.mcp("user-a", 1, "initialize", map[string]any{"protocolVersion": "2025-03-26"}))
	if r["protocolVersion"] != "2025-03-26" || r["serverInfo"].(map[string]any)["name"] != "nebula" {
		t.Errorf("%v", r)
	}
	if r := result(t, e.mcp("user-a", 2, "initialize", map[string]any{"protocolVersion": "1999-01-01"})); r["protocolVersion"] != "2025-06-18" {
		t.Errorf("unknown version should fall back to latest: %v", r["protocolVersion"])
	}
	if n := e.do("POST", "/mcp", "user-a", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); n.Status != 202 {
		t.Errorf("notification status %d", n.Status)
	}
	if b := e.do("POST", "/mcp", "user-a", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`); b.JSON["error"] == nil {
		t.Error("batch accepted")
	}
	if u := e.mcp("user-a", 3, "no/such", nil); u.JSON["error"].(map[string]any)["code"].(float64) != -32601 {
		t.Errorf("%s", u.Raw)
	}
}

func TestMCPToolsAreGeneratedFromTheSpec(t *testing.T) {
	e := newEnv(t, "")
	admin := toolNames(t, e.mcp("admin-a", 1, "tools/list", nil))
	want := 0
	for _, op := range e.srv.spec.Ops {
		if op.MCP != nil && op.Scope != "run" { // admin never implies run (R55-02): a token needs it explicitly
			want++
			if _, ok := admin[op.ID]; !ok {
				t.Errorf("admin is missing tool %s", op.ID)
			}
		}
	}
	if len(admin) != want || want < 10 {
		t.Errorf("admin sees %d tools, spec defines %d", len(admin), want)
	}
	// a read-only token only sees tools it could run
	ro := toolNames(t, e.mcp("ro-a", 1, "tools/list", nil))
	for name, def := range ro {
		if scope := def["_meta"].(map[string]any)["nebula/scope"]; scope != "read" {
			t.Errorf("read-only token sees %s (scope %v)", name, scope)
		}
	}
	if _, ok := ro["installExtension"]; ok {
		t.Error("read-only token sees installExtension")
	}
	// schema quality: description, required, no header params
	inst := admin["installExtension"]
	if !strings.Contains(inst["description"].(string), "approval") {
		t.Errorf("description does not mention approval: %v", inst["description"])
	}
	sch := inst["inputSchema"].(map[string]any)
	if _, leaked := sch["properties"].(map[string]any)["Idempotency-Key"]; leaked || sch["type"] != "object" {
		t.Errorf("bad input schema %v", sch)
	}
	ann := admin["uninstallExtension"]["annotations"].(map[string]any)
	if ann["destructiveHint"] != true || ann["readOnlyHint"] != false {
		t.Errorf("annotations %v", ann)
	}
	if admin["listExtensions"]["annotations"].(map[string]any)["readOnlyHint"] != true {
		t.Error("listExtensions should be read-only")
	}
}

func TestMCPCallMatchesREST(t *testing.T) {
	e := newEnv(t, "")
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	rest := e.do("GET", "/v1/extensions", "admin-a", nil)
	res := result(t, e.mcp("admin-a", 1, "tools/call", map[string]any{"name": "listExtensions", "arguments": map[string]any{}}))
	if res["isError"] == true {
		t.Fatalf("%v", res)
	}
	a, _ := json.Marshal(res["structuredContent"])
	var x, y any
	_ = json.Unmarshal(a, &x)
	_ = json.Unmarshal(rest.Raw, &y)
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	if string(xa) != string(ya) {
		t.Errorf("MCP and REST disagree:\nmcp:  %s\nrest: %s", xa, ya)
	}
	// path parameter and error parity
	got := result(t, e.mcp("admin-a", 2, "tools/call", map[string]any{"name": "getExtension", "arguments": map[string]any{"id": "t.plain"}}))
	if got["structuredContent"].(map[string]any)["id"] != "t.plain" {
		t.Errorf("%v", got)
	}
	nf := result(t, e.mcp("admin-a", 3, "tools/call", map[string]any{"name": "getExtension", "arguments": map[string]any{"id": "no.such"}}))
	if nf["isError"] != true || nf["structuredContent"].(map[string]any)["code"] != "not_found" {
		t.Errorf("%v", nf)
	}
	// validation parity
	bad := result(t, e.mcp("admin-a", 4, "tools/call", map[string]any{"name": "listExtensions", "arguments": map[string]any{"limit": 0}}))
	if bad["isError"] != true || bad["structuredContent"].(map[string]any)["code"] != "validation_failed" {
		t.Errorf("%v", bad)
	}
}

func TestMCPWritesNeedApproval(t *testing.T) {
	e := newEnv(t, "")
	args := map[string]any{"name": "installExtension", "arguments": map[string]any{"id": "t.plain"}}
	r := result(t, e.mcp("admin-a", 1, "tools/call", args))
	if r["isError"] != true || r["structuredContent"].(map[string]any)["code"] != "approval_required" {
		t.Fatalf("admin without approve:auto was allowed to write: %v", r)
	}
	if l := e.do("GET", "/v1/extensions", "admin-a", nil); len(l.JSON["items"].([]any)) != 0 {
		t.Fatal("write happened despite approval gate")
	}
	// dry run is still gated: the gate is per tool, not per call
	args["arguments"].(map[string]any)["dryRun"] = true
	if r := result(t, e.mcp("admin-a", 2, "tools/call", args)); r["isError"] != true {
		t.Error("dry run bypassed the gate")
	}
	delete(args["arguments"].(map[string]any), "dryRun")
	if r := result(t, e.mcp("auto-a", 3, "tools/call", args)); r["isError"] == true {
		t.Fatalf("service token with approve:auto was refused: %v", r)
	}
	if g := e.do("GET", "/v1/extensions/t.plain", "admin-a", nil); g.Status != 200 {
		t.Error("approved write did not happen")
	}
}

func TestMCPCannotEscapeScopes(t *testing.T) {
	e := newEnv(t, "")
	// a read token cannot call a tool it cannot list, and learns nothing about it
	r := e.mcp("ro-a", 1, "tools/call", map[string]any{"name": "installExtension", "arguments": map[string]any{"id": "t.plain"}})
	if r.JSON["error"] == nil || r.JSON["error"].(map[string]any)["code"].(float64) != -32602 {
		t.Errorf("%s", r.Raw)
	}
	// non-MCP operations are not tools
	r = e.mcp("admin-a", 2, "tools/call", map[string]any{"name": "getBoot"})
	if r.JSON["error"] == nil {
		t.Errorf("getBoot should not be a tool: %s", r.Raw)
	}
	// the principal's tenant is used, arguments cannot override it
	e.want(e.do("POST", "/v1/extensions", "admin-a", map[string]any{"id": "t.plain"}), 201, "")
	res := result(t, e.mcp("admin-b", 3, "tools/call", map[string]any{"name": "listExtensions", "arguments": map[string]any{"tenant": "A"}}))
	if res["isError"] != true { // unknown argument -> rejected, never used
		items := res["structuredContent"].(map[string]any)["items"].([]any)
		if len(items) != 0 {
			t.Error("tenant B saw tenant A through MCP")
		}
	}
}

// R179-05: putExtSettings has the scope read (a signed-in viewer may change their own settings) but a token or grant needs write for it, so the
// tool is offered, and callable, only to a credential that holds write.
func TestAToolThatNeedsMoreThanItsScopeIsOfferedOnlyToWhoCanUseIt(t *testing.T) {
	e := newEnv(t, "")
	if _, ok := toolNames(t, e.mcp("ro-a", 1, "tools/list", nil))["putExtSettings"]; ok {
		t.Error("a read only token is offered putExtSettings")
	}
	for _, tok := range []string{"rw-a", "admin-a"} {
		if _, ok := toolNames(t, e.mcp(tok, 1, "tools/list", nil))["putExtSettings"]; !ok {
			t.Errorf("%s is not offered putExtSettings", tok)
		}
	}
	r := e.mcp("ro-a", 2, "tools/call", map[string]any{"name": "putExtSettings", "arguments": map[string]any{"id": "t.plain", "values": map[string]any{"a": 1}}})
	if r.JSON["error"] == nil || r.JSON["error"].(map[string]any)["code"].(float64) != -32602 {
		t.Errorf("a read only token called it: %s", r.Raw)
	}
	// the agent tool set (ToolHost) follows the same rule, for a viewer and for a writer
	has := func(p tenant.Principal) bool {
		for _, ti := range e.srv.ListTools(p) {
			if ti.Name == "putExtSettings" {
				return true
			}
		}
		return false
	}
	ro := tenant.Principal{TenantID: "A", UserID: "ro", Scopes: []string{"read"}}
	rw := tenant.Principal{TenantID: "A", UserID: "rw", Scopes: []string{"read", "write"}}
	if has(ro) || !has(rw) {
		t.Errorf("agent tools: read only %v, writer %v", has(ro), has(rw))
	}
	_, err := e.srv.CallTool(tenant.WithPrincipal(context.Background(), ro), "putExtSettings", map[string]any{"id": "t.plain", "values": map[string]any{"a": 1}}, true)
	if err == nil || !strings.Contains(err.Error(), "write") {
		t.Errorf("a viewer's agent called it: %v", err)
	}
	// R180-05: the person's own signed-in session is offered it (the handler lets a session write what is theirs); a read only token or OAuth grant is not
	sess := tenant.Principal{TenantID: "A", UserID: "ro", Scopes: []string{"read"}, AuthMethod: tenant.AuthSession}
	tok := tenant.Principal{TenantID: "A", UserID: "ro", Scopes: []string{"read"}, AuthMethod: tenant.AuthToken}
	if !has(sess) || has(tok) {
		t.Errorf("agent tools: a viewer's session %v, a read only token %v", has(sess), has(tok))
	}
	if _, err := e.srv.CallTool(tenant.WithPrincipal(context.Background(), sess), "putExtSettings", map[string]any{"id": "t.plain", "values": map[string]any{"a": 1}}, true); err != nil && strings.Contains(err.Error(), "insufficient_scope") {
		t.Errorf("a viewer's own session is refused for its scope: %v", err)
	}
	// a tool without minScope is still decided by its scope alone
	found := false
	for _, ti := range e.srv.ListTools(ro) {
		found = found || ti.Name == "listExtensions"
	}
	if !found {
		t.Error("a read tool vanished for a read only credential")
	}
}
