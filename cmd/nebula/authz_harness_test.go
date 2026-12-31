package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// authzServer is the real binary in test mode on an ephemeral loopback port with an in-memory store (X38.1). The
// permission matrix tests drive it over HTTP only, as an attacker or a normal client would.
type authzServer struct {
	t      *testing.T
	Base   string
	hc     *http.Client
	stdout *lockedBuf
	Home   string // the server's data directory (its SQLite files)
	Bin    string // the binary this server runs (tests start child processes from it)
	stderr *lockedBuf
	stop   func() // kills the process and waits for it (once)
	term   func() // SIGTERM and waits for the clean exit (killed after 30 seconds)
}

// Stop ends the server now; the data directory stays (R153-01: a test tampers with the files and starts another server on them).
func (s *authzServer) Stop() { s.stop() }

// StopClean asks the server to shut down the way a service manager does (SIGTERM) and waits for it to finish: the shutdown path runs, closers
// and final checkpoints included. The log it wrote is s.stderr.
func (s *authzServer) StopClean() { s.term() }

type authzResp struct {
	Status int
	Header http.Header
	Raw    []byte
	JSON   map[string]any
}

func (r authzResp) Code() string { s, _ := r.JSON["code"].(string); return s }

// startAuthzServer builds (or takes NEBULA_BIN) and starts the binary with the dev tokens and test mode on. Stops with the test.
func startAuthzServer(t *testing.T) *authzServer { return startAuthzServerEnv(t) }

// startAuthzServerEnv is startAuthzServer with extra environment variables (KEY=value) for the binary.
func startAuthzServerEnv(t *testing.T, extra ...string) *authzServer {
	t.Helper()
	return startAuthzServerMode(t, false, extra...)
}

// startRealServer starts the binary the way an operator does: no --dev, no test mode, real sign-in. The first administrator is made through
// the one-time setup token printed on stdout (s.Setup). X25.p16-1 hid for 15 passes because every harness ran in dev and test mode.
func startRealServer(t *testing.T, extra ...string) *authzServer {
	t.Helper()
	return startAuthzServerMode(t, true, extra...)
}

func startAuthzServerMode(t *testing.T, real bool, extra ...string) *authzServer {
	t.Helper()
	return startAuthzServerIn(t, real, "", extra...)
}

// startRealServerAt is startRealServer on an existing data directory (a restart).
func startRealServerAt(t *testing.T, home string, extra ...string) *authzServer {
	t.Helper()
	return startAuthzServerIn(t, true, home, extra...)
}

