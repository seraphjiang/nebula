package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// TestHostedModeThroughTheRealBinary starts `nebula serve` the way a hosted deployment does: behind a base path, with
// trusted-proxy auth (shared secret, admin allowlist) and the identity module (--auth) at the same time, and checks
// that proxied users and cookie sessions are both authenticated, each as its own user.
func TestHostedModeThroughTheRealBinary(t *testing.T) {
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
	const secret = "0123456789abcdef0123456789abcdef-hosted-secret"
	secretFile := filepath.Join(dir, "proxy.secret")
	if err := os.WriteFile(secretFile, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	const base = "/nebula"
	var stdout, stderr lockedBuf
	srv := exec.Command(bin, "serve", "--addr", addr, "--home", dir, "--db", filepath.Join(dir, "nebula.db"), "--base-path", base,
		"--proxy-secret-file", secretFile, "--proxy-tenant", "demo", "--admins", "boss@example.com",
		"--auth", "--auth-tenant", "local", "--auth-insecure-cookies", "--oauth", "--oauth-issuer", "http://"+addr+base)
	srv.Stdout, srv.Stderr = &stdout, &stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	defer func() { _ = srv.Process.Kill() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if r, err := http.Get("http://" + addr + base + "/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				break
			}
		}
		select {
		case err := <-exited:
			t.Fatalf("server exited early: %v\n%s", err, stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never answered; stderr:\n%s", stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if strings.Contains(stdout.String()+stderr.String(), secret) {
		t.Error("the proxy secret was printed")
	}

	type resp struct {
		status int
		body   map[string]any
		raw    string
		cookie *http.Cookie
	}
	do := func(method, path string, body any, hdr map[string]string, cookies ...*http.Cookie) resp {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		r, _ := http.NewRequest(method, "http://"+addr+base+path, rd)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		for _, c := range cookies {
			r.AddCookie(c)
		}
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		out := resp{status: res.StatusCode, raw: string(raw)}
		_ = json.Unmarshal(raw, &out.body)
		for _, c := range res.Cookies() {
			if c.Name == "nebula_session" {
				out.cookie = c
			}
		}
		return out
	}
	scopes := func(r resp) []string {
		var out []string
		for _, s := range r.body["scopes"].([]any) {
			out = append(out, s.(string))
		}
		return out
	}
	proxied := func(user string, extra ...string) map[string]string {
		h := map[string]string{"X-Nebula-Proxy-Secret": secret, "X-Forwarded-User": user}
		for i := 0; i+1 < len(extra); i += 2 {
			h[extra[i]] = extra[i+1]
		}
		return h
	}

	// OAuth for MCP clients: metadata is public and 401s point at it
	if r := do("GET", "/.well-known/oauth-authorization-server", nil, nil); r.status != 200 || r.body["issuer"] != "http://"+addr+base {
		t.Errorf("oauth metadata: %d %s", r.status, r.raw)
	}
	if res, err := http.Get("http://" + addr + base + "/v1/auth/me"); err != nil || res.StatusCode != 401 ||
		!strings.Contains(res.Header.Get("WWW-Authenticate"), `resource_metadata="http://`+addr+base+`/.well-known/oauth-protected-resource"`) {
		t.Errorf("401 does not advertise the resource metadata: %v %v", res, err)
	}
	// a proxied plain user can mint an API token and it keeps working (roles cap it, the baseline role is stored)
	if r := do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "label": "t"}, proxied("pat@example.com")); r.status != 201 && r.status != 200 {
		t.Fatalf("proxied user token: %d %s", r.status, r.raw)
	} else if tok, _ := r.body["token"].(string); tok == "" {
		t.Fatalf("no token: %s", r.raw)
	} else if m := do("GET", "/v1/auth/me", nil, map[string]string{"Authorization": "Bearer " + tok}); m.status != 200 || m.body["tenant"] != "demo" {
		t.Errorf("token of a proxied user: %d %s", m.status, m.raw)
	}

	// proxy: admin allowlist, plain user, forged and missing secrets
	if r := do("GET", "/v1/auth/me", nil, proxied("boss@example.com")); r.status != 200 || !slices.Contains(scopes(r), "admin") || r.body["tenant"] != "demo" {
		t.Fatalf("allowlisted admin: %d %s", r.status, r.raw)
	}
	if r := do("GET", "/v1/auth/me", nil, proxied("pat@example.com")); r.status != 200 || slices.Contains(scopes(r), "admin") {
		t.Fatalf("plain proxied user: %d %s", r.status, r.raw)
	}
	if r := do("GET", "/v1/auth/me", nil, map[string]string{"X-Forwarded-User": "boss@example.com"}); r.status != 401 {
		t.Errorf("identity header without the secret: %d", r.status)
	}
	// the same URL without the base path prefix is also served (the proxy may strip it)
	if res, err := http.DefaultClient.Do(mustReq("GET", "http://"+addr+"/v1/auth/me", proxied("boss@example.com"))); err != nil || res.StatusCode != 200 {
		t.Errorf("unprefixed path: %v %v", res, err)
	}
	// group mapping set by the admin applies to a proxied user that arrives with the group
	if r := do("PUT", "/v1/auth/group-mappings", map[string]string{"group": "ops", "role": "editor"}, proxied("boss@example.com")); r.status/100 != 2 {
		t.Fatalf("group mapping: %d %s", r.status, r.raw)
	}
	if r := do("GET", "/v1/auth/me", nil, proxied("pat@example.com", "X-Forwarded-Groups", "ops")); !slices.Contains(scopes(r), "write") {
		t.Errorf("group mapped role missing: %s", r.raw)
	}

	// identity module: first run setup with the one time token printed on stdout, then cookie login behind the base path
	out := stdout.String()
	i := strings.Index(out, `"token":"`)
	if i < 0 {
		t.Fatalf("no setup token on stdout: %q", out)
	}
	tok := out[i+len(`"token":"`):]
	tok = tok[:strings.Index(tok, `"`)]
	const pw = "a long enough password 123"
	if r := do("POST", "/auth/setup", map[string]string{"token": tok, "username": "root", "password": pw}, nil); r.status != 201 {
		t.Fatalf("setup: %d %s", r.status, r.raw)
	}
	login := do("POST", "/auth/login", map[string]string{"username": "root", "password": pw}, nil)
	if login.status != 200 || login.cookie == nil || login.cookie.Path != base+"/" {
		t.Fatalf("login: %d %s cookie=%+v", login.status, login.raw, login.cookie)
	}
	if r := do("GET", "/v1/auth/me", nil, nil, login.cookie); r.status != 200 || r.body["name"] != "root" || r.body["tenant"] != "local" || !slices.Contains(scopes(r), "admin") {
		t.Fatalf("cookie session: %d %s", r.status, r.raw)
	}
	if r := do("GET", "/v1/auth/me", nil, nil); r.status != 401 {
		t.Errorf("anonymous: %d", r.status)
	}
	// users of the two tenants do not see each other
	if r := do("GET", "/v1/auth/users", nil, nil, login.cookie); r.status != 200 || strings.Contains(r.raw, "boss@example.com") {
		t.Errorf("local tenant sees proxy tenant users: %d %s", r.status, r.raw)
	}
	if r := do("GET", "/v1/auth/users", nil, proxied("boss@example.com")); r.status != 200 || strings.Contains(r.raw, `"root"`) || !strings.Contains(r.raw, "boss@example.com") {
		t.Errorf("proxy tenant user list: %d %s", r.status, r.raw)
	}

	if err := srv.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("unclean exit: %v\n%s", err, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no exit after SIGTERM")
	}
}

func mustReq(method, url string, hdr map[string]string) *http.Request {
	r, _ := http.NewRequest(method, url, nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	return r
}
