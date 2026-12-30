package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
)

// R146-02: provider key set and delete, MCP server put and delete and the resolution of an approval fail closed. When the platform audit log
// refuses the row the answer is 503 audit_unavailable and nothing changed; with the log back the same call works.
func TestAgentAdminWritesFailClosedWhenTheAuditLogRefuses(t *testing.T) {
	var down atomic.Bool
	secrets := &memSecrets{}
	f := newFakeMCP(t)
	fake := &Scripted{Steps: []Step{{Calls: []ToolCall{installCall("c1")}, Usage: u(1, 1)}, {Text: "Installed.", Usage: u(1, 1)}}}
	e := newEnv(t, fake, func(c *Config) {
		c.MCPAllowHosts = []string{f.host()}
		c.KeyStore = func() SecretStore { return secrets }
		c.AuditMirror = func(context.Context, string, string, string, string, map[string]any) error {
			if down.Load() {
				return errors.New("audit log down")
			}
			return nil
		}
	})
	const key = "sk-ant-fail-closed-0000000"
	stored := func() bool { v, _ := secrets.Get(tenantCtx("A", "adm"), DefaultKeySecret); return v["apiKey"] == key }

	down.Store(true)
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-a", map[string]any{"apiKey": key}), 503, "audit_unavailable")
	if stored() {
		t.Fatal("the key was stored although its row could not be written")
	}
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA}), 503, "audit_unavailable")
	if l := e.want(e.do("GET", "/v1/agent/mcp-servers", "admin-a", nil), 200, ""); len(l.JSON["items"].([]any)) != 0 {
		t.Fatal("the MCP server was stored although its row could not be written")
	}
	// the approval: ask while the log works, refuse the decision while it is down
	down.Store(false)
	sid := e.newSession("admin-a")
	st := e.send("admin-a", sid, "install it")
	ar := st.until("approval_request")
	aid := ar["approvalId"].(string)
	down.Store(true)
	e.want(e.resolve("admin-a", sid, aid, "approve", ""), 503, "audit_unavailable")
	d := e.want(e.do("GET", "/v1/agent/sessions/"+sid, "admin-a", nil), 200, "")
	if p := d.JSON["pendingApprovals"].([]any); len(p) != 1 {
		t.Fatalf("the approval was resolved without a row: %s", d.Raw)
	}
	if ids := e.extensionIDs("admin-a"); len(ids) != 0 {
		t.Fatalf("the tool ran without a recorded decision: %v", ids)
	}
	down.Store(false)
	e.want(e.resolve("admin-a", sid, aid, "approve", ""), 204, "")
	st.all()

	// with the log back the writes work, and delete fails closed the same way
	e.want(e.do("PUT", "/v1/agent/provider/key", "admin-a", map[string]any{"apiKey": key}), 200, "")
	e.want(putServer(e, "admin-a", "docs", map[string]any{"url": f.URL + "/mcp", "tokenEnv": tokenA}), 200, "")
	if !stored() {
		t.Fatal("the key was not stored")
	}
	down.Store(true)
	e.want(e.do("DELETE", "/v1/agent/provider/key", "admin-a", nil), 503, "audit_unavailable")
	if !stored() {
		t.Fatal("the key was deleted although its row could not be written")
	}
	e.want(e.do("DELETE", "/v1/agent/mcp-servers/docs", "admin-a", nil), 503, "audit_unavailable")
	if l := e.want(e.do("GET", "/v1/agent/mcp-servers", "admin-a", nil), 200, ""); len(l.JSON["items"].([]any)) != 1 {
		t.Fatal("the MCP server was deleted although its row could not be written")
	}
	down.Store(false)
	e.want(e.do("DELETE", "/v1/agent/provider/key", "admin-a", nil), 204, "")
	e.want(e.do("DELETE", "/v1/agent/mcp-servers/docs", "admin-a", nil), 204, "")
	if stored() {
		t.Fatal("the key remains after a delete")
	}
}

// R146-02: a mirror row that cannot be written for a kind that does not gate a change is logged, never silent.
func TestLostMirrorRowIsLogged(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	s, err := New("", Config{Log: log, AuditMirror: func(context.Context, string, string, string, string, map[string]any) error { return errors.New("down") }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.db.audit(context.Background(), s.cfg.Now(), "t", "u", "ses_1", "approval_requested", map[string]any{"tool": "x"})
	if out := buf.String(); !strings.Contains(out, "agent audit row lost") || !strings.Contains(out, "approval_requested") {
		t.Fatalf("no log line for the lost row: %q", out)
	}
}
