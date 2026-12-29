package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// M6.2b: the agent reaches external MCP servers only through the permissioned proxy.

func offeredExternal(e *env, i int) []string {
	var names []string
	for _, d := range e.fake.Seen()[i].Tools {
		if strings.HasPrefix(d.Name, "mcp__") {
			names = append(names, d.Name)
		}
	}
	return names
}

func proxyCallRows(t *testing.T, e *env, tenantID string) (list, calls []AuditEntry) {
	for _, r := range proxyRows(t, e, tenantID) {
		if r.Detail["op"] == "call" {
			calls = append(calls, r)
		} else {
			list = append(list, r)
		}
	}
	return
}

func TestAgentOffersOnlyProxyToolsAndNeverCallsTheRest(t *testing.T) {
	e, f, _ := useExternal(t, false, func(_ *fakeMCP, cfg map[string]any) { cfg["proxyTools"] = []string{"search"} },
		[]Step{{Calls: []ToolCall{call("c1", "mcp__docs__delete_all", map[string]any{})}}, {Text: "x"}})
	st := e.send("mcp-a", e.newSession("mcp-a"), "go")
	evs := st.all()
	if got := offeredExternal(e, 0); len(got) != 1 || got[0] != "mcp__docs__search" {
		t.Errorf("offered %v", got)
	}
	if r := find(evs, "tool_result"); len(r) != 1 || r[0]["error"] == nil {
		t.Errorf("a tool that was not offered must be an error: %v", r)
	}
	if len(find(evs, "approval_request")) != 0 || len(f.calls()) != 0 {
		t.Errorf("no approval and no call for a tool that is not allowed: calls=%v", f.calls())
	}
	if _, calls := proxyCallRows(t, e, "A"); len(calls) != 0 {
		t.Errorf("call rows: %+v", calls)
	}
}

func TestAgentDefaultDenyWithoutProxyToolsAndWithoutScope(t *testing.T) {
	// an upgraded server with no proxyTools offers the agent nothing
	e, f, _ := useExternal(t, false, func(_ *fakeMCP, cfg map[string]any) { cfg["proxyTools"] = []string{} },
		[]Step{{Calls: []ToolCall{call("c1", "mcp__docs__search", map[string]any{})}}, {Text: "x"}})
	evs := e.send("mcp-a", e.newSession("mcp-a"), "go").all()
	if got := offeredExternal(e, 0); len(got) != 0 {
		t.Errorf("offered %v", got)
	}
	if r := find(evs, "tool_result"); len(r) != 1 || r[0]["error"] == nil || len(f.calls()) != 0 {
		t.Errorf("%v %v", r, f.calls())
	}
	// a person who holds agent but not mcp:call cannot cause a call, even with a full proxyTools list
	e2, f2, _ := useExternal(t, false, nil, []Step{{Calls: []ToolCall{call("c1", "mcp__docs__search", map[string]any{})}}, {Text: "x"}})
	evs = e2.send("user-a", e2.newSession("user-a"), "go").all()
	if got := offeredExternal(e2, 0); len(got) != 0 {
		t.Errorf("offered without mcp:call: %v", got)
	}
	if r := find(evs, "tool_result"); len(r) != 1 || r[0]["error"] == nil || len(f2.calls()) != 0 || len(find(evs, "approval_request")) != 0 {
		t.Errorf("%v %v", r, f2.calls())
	}
	// the admin role does not carry mcp:call either
	e2.send("auto-a", e2.newSession("auto-a"), "go").all()
	if got := offeredExternal(e2, 1); len(got) != 0 || len(f2.calls()) != 0 {
		t.Errorf("admin was offered %v", got)
	}
}

