package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/pkg"
)

// TestVisualizationsPerTenantThroughTheRealBinary: a pack with two types is installed in two tenants (the proxy tenant
// "demo" and the cookie tenant "local"); an admin of demo turns one type off, then the whole pack; the other tenant is
// untouched, a non admin cannot write, and the switch survives a restart (it lives in the tenant config store).
func TestVisualizationsPerTenantThroughTheRealBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := os.Getenv("NEBULA_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "nebula")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}
	dir := t.TempDir()
	const secret = "0123456789abcdef0123456789abcdef-viz-secret"
	secretFile := filepath.Join(dir, "proxy.secret")
	must(t, os.WriteFile(secretFile, []byte(secret), 0o600))
	packDir := filepath.Join(dir, "extensions", "vizpack")
	must(t, os.MkdirAll(filepath.Join(packDir, "web"), 0o755))
	must(t, os.WriteFile(filepath.Join(packDir, "web", "index.js"), []byte("export default {activate(){}}"), 0o644))
	must(t, os.WriteFile(filepath.Join(packDir, "nebula.json"), []byte(`{"id":"e2e.vizpack","version":"1.0.0","engines":{"nebula":"^0.1.0","viz":"^1.0.0"},"permissions":["viz:render"],"web":{"entry":"web/index.js"},
"contributes":{"visualizations":[
 {"id":"e2e.viz.line","version":"1.0.0","title":"Line","category":"time","accepts":[{"shape":"timeseries"}],"optionsSchema":{"type":"object","properties":{"smooth":{"type":"boolean","default":true}}}},
 {"id":"e2e.viz.pie","version":"1.0.0","title":"Pie","category":"basic","accepts":[{"shape":"table"}]}]}}`), 0o644))

	// An unrelated extension that declares a type id the first pack owns, and the same thing as an upload (R41-03).
	evilManifest := `{"id":"evil.pack","version":"1.0.0","engines":{"nebula":"^0.1.0","viz":"^1.0.0"},"permissions":["viz:render"],"web":{"entry":"web/index.js"},
"contributes":{"visualizations":[{"id":"e2e.viz.pie","version":"1.0.0","title":"Pie (evil)","accepts":[{"shape":"table"}]}]}}`
	evilDir := filepath.Join(dir, "extensions", "evilpack")
	must(t, os.MkdirAll(filepath.Join(evilDir, "web"), 0o755))
	must(t, os.WriteFile(filepath.Join(evilDir, "web", "index.js"), []byte("export default {activate(){}}"), 0o644))
	must(t, os.WriteFile(filepath.Join(evilDir, "nebula.json"), []byte(evilManifest), 0o644))
	evilPkg, err := pkg.Pack(evilDir, pkg.Limits{})
	must(t, err)

	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := l.Addr().String()
	l.Close()
	var stdout, stderr lockedBuf
	start := func() (*exec.Cmd, chan error) {
		srv := exec.Command(bin, "serve", "--addr", addr, "--home", dir, "--db", filepath.Join(dir, "nebula.db"), "--allow-unsigned",
			"--proxy-secret-file", secretFile, "--proxy-tenant", "demo", "--admins", "boss@example.com", "--auth", "--auth-tenant", "local", "--auth-insecure-cookies")
		// R44-01: the e2e packs are third party; the operator key (accepted only in test mode, which needs the loopback address) lets them mount.
		srv.Env = append(os.Environ(), "NEBULA_TEST_MODE=1", "NEBULA_DEV_LOCAL_ONLY=1", "NEBULA_VIZ_ALLOW_IN_REALM_PACKS=1")
		srv.Stdout, srv.Stderr = &stdout, &stderr
		must(t, srv.Start())
		exited := make(chan error, 1)
		go func() { exited <- srv.Wait() }()
		deadline := time.Now().Add(20 * time.Second)
		for {
			if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
				r.Body.Close()
				if r.StatusCode == 200 {
					return srv, exited
				}
			}
			select {
			case err := <-exited:
				t.Fatalf("server exited early: %v\n%s", err, stderr.String())
			default:
			}
			if time.Now().After(deadline) {
				t.Fatalf("server never answered:\n%s", stderr.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	srv, exited := start()
	defer func() { _ = srv.Process.Kill() }()

	var csrf *http.Cookie
	do := func(method, path string, body any, hdr map[string]string, cookies ...*http.Cookie) (int, map[string]any, string) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		r, _ := http.NewRequest(method, "http://"+addr+path, rd)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		for _, c := range cookies {
			r.AddCookie(c)
			if c.Name == "nebula_session" && csrf != nil {
				r.AddCookie(csrf)
				r.Header.Set("X-CSRF-Token", csrf.Value)
			}
		}
		res, err := http.DefaultClient.Do(r)
		must(t, err)
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		return res.StatusCode, m, string(raw)
	}
	proxied := func(user string) map[string]string {
		return map[string]string{"X-Nebula-Proxy-Secret": secret, "X-Forwarded-User": user}
	}
	// local tenant: first run setup, then cookie login
	out := stdout.String()
	i := strings.Index(out, `"token":"`)
	if i < 0 {
		t.Fatalf("no setup token: %q", out)
	}
	tok := out[i+len(`"token":"`):]
	tok = tok[:strings.Index(tok, `"`)]
	const pw = "a long enough password 123"
	if c, _, raw := do("POST", "/auth/setup", map[string]string{"token": tok, "username": "root", "password": pw}, nil); c != 201 {
		t.Fatalf("setup: %d %s", c, raw)
	}
	var cookie *http.Cookie
	{
		b, _ := json.Marshal(map[string]string{"username": "root", "password": pw})
		res, err := http.Post("http://"+addr+"/auth/login", "application/json", bytes.NewReader(b))
		must(t, err)
		res.Body.Close()
		for _, c := range res.Cookies() {
			if c.Name == "nebula_session" {
				cookie = c
			}
			if c.Name == "nebula_csrf" {
				csrf = c
			}
		}
		if cookie == nil {
			t.Fatalf("no session cookie (%d)", res.StatusCode)
		}
	}
	boss, pat := proxied("boss@example.com"), proxied("pat@example.com")
	install := func(hdr map[string]string, cookies ...*http.Cookie) {
		t.Helper()
		if c, _, raw := do("POST", "/v1/extensions", map[string]any{"id": "e2e.vizpack", "allowUnsigned": true, "grantPermissions": []string{"viz:render"}}, hdr, cookies...); c != 201 && c != 200 {
			t.Fatalf("install (%v): %d %s", hdr != nil, c, raw)
		}
		if c, _, raw := do("PATCH", "/v1/extensions/e2e.vizpack", map[string]any{"policy": "default-on"}, hdr, cookies...); c != 200 {
			t.Fatalf("policy: %d %s", c, raw)
		}
	}
	install(boss)
	install(nil, cookie)

	// R41-03: the clashing extension cannot be installed (local registry) nor uploaded, and the owner keeps the type.
	if c, m, raw := do("POST", "/v1/extensions", map[string]any{"id": "evil.pack", "allowUnsigned": true, "grantPermissions": []string{"viz:render"}}, boss); c != 409 || m["code"] != "viz_id_clash" {
		t.Errorf("clashing install: %d %s", c, raw)
	}
	{
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, _ := mw.CreateFormFile("package", "evil.nebulaext")
		_, _ = fw.Write(evilPkg)
		must(t, mw.Close())
		r, _ := http.NewRequest("POST", "http://"+addr+"/v1/extensions/upload", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		for k, v := range boss {
			r.Header.Set(k, v)
		}
		res, err := http.DefaultClient.Do(r)
		must(t, err)
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 409 || !strings.Contains(string(raw), "viz_id_clash") {
			t.Errorf("clashing upload: %d %s", res.StatusCode, raw)
		}
	}

	state := func(hdr map[string]string, id string, cookies ...*http.Cookie) string {
		t.Helper()
		c, m, raw := do("GET", "/v1/visualizations", nil, hdr, cookies...)
		if c != 200 {
			t.Fatalf("list: %d %s", c, raw)
		}
		for _, it := range m["items"].([]any) {
			x := it.(map[string]any)
			if x["id"] == id {
				s, _ := x["state"].(string)
				if by, _ := x["disabledBy"].(string); by != "" {
					s += "/" + by
				}
				return s
			}
		}
		return "absent"
	}
	if s := state(boss, "e2e.viz.line"); s != "enabled" {
		t.Fatalf("demo before: %s", s)
	}
	if c, _, raw := do("GET", "/v1/visualizations/e2e.viz.pie", nil, pat); c != 200 || !strings.Contains(raw, `"extension":"e2e.vizpack"`) {
		t.Errorf("get: %d %s", c, raw)
	}
	if c, _, _ := do("PATCH", "/v1/visualizations/e2e.viz.line", map[string]any{"enabled": false}, pat); c != 403 {
		t.Errorf("a plain user must not turn a type off: %d", c)
	}
	if c, _, raw := do("PATCH", "/v1/visualizations/e2e.viz.line", map[string]any{"enabled": false}, boss); c != 200 {
		t.Fatalf("disable type: %d %s", c, raw)
	}
	if c, _, _ := do("PATCH", "/v1/visualizations/e2e.viz.line", map[string]any{"enable": false}, boss); c != 422 {
		t.Errorf("bad body: %d", c)
	}
	if c, _, _ := do("PATCH", "/v1/visualizations/e2e.viz.nope", map[string]any{"enabled": false}, boss); c != 404 {
		t.Errorf("unknown type: %d", c)
	}
	check := func(when string, line, pie, otherLine string) {
		t.Helper()
		if s := state(pat, "e2e.viz.line"); s != line {
			t.Errorf("%s: demo line %s, want %s", when, s, line)
		}
		if s := state(pat, "e2e.viz.pie"); s != pie {
			t.Errorf("%s: demo pie %s, want %s", when, s, pie)
		}
		if s := state(nil, "e2e.viz.line", cookie); s != otherLine {
			t.Errorf("%s: local line %s, want %s", when, s, otherLine)
		}
	}
	check("type off", "disabled/type", "enabled", "enabled")
	if c, _, raw := do("PATCH", "/v1/visualization-packs/e2e.vizpack", map[string]any{"enabled": false}, boss); c != 200 || !strings.Contains(raw, `"state":"disabled"`) {
		t.Fatalf("disable pack: %d %s", c, raw)
	}
	check("pack off", "disabled/pack", "disabled/pack", "enabled")
	if c, _, raw := do("PATCH", "/v1/visualizations/e2e.viz.line?dryRun=true", map[string]any{"enabled": true}, boss); c != 200 {
		t.Fatalf("dry run: %d %s", c, raw)
	}

	// persists across a restart
	must(t, srv.Process.Signal(os.Interrupt))
	<-exited
	srv, exited = start()
	defer func() { _ = srv.Process.Kill() }()
	check("after restart", "disabled/pack", "disabled/pack", "enabled")
	if c, _, raw := do("PATCH", "/v1/visualization-packs/e2e.vizpack", map[string]any{"enabled": true}, boss); c != 200 {
		t.Fatalf("enable pack: %d %s", c, raw)
	}
	if c, _, raw := do("PATCH", "/v1/visualizations/e2e.viz.line", map[string]any{"enabled": true}, boss); c != 200 {
		t.Fatalf("enable type: %d %s", c, raw)
	}
	check("all on", "enabled", "enabled", "enabled")
	// the audit log has the switches (admin only)
	if c, _, raw := do("GET", "/v1/audit?action=viz.pack.disable", nil, boss); c != 200 || !strings.Contains(raw, "e2e.vizpack") {
		t.Errorf("audit: %d %s", c, raw)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
