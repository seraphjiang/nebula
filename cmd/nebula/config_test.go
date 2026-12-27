package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/flags"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

var updateDocs = flag.Bool("update-docs", false, "rewrite docs/CONFIG.md from the registry")

// docs/CONFIG.md is generated from the registry; this fails when someone changes a key without regenerating it.
func TestConfigDocsUpToDate(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "CONFIG.md")
	want := config.Default.Markdown()
	if *updateDocs {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run: go test ./cmd/nebula -run TestConfigDocsUpToDate -update-docs)", err)
	}
	if string(got) != want {
		t.Fatal("docs/CONFIG.md is out of date; run: go test ./cmd/nebula -run TestConfigDocsUpToDate -update-docs")
	}
}

// The serve flags moved into the registry without changing a single name, default or environment variable.
func TestServeFlagsKeepNamesDefaultsAndEnv(t *testing.T) {
	legacy := []struct{ flag, env, def string }{
		{"home", "NEBULA_HOME", ""}, {"addr", "NEBULA_ADDR", "127.0.0.1:8210"}, {"extensions", "", ""},
		{"base-path", "NEBULA_BASE_PATH", ""}, {"dev", "", "false"}, {"tokens-file", "NEBULA_TOKENS_FILE", ""},
		{"proxy-secret-file", "NEBULA_PROXY_SECRET_FILE", ""}, {"proxy-tenant", "NEBULA_PROXY_TENANT", "demo"},
		{"admins", "NEBULA_ADMINS", ""}, {"db", "NEBULA_DB", ""}, {"alb-signer", "NEBULA_ALB_SIGNER", ""},
		{"allow-unsigned", "", "false"},
		// M1c.6: every flag that used to be declared by a wire_*.go file
		{"vault-key-file", "NEBULA_VAULT_KEY_FILE", ""}, {"vault-rotate-master", "", "false"},
		{"query-max-rows", "", "10000"}, {"query-timeout", "", "30s"},
		{"agent-provider", "NEBULA_AGENT_PROVIDER", ""}, {"agent-model", "NEBULA_AGENT_MODEL", ""},
		{"agent-base-url", "NEBULA_AGENT_BASE_URL", ""}, {"agent-key-env", "", "NEBULA_AGENT_API_KEY"},
		{"agent-key-file", "NEBULA_AGENT_KEY_FILE", ""}, {"agent-max-steps", "", "8"}, {"agent-max-tokens", "", "2048"},
		{"agent-session-budget", "", "200000"}, {"agent-mcp-allow-hosts", "NEBULA_AGENT_MCP_ALLOW_HOSTS", ""},
		{"auth", "", "false"}, {"auth-tenant", "NEBULA_AUTH_TENANT", "default"},
		{"auth-tenant-domain", "NEBULA_AUTH_TENANT_DOMAINS", ""}, {"auth-insecure-cookies", "", "false"},
		{"auth-trusted-origins", "NEBULA_AUTH_TRUSTED_ORIGINS", ""},
		{"oidc-issuer", "NEBULA_OIDC_ISSUER", ""}, {"oidc-client-id", "NEBULA_OIDC_CLIENT_ID", ""},
		{"oidc-client-secret-file", "NEBULA_OIDC_CLIENT_SECRET_FILE", ""}, {"oidc-redirect-url", "NEBULA_OIDC_REDIRECT_URL", ""},
		{"oidc-groups-claim", "NEBULA_OIDC_GROUPS_CLAIM", "groups"}, {"oidc-tenant-claim", "NEBULA_OIDC_TENANT_CLAIM", ""},
		{"oidc-default-role", "NEBULA_OIDC_DEFAULT_ROLE", "viewer"},
		{"wasm", "", "false"}, {"wasm-extensions", "", ""},
		{"telemetry", "", "false"}, {"otlp-endpoint", "OTEL_EXPORTER_OTLP_ENDPOINT", ""}, {"telemetry-no-tenant", "", "false"},
		{"registry", "", ""}, {"registry-index-key", "NEBULA_REGISTRY_INDEX_KEY", ""}, {"registry-refresh", "", "15m0s"},
	}
	byFlag := map[string]*config.Key{}
	for _, k := range config.Default.Keys() {
		if k.Flag != "" {
			byFlag[k.Flag] = k
		}
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	config.Default.BindFlags(fs)
	for _, l := range legacy {
		k := byFlag[l.flag]
		if k == nil || k.Env != l.env {
			t.Errorf("--%s: key %v, env want %q", l.flag, k, l.env)
			continue
		}
		if f := fs.Lookup(l.flag); f == nil {
			t.Errorf("--%s is not defined", l.flag)
		} else if l.flag != "home" && f.DefValue != l.def {
			t.Errorf("--%s default %q, want %q", l.flag, f.DefValue, l.def)
		}
	}
	// resolution with the legacy environment variables
	env := map[string]string{"NEBULA_ADDR": "127.0.0.1:9", "NEBULA_ADMINS": "a@x, b@x", "NEBULA_BASE_PATH": "/p"}
	cfg, err := config.Load(config.Options{Env: func(k string) string { return env[k] }, Flags: map[string]string{"proxy-tenant": "t9"}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.String("server.addr") != "127.0.0.1:9" || cfg.String("server.base_path") != "/p" || cfg.String("auth.proxy_tenant") != "t9" ||
		strings.Join(cfg.List("auth.admins"), "|") != "a@x|b@x" {
		t.Errorf("legacy env/flag resolution broken:\n%s", cfg.Dump())
	}
	if !strings.HasSuffix(cfg.String("server.home"), ".nebula") {
		t.Errorf("home default: %s", cfg.String("server.home"))
	}
}

func TestConfigCLI(t *testing.T) {
	run := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		c := runConfig(args, &o, &e)
		return c, o.String(), e.String()
	}
	if c, out, _ := run("keys"); c != 0 || !strings.Contains(out, "server.addr") || !strings.Contains(out, "NEBULA_ADDR") || !strings.Contains(out, "--addr") {
		t.Errorf("keys: %d %s", c, out)
	}
	if c, out, _ := run("show", "--addr", "127.0.0.1:1234"); c != 0 || !strings.Contains(out, "127.0.0.1:1234") || !strings.Contains(out, "flag (addr)") {
		t.Errorf("show: %d %s", c, out)
	}
	if c, out, _ := run("show", "--json"); c != 0 || !json.Valid([]byte(out)) {
		t.Errorf("show --json: %d %s", c, out)
	}
	p := filepath.Join(t.TempDir(), "c.yaml")
	os.WriteFile(p, []byte("server:\n  adr: x\n"), 0o600)
	if c, _, errOut := run("validate", "--config", p); c != 1 || !strings.Contains(errOut, "did you mean server.addr") {
		t.Errorf("validate bad file: %d %s", c, errOut)
	}
	os.WriteFile(p, []byte("server:\n  addr: 127.0.0.1:5\n"), 0o600)
	if c, out, _ := run("validate", "--config", p); c != 0 || !strings.Contains(out, "valid") {
		t.Errorf("validate good file: %d %s", c, out)
	}
	if c, out, _ := run("show", "--config", p); c != 0 || !strings.Contains(out, "127.0.0.1:5") || !strings.Contains(out, "file") {
		t.Errorf("show file: %d %s", c, out)
	}
	if c, _, _ := run("nope"); c != 2 {
		t.Errorf("unknown command: %d", c)
	}
	if c, _, _ := run(); c != 2 {
		t.Errorf("no command: %d", c)
	}
	if c, out, _ := run("docs"); c != 0 || out != config.Default.Markdown() {
		t.Errorf("docs: %d", c)
	}
}

// ---- end to end through the HTTP API ----

type apiEnv struct {
	t   *testing.T
	srv *httptest.Server
	cfg *config.Config
}

func newAPIEnv(t *testing.T, envVars map[string]string) *apiEnv {
	t.Helper()
	reg := config.NewRegistry()
	reg.Register(
		config.Key{Name: "server.addr", Type: config.String, Default: "127.0.0.1:1", Description: "listen"},
		config.Key{Name: "auth.secret", Type: config.String, Secret: true, Description: "s", Env: "T_SECRET"},
		config.Key{Name: "ui.banner", Type: config.String, Tenant: true, Hot: true, Description: "banner"},
		config.Key{Name: "ui.level", Type: config.String, Default: "low", Enum: []string{"low", "high"}, Tenant: true, Hot: true, Description: "level"},
	)
	reg.RegisterSecurity("ui.level", config.OrderedStrictest("high", "low").TenantOnly())
	flags.Register(reg)
	cfg, err := config.Load(config.Options{Registry: reg, Env: func(k string) string { return envVars[k] }})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := config.OpenTenantStore("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.AttachTenantStore(ts)
	fl, err := flags.Open("", cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fl.Close(); ts.Close() })
	fl.Declare(flags.Def{Key: "core.demo", Kind: flags.Boolean})
	mod := cfg.Module()
	// The server refuses to start while a spec operation has no owner, so mount the datasource area too.
	prov, err := vault.OpenLocalProvider(filepath.Join(t.TempDir(), "vault.key"))
	if err != nil {
		t.Fatal(err)
	}
	vl, err := vault.Open("", prov)
	if err != nil {
		t.Fatal(err)
	}
	ds, err := datasource.Open("", datasource.Config{Registry: connector.Default, Secrets: vl, Auditor: logAuditor{slog.New(slog.NewTextHandler(io.Discard, nil))}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close(); vl.Close() })
	for id, h := range fl.Module().Handlers {
		mod.Handlers[id] = h
	}
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	pr := func(tn, u string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: []string{"member"}, Scopes: scopes}
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Modules: []httpapi.Module{mod, ds.Module()}, Auth: []httpapi.Authenticator{httpapi.TokenAuth{
		"admin-a": pr("A", "adm", "admin"), "user-a": pr("A", "u1", "read"), "admin-b": pr("B", "adm", "admin"), "auto-a": pr("A", "bot", "admin", httpapi.ApproveAuto),
	}}}, sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv)
	t.Cleanup(hs.Close)
	return &apiEnv{t: t, srv: hs, cfg: cfg}
}

