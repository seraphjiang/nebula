package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/tenant"
)

func principalCtx(tenantID string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: "adm", Roles: []string{"admin"}, Scopes: []string{"admin"}})
}

func loadWith(t *testing.T, file string, ts config.TenantStore) *config.Config {
	t.Helper()
	p := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(p, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{Flags: map[string]string{"config": p}, Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if ts != nil {
		cfg.AttachTenantStore(ts)
	}
	return cfg
}

// Query limits and agent limits follow a config file change on reload; a tenant can tighten them for itself but
// can neither exceed the platform value nor affect another tenant.
func TestLimitsAreHotAndTenantsOnlyTighten(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	cfg := loadWith(t, "datasource:\n  query_max_rows: 500\n  query_timeout: 20s\nagent:\n  session_budget: 1000\n  max_steps: 6\n", ts)
	dsl, agl := datasourceLimits(cfg), agentLimits(cfg)

	if r, d := dsl(principalCtx("A")); r != 500 || d != 20*time.Second {
		t.Fatalf("platform limits: %d %v", r, d)
	}
	patch := func(tn string, set map[string]any) error {
		_, err := cfg.PatchTenant(principalCtx(tn), config.Patch{Set: set}, false)
		return err
	}
	// raising above the platform value is refused, with a message naming the ceiling
	for key, val := range map[string]any{"datasource.query_max_rows": 501, "datasource.query_timeout": "21s", "agent.session_budget": 1001, "agent.max_steps": 7} {
		err := patch("A", map[string]any{key: val})
		if err == nil || !strings.Contains(err.Error(), "platform limit") {
			t.Errorf("%s=%v: want a platform limit error, got %v", key, val, err)
		}
	}
	if err := patch("A", map[string]any{"datasource.query_max_rows": 0}); err == nil {
		t.Error("below the declared minimum accepted")
	}
	// tightening works and only for that tenant
	if err := patch("A", map[string]any{"datasource.query_max_rows": 50, "agent.session_budget": 100, "datasource.query_timeout": "5s"}); err != nil {
		t.Fatal(err)
	}
	if r, d := dsl(principalCtx("A")); r != 50 || d != 5*time.Second {
		t.Errorf("tenant A: %d %v", r, d)
	}
	if l := agl(principalCtx("A")); l.SessionTokenBudget != 100 || l.MaxSteps != 6 {
		t.Errorf("tenant A agent: %+v", l)
	}
	if r, d := dsl(principalCtx("B")); r != 500 || d != 20*time.Second {
		t.Errorf("tenant B must be unaffected: %d %v", r, d)
	}
	if r, _ := dsl(context.Background()); r != 500 {
		t.Errorf("no principal: %d", r)
	}
	// the platform value is lowered below a tenant's override: the override is clamped, never exceeds the platform
	if err := patch("A", map[string]any{"datasource.query_max_rows": 400}); err != nil {
		t.Fatal(err)
	}
	cfg2 := loadWith(t, "datasource:\n  query_max_rows: 300\n", ts)
	if r, _ := datasourceLimits(cfg2)(principalCtx("A")); r != 300 {
		t.Errorf("stale override above the lowered platform value: %d", r)
	}
	// unset restores the platform value
	if _, err := cfg.PatchTenant(principalCtx("A"), config.Patch{Unset: []string{"datasource.query_max_rows"}}, false); err != nil {
		t.Fatal(err)
	}
	if r, _ := dsl(principalCtx("A")); r != 500 {
		t.Errorf("after unset: %d", r)
	}
}

func TestLimitsHotReload(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.yaml")
	os.WriteFile(p, []byte("datasource:\n  query_max_rows: 500\nagent:\n  max_steps: 6\n  max_tokens: 100\n"), 0o600)
	cfg, err := config.Load(config.Options{Flags: map[string]string{"config": p}, Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	dsl, agl := datasourceLimits(cfg), agentLimits(cfg)
	os.WriteFile(p, []byte("datasource:\n  query_max_rows: 40\n  query_timeout: 3s\nagent:\n  max_steps: 2\n  max_tokens: 50\n"), 0o600)
	res, err := cfg.Reload()
	if err != nil || len(res.RestartRequired) != 0 {
		t.Fatalf("reload: %+v %v", res, err)
	}
	if r, d := dsl(context.Background()); r != 40 || d != 3*time.Second {
		t.Errorf("query limits after reload: %d %v", r, d)
	}
	if l := agl(context.Background()); l.MaxSteps != 2 || l.MaxTokens != 50 {
		t.Errorf("agent limits after reload: %+v", l)
	}
	// an invalid file is refused and the running values stay
	os.WriteFile(p, []byte("datasource:\n  query_max_rows: 0\n"), 0o600)
	if _, err := cfg.Reload(); err == nil {
		t.Error("invalid reload accepted")
	}
	if r, _ := dsl(context.Background()); r != 40 {
		t.Errorf("limit changed by a rejected reload: %d", r)
	}
}

func TestRegisteredKeysHaveSaneProperties(t *testing.T) {
	for _, k := range config.Default.Keys() {
		if k.Secret && k.Tenant {
			t.Errorf("%s: secret and tenant overridable", k.Name)
		}
		if k.TenantBound != "" && !k.Tenant {
			t.Errorf("%s: bound without tenant", k.Name)
		}
		if k.Tenant && k.Type != config.String && !k.Hot {
			t.Errorf("%s: tenant overridable but not hot", k.Name)
		}
	}
	for _, name := range []string{"vault.key_file", "agent.provider", "identity.enabled", "oidc.issuer", "wasm.enabled", "telemetry.enabled", "registry.sources"} {
		if _, ok := config.Default.Lookup(name); !ok {
			t.Errorf("%s is not in the registry", name)
		}
	}
}

// --registry stays repeatable after moving into the registry.
func TestRegistryFlagRepeats(t *testing.T) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	config.Default.BindFlags(fs)
	if err := fs.Parse([]string{"--registry", "a=file:///x", "--registry", "b=file:///y"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs), Env: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.List("registry.sources"), "|"); got != "a=file:///x|b=file:///y" {
		t.Errorf("registries: %q", got)
	}
}

func TestConfigInitTemplate(t *testing.T) {
	text := ConfigTemplate(config.Default)
	// every non-bootstrap key appears, and nothing in the file is active until the operator uncomments it
	for _, k := range config.Default.Keys() {
		if k.Bootstrap {
			continue
		}
		_, leaf, _ := strings.Cut(k.Name, ".")
		if !strings.Contains(text, "#   "+leaf+": ") || !strings.Contains(text, k.Description) {
			t.Errorf("%s missing from the template", k.Name)
		}
	}
	p := filepath.Join(t.TempDir(), "all-off.yaml")
	os.WriteFile(p, []byte(text), 0o600)
	if _, err := config.Load(config.Options{Flags: map[string]string{"config": p}, Env: func(string) string { return "" }}); err != nil {
		t.Fatalf("the template as written is not a valid config: %v", err)
	}
	// uncommenting every setting still yields a valid file: the placeholders have the right types
	var on []string
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "## "):
		case strings.HasPrefix(line, "#   "):
			on = append(on, "  "+strings.TrimPrefix(line, "#   "))
		case strings.HasPrefix(line, "# "):
			on = append(on, strings.TrimPrefix(line, "# "))
		}
	}
	p2 := filepath.Join(t.TempDir(), "all-on.yaml")
	os.WriteFile(p2, []byte(strings.Join(on, "\n")+"\n"), 0o600)
	if _, err := config.Load(config.Options{Flags: map[string]string{"config": p2}, Env: func(string) string { return "" }}); err != nil {
		t.Fatalf("template with everything enabled does not validate: %v", err)
	}
	// placeholders only: no scheme://host without angle brackets except the documentation domain
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "## ") {
			continue
		}
		if strings.Contains(line, "://") && !strings.Contains(line, "<") && !strings.Contains(line, "127.0.0.1") && !strings.Contains(line, "example.") {
			t.Errorf("template line looks like a real endpoint: %s", line)
		}
	}
	// the CLI writes it with 0600 and does not clobber an existing file
	out := filepath.Join(t.TempDir(), "nebula.yaml")
	var o, e bytes.Buffer
	if c := runConfig([]string{"init", "--out", out}, &o, &e); c != 0 {
		t.Fatalf("init: %d %s", c, e.String())
	}
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("template file: %v %v", fi, err)
	}
	if c := runConfig([]string{"init", "--out", out}, &o, &e); c != 1 || !strings.Contains(e.String(), "already exists") {
		t.Errorf("overwrite must be refused: %d %s", c, e.String())
	}
	if c := runConfig([]string{"init", "--out", out, "--force"}, &o, &e); c != 0 {
		t.Errorf("--force: %d", c)
	}
	if c := runConfig([]string{"validate", "--config", out}, &o, &e); c != 0 {
		t.Errorf("generated file does not validate: %d %s", c, e.String())
	}
}

