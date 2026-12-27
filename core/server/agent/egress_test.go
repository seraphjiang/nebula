package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Canaries are built at run time so no credential shaped literal sits in the repository.
func canaries() map[string]string {
	return map[string]string{
		"bearer": "Bearer " + strings.Repeat("a1B2", 8),
		"sk":     "sk-" + strings.Repeat("Zy9x", 6),
		"aws":    "AKIA" + strings.Repeat("Q7", 8),
		"gh":     "ghp_" + strings.Repeat("k3Lm", 6),
		"jwt":    "eyJ" + strings.Repeat("hbGc", 4) + "." + strings.Repeat("cGF5", 4) + ".sig" + strings.Repeat("x", 6),
		"pem":    "-----BEGIN RSA PRIVATE KEY-----\nMIIBOgIBAAJBAK" + strings.Repeat("Ab", 20) + "\n-----END RSA PRIVATE KEY-----",
		"kv":     `password=` + strings.Repeat("hunter", 3),
		"url":    "postgres://app:" + strings.Repeat("pw", 6) + "@db.example.test/x",
	}
}

func TestRedactRemovesCredentialShapes(t *testing.T) {
	for name, c := range canaries() {
		out, n := Redact("before " + c + " after")
		if n == 0 || strings.Contains(out, strings.Repeat("a1B2", 4)) || strings.Contains(out, "MIIBOg") || strings.Contains(out, strings.Repeat("Zy9x", 3)) ||
			strings.Contains(out, strings.Repeat("hunter", 2)) || strings.Contains(out, strings.Repeat("pw", 4)) || strings.Contains(out, "AKIAQ7") || strings.Contains(out, "ghp_k3") || strings.Contains(out, "hbGc") {
			t.Errorf("%s not redacted: %q (n=%d)", name, out, n)
		}
		if !strings.HasPrefix(out, "before ") || !strings.HasSuffix(out, " after") {
			t.Errorf("%s: surrounding text damaged: %q", name, out)
		}
		again, n2 := Redact(out)
		if again != out || n2 != 0 {
			t.Errorf("%s: redaction is not idempotent: %q (%d)", name, again, n2)
		}
	}
	if out, n := Redact("CPU is at 93 percent on host web-1"); n != 0 || out != "CPU is at 93 percent on host web-1" {
		t.Errorf("ordinary text changed: %q", out)
	}
}

func TestPrepareEgressRedactsEveryFieldAndHashesFinalPayload(t *testing.T) {
	c := canaries()
	in := ChatRequest{System: "ctx " + c["sk"], Messages: []Msg{
		{Role: RoleUser, Text: "use " + c["bearer"]},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "1", Name: "q", Input: json.RawMessage(`{"auth":"` + c["gh"] + `"}`)}}},
		{Role: RoleTool, Text: c["jwt"] + " " + c["url"]},
	}}
	out, info := prepareEgress(in)
	raw, _ := json.Marshal(out)
	for name, v := range c {
		if strings.Contains(string(raw), v) {
			t.Errorf("%s survived in the outbound payload", name)
		}
	}
	if !strings.Contains(in.System, c["sk"]) || !strings.Contains(in.Messages[0].Text, c["bearer"]) {
		t.Error("the stored request was modified; only the outbound copy may change")
	}
	if len(info.Hash) != 64 || info.Bytes != len(raw) || info.Redactions < 5 {
		t.Errorf("egress info %+v bytes %d", info, len(raw))
	}
	_, again := prepareEgress(in)
	if again.Hash != info.Hash {
		t.Error("the payload hash is not deterministic")
	}
}

func TestModelCallLeavesRedactedPayloadAndAuditRowWithoutText(t *testing.T) {
	c := canaries()
	fake := &Scripted{Steps: []Step{{Text: "ok", Usage: u(1, 1)}}}
	e := newEnv(t, fake, func(cf *Config) { cf.SendPageContext = func(context.Context) bool { return true } })
	r := e.want(e.do("POST", "/v1/agent/sessions", "user-a", map[string]any{"context": map[string]any{"view": "dashboard", "note": c["kv"]}}), 201, "")
	sid := r.JSON["id"].(string)
	e.send("user-a", sid, "my key is "+c["sk"]+" please help").all()
	seen := fake.Seen()
	if len(seen) != 1 {
		t.Fatalf("calls %d", len(seen))
	}
	raw, _ := json.Marshal(seen[0])
	for name, v := range c {
		if strings.Contains(string(raw), v) {
			t.Errorf("%s reached the provider", name)
		}
	}
	au, _ := e.svc.Audit(context.Background(), "A")
	var row *AuditEntry
	for i := range au {
		if au[i].Kind == "model_egress" {
			row = &au[i]
		}
	}
	if row == nil {
		t.Fatalf("no model_egress audit row: %+v", au)
	}
	d, _ := json.Marshal(row.Detail)
	if h, _ := row.Detail["payloadSha256"].(string); len(h) != 64 || row.Detail["payloadBytes"].(float64) < 10 || row.Detail["provider"] != "scripted" || row.Detail["redactions"].(float64) < 2 || row.User == "" {
		t.Errorf("audit detail %s user %q", d, row.User)
	}
	for _, v := range c {
		if strings.Contains(string(d), v) || strings.Contains(string(d), "please help") {
			t.Errorf("audit row holds prompt text: %s", d)
		}
	}
}

func TestPageContextIsNotSentUnlessEnabled(t *testing.T) {
	fake := &Scripted{Steps: []Step{{Text: "ok", Usage: u(1, 1)}}}
	e := newEnv(t, fake)
	r := e.want(e.do("POST", "/v1/agent/sessions", "user-a", map[string]any{"context": map[string]any{"view": "dashboard", "marker": "page-context-canary"}}), 201, "")
	e.send("user-a", r.JSON["id"].(string), "hi").all()
	sys := fake.Seen()[0].System
	if strings.Contains(sys, "page-context-canary") || strings.Contains(sys, "view_context") {
		t.Errorf("page context left with the default configuration: %q", sys)
	}
}