func (e *apiEnv) do(method, path, token string, body any) (int, map[string]any, string) {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return res.StatusCode, m, string(raw)
}

// do2 posts JSON and returns the raw body (MCP answers are JSON-RPC, not the REST shape).
func (e *apiEnv) do2(method, path, token string, body any) string {
	e.t.Helper()
	_, _, raw := e.do(method, path, token, body)
	return raw
}

func TestConfigAPI(t *testing.T) {
	const secret = "s3cr3t-value-do-not-leak"
	e := newAPIEnv(t, map[string]string{"T_SECRET": secret})

	if c, _, _ := e.do("GET", "/v1/config", "user-a", nil); c != 403 {
		t.Errorf("non-admin must not read config: %d", c)
	}
	c, _, raw := e.do("GET", "/v1/config", "admin-a", nil)
	if c != 200 || strings.Contains(raw, secret) || !strings.Contains(raw, config.Redacted) {
		t.Fatalf("list config: %d %s", c, raw)
	}

	// tenant A overrides the banner; tenant B does not see it
	if c, _, raw := e.do("PATCH", "/v1/config?dryRun=true", "admin-a", map[string]any{"set": map[string]any{"ui.banner": "hi"}}); c != 200 || !strings.Contains(raw, `"dryRun":true`) {
		t.Fatalf("dry run: %d %s", c, raw)
	}
	banner := func(token string) (string, string) {
		_, m, _ := e.do("GET", "/v1/config", token, nil)
		for _, it := range m["items"].([]any) {
			x := it.(map[string]any)
			if x["key"] == "ui.banner" {
				return x["value"].(string), x["source"].(string)
			}
		}
		return "?", "?"
	}
	if v, _ := banner("admin-a"); v != "" {
		t.Error("dry run changed the value")
	}
	if c, _, raw := e.do("PATCH", "/v1/config", "admin-a", map[string]any{"set": map[string]any{"ui.banner": "hi"}}); c != 200 {
		t.Fatalf("patch: %d %s", c, raw)
	}
	if v, src := banner("admin-a"); v != "hi" || src != "tenant" {
		t.Errorf("A sees %q from %s", v, src)
	}
	if v, src := banner("admin-b"); v != "" || src != "default" {
		t.Errorf("tenant B sees %q from %s", v, src)
	}
	for _, body := range []map[string]any{
		{"set": map[string]any{"server.addr": "evil"}},
		{"set": map[string]any{"auth.secret": "x"}},
		{"set": map[string]any{"nope": 1}},
		{"set": map[string]any{"ui.banner": 5}},
	} {
		c, m, raw := e.do("PATCH", "/v1/config", "admin-a", body)
		if c != 422 || m["code"] != "validation_failed" || strings.Contains(raw, secret) {
			t.Errorf("%v: %d %s", body, c, raw)
		}
	}
	if c, _, _ := e.do("PATCH", "/v1/config", "user-a", map[string]any{"set": map[string]any{"ui.banner": "x"}}); c != 403 {
		t.Errorf("non-admin patch: %d", c)
	}
}