func TestAgentCallAsksApprovalFirstThenProxyAuditsAndTaints(t *testing.T) {
	e, f, sid := useExternal(t, false, nil, []Step{{Calls: []ToolCall{call("c1", "mcp__docs__search", map[string]any{"q": "x", "password": "hunter2-very-secret"})}}, {Text: "done"}})
	e.svc.cfg.MCPProxyMaxResult = 20
	st := e.send("mcp-a", sid, "go")
	ar := st.until("approval_request")
	if _, calls := proxyCallRows(t, e, "A"); len(calls) != 0 || len(f.calls()) != 0 {
		t.Fatalf("a call happened before approval: rows=%+v calls=%v", calls, f.calls())
	}
	list, _ := proxyCallRows(t, e, "A")
	if len(list) != 1 || list[0].Detail["outcome"] != "ok" || list[0].User != "m1" {
		t.Errorf("the tool listing must be audited as the person: %+v", list)
	}
	e.want(e.resolve("mcp-a", sid, ar["approvalId"].(string), "approve", ""), 204, "")
	evs := st.all()
	r := find(evs, "tool_result")
	if len(r) != 1 || r[0]["error"] != nil {
		t.Fatalf("%v", r)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(jsonText(r[0]["output"])), &out); err != nil {
		t.Fatal(err)
	}
	if out["trust"] != "untrusted-data" || out["truncated"] != true || out["taint"] == nil {
		t.Errorf("the agent must get the taint and the truncation flag: %v", out)
	}
	_, calls := proxyCallRows(t, e, "A")
	if len(calls) != 1 || calls[0].Detail["outcome"] != "ok" || calls[0].Detail["tool"] != "search" || calls[0].User != "m1" || calls[0].Detail["truncated"] != true {
		t.Fatalf("call rows: %+v", calls)
	}
	raw, _ := json.Marshal(calls)
	if strings.Contains(string(raw), "hunter2") || strings.Contains(string(raw), proxyToken) {
		t.Errorf("audit: %s", raw)
	}
	m := e.fake.Seen()[1].Messages
	if tm := m[len(m)-1]; !strings.Contains(tm.Text, `trust="untrusted-data"`) {
		t.Errorf("the model message is not fenced: %q", tm.Text)
	}
}

func TestAgentRefusalAtCallTimeIsAPlainError(t *testing.T) {
	e, f, sid := useExternal(t, false, nil, []Step{{Calls: []ToolCall{call("c1", "mcp__docs__search", map[string]any{})}}, {Text: "done"}})
	st := e.send("mcp-a", sid, "go")
	ar := st.until("approval_request")
	// while the person decides, the administrator takes the tool off the list
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": "NEBULA_MCP_TOKEN_A_DOCS", "proxyTools": []string{}}), 200, "")
	e.want(e.resolve("mcp-a", sid, ar["approvalId"].(string), "approve", ""), 204, "")
	r := find(st.all(), "tool_result")
	if len(r) != 1 || r[0]["error"] == nil || len(f.calls()) != 0 {
		t.Fatalf("%v %v", r, f.calls())
	}
	raw, _ := json.Marshal(r[0]["error"])
	for _, leak := range []string{f.host(), "127.0.0.1", "NEBULA_MCP_TOKEN", proxyToken} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the refusal leaks %q: %s", leak, raw)
		}
	}
	if !strings.Contains(string(raw), "external_tool_not_allowed") {
		t.Errorf("%s", raw)
	}
	_, calls := proxyCallRows(t, e, "A")
	if len(calls) != 1 || calls[0].Detail["outcome"] != "denied" {
		t.Errorf("the refusal must be an audit row: %+v", calls)
	}
}

func TestAgentExternalToolsFollowTheEgressGuard(t *testing.T) {
	f := newFakeMCP(t) // on loopback; no test client is injected, so the default guard applies
	e := newEnv(t, &Scripted{Steps: []Step{{Text: "x"}}}, func(c *Config) { c.MCPAllowHosts = []string{f.host()} })
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "proxyTools": []string{"search"}}), 200, "")
	e.send("mcp-a", e.newSession("mcp-a"), "go").all()
	if got := offeredExternal(e, 0); len(got) != 0 || len(f.calls()) != 0 {
		t.Errorf("offered %v calls %v", got, f.calls())
	}
	list, _ := proxyCallRows(t, e, "A")
	if len(list) != 1 || list[0].Detail["reason"] != "egress_blocked" {
		t.Errorf("rows: %+v", list)
	}
}