func startAuthzServerIn(t *testing.T, real bool, home string, extra ...string) *authzServer {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and starts the real binary")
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
	if home == "" {
		home = t.TempDir()
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := l.Addr().String()
	l.Close()
	var stderr, stdout lockedBuf
	args := []string{"serve", "--dev", "--dev-local-only", "--auth", "--auth-tenant", "local", "--auth-insecure-cookies", "--agent-provider", "fake", "--addr", addr, "--home", home, "--extensions", filepath.Join(home, "extensions")}
	env := append(os.Environ(), "NEBULA_TEST_MODE=1", "NEBULA_JOURNEY_MODE=server")
	if real {
		args = []string{"serve", "--auth", "--auth-tenant", "local", "--auth-insecure-cookies", "--agent-provider", "fake", "--addr", addr, "--home", home, "--extensions", filepath.Join(home, "extensions")}
		env = append(os.Environ(), "NEBULA_JOURNEY_MODE=server")
	}
	srv := exec.Command(bin, args...)
	srv.Env = append(env, extra...)
	srv.Stdout, srv.Stderr = &stdout, &stderr
	must(t, srv.Start())
	done := make(chan struct{})
	go func() { _ = srv.Wait(); close(done) }()
	var once sync.Once
	stop := func() { once.Do(func() { _ = srv.Process.Kill(); <-done }) }
	term := func() {
		_ = srv.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(serverReadyWait):
		}
		stop()
	}
	t.Cleanup(func() {
		stop()
		if t.Failed() {
			t.Logf("server log tail:\n%s", tail(stderr.String(), 3000))
		}
	})
	s := &authzServer{t: t, Bin: bin, Base: "http://" + addr, stdout: &stdout, Home: home, stop: stop, term: term, stderr: &stderr, hc: &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	for deadline := time.Now().Add(serverReadyWait); ; time.Sleep(serverReadyPoll) {
		if r, err := http.Get(s.Base + "/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				return s
			}
		}
		select {
		case <-done:
			t.Fatalf("server exited early:\n%s", stderr.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never became healthy within %v:\n%s", serverReadyWait, tail(stderr.String(), 6000))
		}
	}
}

// serverReadyWait is how long every real-process test waits for a server it started to answer /healthz (and to stop on SIGTERM). A start takes a few
// seconds alone but 15 s and more when the box runs the whole suite (flake-28, flake-30: the vault start alone took 16 s at load 30), so the wait is
// sized for a loaded machine: a healthy server ends it at once, only a server that never comes up pays all of it.
const serverReadyWait = 90 * time.Second

// serverReadyPoll is the pause between two asks.
const serverReadyPoll = 100 * time.Millisecond

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// Do sends one request. body is a Go value (JSON), a string (raw) or nil. hdr is key, value pairs.
func (s *authzServer) Do(method, path, token string, body any, hdr ...string) authzResp {
	s.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, err := http.NewRequest(method, s.Base+path, rd)
	must(s.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != "GET" && method != "HEAD" {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		req.Header.Set("Idempotency-Key", hex.EncodeToString(b))
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	r, err := s.hc.Do(req)
	must(s.t, err)
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := authzResp{Status: r.StatusCode, Header: r.Header, Raw: raw}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

// Login returns a test-mode session token for a role (admin, editor, viewer) in a tenant.
func (s *authzServer) Login(role, tenantID string) string {
	s.t.Helper()
	r := s.Do("POST", "/_test/login", "", map[string]string{"role": role, "tenant": tenantID})
	if r.Status != 200 {
		s.t.Fatalf("test login %s/%s: %d %s", role, tenantID, r.Status, r.Raw)
	}
	tok, _ := r.JSON["token"].(string)
	return tok
}

// MintToken makes an API token with exactly the given scopes owned by the caller of by. Returns the secret and the id.
func (s *authzServer) MintToken(by string, scopes ...string) (string, string) {
	s.t.Helper()
	r := s.Do("POST", "/v1/tokens", by, map[string]any{"scopes": scopes, "label": "matrix-" + strings.Join(scopes, "-")})
	if r.Status != 201 {
		s.t.Fatalf("mint token %v: %d %s", scopes, r.Status, r.Raw)
	}
	tok, _ := r.JSON["token"].(string)
	id, _ := r.JSON["id"].(string)
	return tok, id
}

// Setup makes the first administrator through the one-time setup token on stdout and signs in; it returns the session cookie and CSRF token as headers
// for Do. Only on a server from startRealServer.
func (s *authzServer) Setup(username, password string) []string {
	s.t.Helper()
	out := s.stdout.String()
	i := strings.Index(out, `"token":"`)
	if i < 0 {
		s.t.Fatalf("no setup token on stdout: %q", out)
	}
	tok := out[i+len(`"token":"`):]
	tok = tok[:strings.Index(tok, `"`)]
	s.mustStatus(s.t, "first run setup", s.Do("POST", "/auth/setup", "", map[string]string{"token": tok, "username": username, "password": password}), 201)
	return s.SignIn(username, password)
}

// SignIn logs a local user in on a server from startRealServer and returns the session cookie and CSRF token as headers for Do.
func (s *authzServer) SignIn(username, password string) []string {
	s.t.Helper()
	lg := s.Do("POST", "/auth/login", "", map[string]string{"username": username, "password": password})
	s.mustStatus(s.t, "login "+username, lg, 200)
	csrf, _ := lg.JSON["csrfToken"].(string)
	for _, c := range lg.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "nebula_session=") {
			return []string{"Cookie", strings.SplitN(c, ";", 2)[0], "X-CSRF-Token", csrf}
		}
	}
	s.t.Fatalf("no session cookie: %v", lg.Header)
	return nil
}

// AddUser makes another local user with the given roles, as the administrator whose session headers are by, and returns that user's session headers.
func (s *authzServer) AddUser(by []string, username, password string, roles ...string) []string {
	s.t.Helper()
	s.mustStatus(s.t, "create "+username, s.Do("POST", "/v1/auth/users", "", map[string]any{"username": username, "password": password, "roles": roles}, by...), 201)
	return s.SignIn(username, password)
}