// The query cost guard budgets come from the registry, apply per tenant, and a tenant may only lower them.
func TestQueryGuardBudgetsAreConfigurableAndTenantsOnlyTighten(t *testing.T) {
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()
	cfg := loadWith(t, "query:\n  guard:\n    tenant_per_minute: 300\n    max_concurrent: 4\n", ts)
	gl := guardLimits(cfg)
	if l := gl(principalCtx("A")); l.TenantPerMinute != 300 || l.MaxConcurrent != 4 || l.TokenPerMinute != 120 || l.MaxQueryCost != 1000 {
		t.Fatalf("platform budgets: %+v", l)
	}
	patch := func(tn string, set map[string]any) error {
		_, err := cfg.PatchTenant(principalCtx(tn), config.Patch{Set: set}, false)
		return err
	}
	if err := patch("A", map[string]any{"query.guard.tenant_per_minute": 301}); err == nil || !strings.Contains(err.Error(), "platform limit") {
		t.Fatalf("raising a budget must be refused: %v", err)
	}
	if err := patch("A", map[string]any{"query.guard.max_concurrent": 0}); err == nil {
		t.Fatal("0 would mean unlimited and must not be accepted as a tenant override")
	}
	if err := patch("A", map[string]any{"query.guard.tenant_per_minute": 10}); err != nil {
		t.Fatal(err)
	}
	if l := gl(principalCtx("A")); l.TenantPerMinute != 10 {
		t.Errorf("tenant A: %+v", l)
	}
	if l := gl(principalCtx("B")); l.TenantPerMinute != 300 {
		t.Errorf("tenant B must be unaffected: %+v", l)
	}
}