func TestFlagsAPI(t *testing.T) {
	e := newAPIEnv(t, map[string]string{"NEBULA_FLAGS_GLOBAL": `[{"key":"g.acme","kind":"boolean","rules":[{"tenants":["A"],"serve":"on"}]}]`})
	flagsOf := func(token string) map[string]any {
		c, m, raw := e.do("GET", "/v1/flags/evaluate", token, nil)
		if c != 200 {
			t.Fatalf("evaluate: %d %s", c, raw)
		}
		return m["flags"].(map[string]any)
	}
	// any authenticated caller may evaluate; unauthenticated may not
	if f := flagsOf("user-a"); f["g.acme"].(map[string]any)["enabled"] != true || f["core.demo"].(map[string]any)["enabled"] != false {
		t.Errorf("user-a flags: %v", f)
	}
	if f := flagsOf("admin-b"); f["g.acme"].(map[string]any)["enabled"] != false {
		t.Errorf("tenant targeting leaked to B: %v", f)
	}
	if c, _, _ := e.do("GET", "/v1/flags/evaluate", "bad", nil); c != 401 {
		t.Errorf("unauthenticated evaluate: %d", c)
	}
	// admin scope for management
	if c, _, _ := e.do("GET", "/v1/flags", "user-a", nil); c != 403 {
		t.Errorf("list needs admin: %d", c)
	}
	def := map[string]any{"kind": "boolean", "default": "on", "rules": []any{map[string]any{"users": []any{"nobody"}, "serve": "off"}}}
	if c, _, _ := e.do("PUT", "/v1/flags/core.demo", "user-a", def); c != 403 {
		t.Errorf("upsert needs admin: %d", c)
	}
	if c, _, raw := e.do("PUT", "/v1/flags/core.demo?dryRun=true", "admin-a", def); c != 200 || flagsOf("admin-a")["core.demo"].(map[string]any)["enabled"] != false {
		t.Errorf("dry run: %d %s", c, raw)
	}
	if c, _, raw := e.do("PUT", "/v1/flags/core.demo", "admin-a", def); c != 200 {
		t.Fatalf("upsert: %d %s", c, raw)
	}
	if flagsOf("user-a")["core.demo"].(map[string]any)["enabled"] != true {
		t.Error("tenant A flag not applied")
	}
	if flagsOf("admin-b")["core.demo"].(map[string]any)["enabled"] != false {
		t.Error("tenant A flag leaked to tenant B")
	}
	if c, m, _ := e.do("PUT", "/v1/flags/core.demo", "admin-a", map[string]any{"kind": "variant"}); c != 422 || m["code"] != "validation_failed" {
		t.Errorf("invalid def: %d %v", c, m)
	}
	if c, _, _ := e.do("PUT", "/v1/flags/BAD KEY", "admin-a", def); c != 422 && c != 404 {
		t.Errorf("bad key: %d", c)
	}
	if c, _, _ := e.do("DELETE", "/v1/flags/core.demo", "admin-b", nil); c != 404 {
		t.Errorf("B must not delete A's flag: %d", c)
	}
	if c, _, _ := e.do("DELETE", "/v1/flags/core.demo", "admin-a", nil); c != 204 {
		t.Errorf("delete: %d", c)
	}
	if flagsOf("user-a")["core.demo"].(map[string]any)["enabled"] != false {
		t.Error("delete must restore the code default")
	}
	// MCP: reads are plain tools, writes require approval
	c, m, raw := e.do("POST", "/mcp", "admin-a", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	if c != 200 {
		t.Fatalf("mcp: %d %s", c, raw)
	}
	tools := map[string]map[string]any{}
	for _, x := range m["result"].(map[string]any)["tools"].([]any) {
		tl := x.(map[string]any)
		tools[tl["name"].(string)] = tl
	}
	approval := func(name string) any {
		tl, ok := tools[name]
		if !ok {
			t.Fatalf("MCP tool %s missing", name)
		}
		return tl["_meta"].(map[string]any)["nebula/requiresApproval"]
	}
	for _, n := range []string{"listFlags", "evaluateFlags", "listConfig"} {
		if approval(n) != false {
			t.Errorf("%s should not need approval", n)
		}
	}
	for _, n := range []string{"upsertFlag", "deleteFlag", "patchConfig"} {
		if approval(n) != true {
			t.Errorf("%s must require approval", n)
		}
	}
}
