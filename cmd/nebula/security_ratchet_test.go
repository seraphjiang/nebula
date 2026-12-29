package main

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
)

// S-049 / X37.3a through the real API and the MCP tool: both end in PatchTenant.
func TestPatchConfigRefusesToLoosenOverRESTAndMCP(t *testing.T) {
	e := newAPIEnv(t, nil)
	level := func(token string) string {
		_, m, _ := e.do("GET", "/v1/config", token, nil)
		for _, it := range m["items"].([]any) {
			if x := it.(map[string]any); x["key"] == "ui.level" {
				return x["value"].(string)
			}
		}
		return "?"
	}
	// tightening is allowed
	if c, _, raw := e.do("PATCH", "/v1/config", "admin-a", map[string]any{"set": map[string]any{"ui.level": "high"}}); c != 200 {
		t.Fatalf("tighten: %d %s", c, raw)
	}
	// loosening over REST: 403 with a plain next step, nothing stored
	c, m, raw := e.do("PATCH", "/v1/config", "admin-a", map[string]any{"set": map[string]any{"ui.level": "low"}})
	if c != 403 || m["code"] != "security_setting_locked" || !strings.Contains(raw, "no step-up") {
		t.Fatalf("REST loosen: %d %s", c, raw)
	}
	if c, _, _ := e.do("PATCH", "/v1/config", "admin-a", map[string]any{"unset": []string{"ui.level"}}); c != 403 {
		t.Errorf("unset (back to the looser platform value) must be refused: %d", c)
	}
	// loosening over the MCP tool, with auto approval so the approval gate is not what refuses
	r := e.do2("POST", "/mcp", "auto-a", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "patchConfig", "arguments": map[string]any{"set": map[string]any{"ui.level": "low"}}}})
	if !strings.Contains(r, "security_setting_locked") {
		t.Fatalf("MCP loosen was not refused: %s", r)
	}
	if v := level("admin-a"); v != "high" {
		t.Errorf("level is %s", v)
	}
	// tenant B is untouched by A's tightening, and sees no alarm
	if v := level("admin-b"); v != "low" {
		t.Errorf("B sees %s", v)
	}
	_, ml, _ := e.do("GET", "/v1/config", "admin-a", nil)
	if sec, ok := ml["security"].(map[string]any); !ok || sec["enforced"] != true {
		t.Errorf("listConfig carries no security status: %v", ml["security"])
	}
}

// Every name on the ratchet list is a declared, non secret key (S-049); the list is small and explicit.
func TestSecurityRatchetListIsDeclared(t *testing.T) {
	want := []string{"agent.base_url_allow_hosts", "agent.send_page_context", "extensions.allow_unsigned", "extensions.scan.mode",
		"registry.allow_unsigned_index", "reports.allowed_domains", "reports.allowed_recipients", "serviceidentity.credentials", "serviceidentity.level", "telemetry.journey.mode", "ui.automation.enabled", "ui.devtools.enabled", "viz.allow_in_realm_packs"}
	got := config.Default.SecurityKeys()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ratchet list changed: %v (update the test and docs/SECURITY-LEVELS.md when you add a key)", got)
	}
	for _, n := range got {
		if k, ok := config.Default.Lookup(n); !ok || k.Secret {
			t.Errorf("%s is not a declared non secret key", n)
		}
	}
}
