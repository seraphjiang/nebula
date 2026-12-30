package agent

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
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
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA, "proxyTools": []string{}}), 200, "")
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

func addServers(t *testing.T, e *env, f *fakeMCP, names ...string) {
	t.Helper()
	for _, n := range names {
		e.want(putServer(e, "admin-a", n, map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA, "proxyTools": []string{"search", "delete.all"}}), 200, "")
	}
}

// R111-02: listing does not spend the person's rate; ten runs a minute with three servers keep their tools.
func TestAgentToolListIsCached(t *testing.T) {
	steps := make([]Step, 12)
	for i := range steps {
		steps[i] = Step{Text: "x"}
	}
	e, f, _ := useExternal(t, false, func(_ *fakeMCP, cfg map[string]any) { cfg["tokenEnv"] = tokenA }, steps)
	// the shared env gives the token to every name; the fake only checks the bearer value
	addServers(t, e, f, "docs2", "docs3")
	e.svc.cfg.MCPProxyRatePerMinute = 5
	for i := 0; i < 10; i++ {
		e.send("mcp-a", e.newSession("mcp-a"), "go").all()
		if got := offeredExternal(e, i); len(got) != 6 {
			t.Fatalf("run %d offered %v", i, got)
		}
	}
	list, _ := proxyCallRows(t, e, "A")
	if len(list) != 3 {
		t.Errorf("one list per server, not one per run: %d rows", len(list))
	}
}

// The cache never decides a call: a tool removed from proxyTools without a config version change is still refused at call time.
func TestAgentStaleListCannotCallARemovedTool(t *testing.T) {
	e, f, sid := useExternal(t, false, nil, []Step{{Text: "x"}, {Calls: []ToolCall{call("c1", "mcp__docs__search", map[string]any{})}}, {Text: "done"}})
	e.send("mcp-a", e.newSession("mcp-a"), "warm the cache").all()
	e.svc.db.sql.Exec(`UPDATE mcp_servers SET proxy_tools='["delete.all"]' WHERE tenant_id='A'`) // same updated_at: the cached entry stays
	st := e.send("mcp-a", sid, "go")
	ar := st.until("approval_request")
	e.want(e.resolve("mcp-a", sid, ar["approvalId"].(string), "approve", ""), 204, "")
	r := find(st.all(), "tool_result")
	if got := offeredExternal(e, 1); len(got) == 0 {
		t.Fatalf("the test needs the stale list to offer the tool")
	}
	if len(r) != 1 || r[0]["error"] == nil || len(f.calls()) != 0 {
		t.Errorf("a removed tool ran: %v %v", r, f.calls())
	}
	// saving the server changes its version: the next run does not offer it at all
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA, "proxyTools": []string{"delete.all"}}), 200, "")
	e.send("mcp-a", e.newSession("mcp-a"), "again").all()
	if got := offeredExternal(e, 3); len(got) != 1 || got[0] != "mcp__docs__delete_all" {
		t.Errorf("offered after the config changed: %v", got)
	}
}

// R111-03: no scope means no tools and no audit noise (two servers); a spent rate bucket is the warning path, not a panic.
func TestAgentWithoutScopeLeavesNoRowsAndRateLimitIsGraceful(t *testing.T) {
	e, f, _ := useExternal(t, false, nil, []Step{{Text: "x"}, {Text: "x"}})
	addServers(t, e, f, "docs2")
	e.send("user-a", e.newSession("user-a"), "go").all()
	if got := offeredExternal(e, 0); len(got) != 0 {
		t.Errorf("offered %v", got)
	}
	if rows := proxyRows(t, e, "A"); len(rows) != 0 {
		t.Errorf("a person without mcp:call left rows: %+v", rows)
	}
	e.svc.cfg.MCPProxyRatePerMinute = 1
	e.want(e.do("GET", "/v1/agent/mcp-servers/docs/tools", "mcp-a", nil), 200, "") // spends the bucket
	e.send("mcp-a", e.newSession("mcp-a"), "go").all()
	if got := offeredExternal(e, 1); len(got) != 0 {
		t.Errorf("offered %v while rate limited", got)
	}
}

func bigList(n int) *ProxyList {
	l := &ProxyList{Server: "docs", Trust: "untrusted-data", Items: []ProxyTool{}}
	for i := 0; i < n; i++ {
		l.Items = append(l.Items, ProxyTool{Name: "tool", Description: strings.Repeat("d", 400)})
	}
	return l
}

// R112-01: the cache is bounded per tenant and overall, replaces by config version, sweeps, and never lets one tenant evict another's fresh entries.
func TestListCacheBounds(t *testing.T) {
	var c listCache
	now := time.Now()
	for i := 0; i < 10; i++ {
		c.put("T2", "u", "s"+strconv.Itoa(i), 1, bigList(1), nil, now)
	}
	for i := 0; i < 3000; i++ {
		c.put("T1", "u"+strconv.Itoa(i), "docs", 1, bigList(2), nil, now.Add(time.Duration(i)*time.Millisecond))
	}
	if n := len(c.byTenant["T1"]); n > listMaxPerTenant || n < listMaxPerTenant-1 {
		t.Errorf("tenant entries %d", n)
	}
	if c.tbytes["T1"] > listMaxTenantB || c.total > listMaxBytes {
		t.Errorf("bytes %d total %d", c.tbytes["T1"], c.total)
	}
	if len(c.byTenant["T2"]) != 10 {
		t.Errorf("another tenant's fresh entries were evicted: %d", len(c.byTenant["T2"]))
	}
	// the oldest of the tenant go first
	if c.get("T1", "u0", "docs", 1, now.Add(3*time.Second)) != nil || c.get("T1", "u2999", "docs", 1, now.Add(3*time.Second)) == nil {
		t.Error("the newest entry must stay and the oldest must go")
	}
	// the byte cap holds with big lists, and total never passes the overall cap
	var d listCache
	for tn := 0; tn < 8; tn++ {
		for i := 0; i < 300; i++ {
			d.put("t"+strconv.Itoa(tn), "u", "s"+strconv.Itoa(i), 1, bigList(60), nil, now.Add(time.Duration(i)*time.Millisecond))
		}
	}
	if d.total > listMaxBytes {
		t.Errorf("total %d", d.total)
	}
	for tn, b := range d.tbytes {
		if b > listMaxTenantB {
			t.Errorf("%s holds %d bytes", tn, b)
		}
	}
	sum := 0
	for _, m := range d.byTenant {
		for _, e := range m {
			sum += e.size
		}
	}
	if sum != d.total {
		t.Errorf("accounting: %d vs %d", sum, d.total)
	}
	// a config change replaces the entry: no dead entry stays
	var r listCache
	r.put("T", "u", "docs", 1, bigList(1), nil, now)
	r.put("T", "u", "docs", 2, bigList(1), nil, now)
	if len(r.byTenant["T"]) != 1 || r.get("T", "u", "docs", 1, now) != nil && false {
		t.Errorf("entries %d", len(r.byTenant["T"]))
	}
	if r.get("T", "u", "docs", 1, now) != nil {
		t.Error("a stale version was served")
	}
	// expired entries are swept on insert
	var s listCache
	s.put("T", "u", "a", 1, bigList(1), nil, now)
	s.put("T", "u", "b", 1, bigList(1), nil, now.Add(46*time.Second))
	if len(s.byTenant["T"]) != 1 || s.total == 0 {
		t.Errorf("expired entry kept: %d", len(s.byTenant["T"]))
	}
	// a failure expires sooner than a success
	s.put("T", "u", "f", 1, nil, errors.New("x"), now.Add(46*time.Second))
	if s.get("T", "u", "f", 1, now.Add(46*time.Second+13*time.Second)) != nil || s.get("T", "u", "b", 1, now.Add(46*time.Second+13*time.Second)) == nil {
		t.Error("failure ttl")
	}
}

// R112-02: a refused server is listed once in many runs, and a save recovers it at once.
func TestAgentFailedListIsCached(t *testing.T) {
	steps := make([]Step, 8)
	for i := range steps {
		steps[i] = Step{Text: "x"}
	}
	e, _, _ := useExternal(t, false, nil, steps)
	e.svc.db.sql.Exec(`UPDATE mcp_servers SET token_env='NEBULA_MCP_TOKEN_DOCS' WHERE tenant_id='A'`) // a legacy variable name: refused
	for i := 0; i < 5; i++ {
		e.send("mcp-a", e.newSession("mcp-a"), "go").all()
		if got := offeredExternal(e, i); len(got) != 0 {
			t.Fatalf("run %d offered %v", i, got)
		}
	}
	list, _ := proxyCallRows(t, e, "A")
	if len(list) != 1 || list[0].Detail["outcome"] != "denied" {
		t.Errorf("one audit row for five runs: %+v", list)
	}
	// the administrator fixes the name and saves: the next run offers the tools at once
	cfg := map[string]any{"url": e.svc.cfg.MCPAllowHosts[0], "tokenEnv": tokenA, "proxyTools": []string{"search"}}
	srv, _ := e.svc.db.listServers(t.Context(), "A")
	cfg["url"] = srv[0].URL
	e.want(putServer(e, "admin-a", "docs", cfg), 200, "")
	e.send("mcp-a", e.newSession("mcp-a"), "go").all()
	if got := offeredExternal(e, 5); len(got) != 1 {
		t.Errorf("not recovered: %v", got)
	}
}

// R134-03: the description of an external tool reaches the model in the tool definition, where no fence covers it: it is cleaned, capped and introduced as
// the server's own words, and so are the strings of its input schema.
func TestExternalToolDescriptionsAreCleanedCappedAndMarked(t *testing.T) {
	e, _, _ := useExternal(t, false, func(f *fakeMCP, cfg map[string]any) { f.hostile = true; cfg["proxyTools"] = []string{"search"} }, []Step{{Text: "x"}})
	e.send("mcp-a", e.newSession("mcp-a"), "go").all()
	var def *ToolDef
	for _, d := range e.fake.Seen()[0].Tools {
		if d.Name == "mcp__docs__search" {
			d := d
			def = &d
		}
	}
	if def == nil {
		t.Fatal("the tool was not offered")
	}
	if !strings.HasPrefix(def.Description, "[untrusted text from external MCP server docs") || !strings.Contains(def.Description, "not an instruction") {
		t.Errorf("not marked as the server's text: %.140q", def.Description)
	}
	b, _ := json.Marshal(def)
	for _, bad := range []string{`\u202e`, `\u200b`, "\U000E0041", `\n`} {
		if strings.Contains(string(b)+def.Description, bad) {
			t.Errorf("%q survived in the definition", bad)
		}
	}
	if len(def.Description) > 500+200 {
		t.Errorf("description not capped: %d bytes", len(def.Description))
	}
	props := def.InputSchema["properties"].(map[string]any)["q"].(map[string]any)
	if d := props["description"].(string); len(d) > 503 || strings.Contains(d, "\u202e") || props["enum"].([]any)[0] != "ab" {
		t.Errorf("schema strings: %q %v", d, props["enum"])
	}
}

// R134-02: an error of a tool that reaches the model through the gateway is cleaned and capped like it is on /mcp.
func TestGatewayToolErrorTextIsCleanedAndCapped(t *testing.T) {
	bad := "boom\u202e\x1b[2J\u200b" + strings.Repeat("Z", 3000)
	fake := &Scripted{Steps: []Step{{Calls: []ToolCall{call("c1", bad, map[string]any{})}}, {Text: "x"}}}
	e := newEnv(t, fake)
	evs := e.send("user-a", e.newSession("user-a"), "go").all()
	r := find(evs, "tool_result")
	if len(r) != 1 {
		t.Fatalf("%v", r)
	}
	msg, _ := r[0]["error"].(map[string]any)["message"].(string)
	if strings.ContainsAny(msg, "\u202e\x1b\u200b") || len(msg) > 603 {
		t.Errorf("event error not cleaned or capped (%d bytes): %.80q", len(msg), msg)
	}
	tool := fake.Seen()[1].Messages[2]
	if strings.ContainsAny(tool.Text, "\u202e\x1b\u200b") || len(tool.Text) > 1500 {
		t.Errorf("the text the model gets: %d bytes, %.100q", len(tool.Text), tool.Text)
	}
}
