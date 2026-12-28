package auth

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type env struct {
	t   *testing.T
	s   *Service
	ts  *httptest.Server
	out *bytes.Buffer
	clk *clock
	cl  *http.Client
}

var fastHash = hashParams{Memory: 64, Time: 1, Threads: 1}

type opts struct {
	base    string
	mutate  func(*Config, string) // receives the server URL
	noSetup bool
}

func newEnv(t *testing.T, o opts) *env {
	t.Helper()
	dir := t.TempDir()
	db, err := OpenDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	e := &env{t: t, out: &bytes.Buffer{}, clk: &clock{t: time.Now()}}
	e.cl = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	e.ts = httptest.NewUnstartedServer(nil)
	url := "http://" + e.ts.Listener.Addr().String()
	cfg := Config{DB: db, BasePath: o.base, DefaultTenant: "acme", InsecureCookies: false, HashParams: &fastHash, Out: e.out, Now: e.clk.Now,
		TenantDomains: map[string]string{"globex.test": "globex"}}
	cfg.Audit = &recAudit{} // access changes need an audit writer (fail closed); a test may replace it
	if o.mutate != nil {
		o.mutate(&cfg, url)
	}
	e.s, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(t.TempDir())
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, BasePath: o.base, Modules: []httpapi.Module{e.s.Module()}}, sp,
		extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	e.ts.Config.Handler = srv
	e.ts.Start()
	t.Cleanup(e.ts.Close)
	return e
}

type resp struct {
	Status  int
	Header  http.Header
	Raw     []byte
	JSON    map[string]any
	Cookies []*http.Cookie
}

type reqOpt func(*http.Request)

func withHeader(k, v string) reqOpt { return func(r *http.Request) { r.Header.Set(k, v) } }
func withHost(h string) reqOpt      { return func(r *http.Request) { r.Host = h } }
func withCookie(n, v string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: n, Value: v}) }
}
func withBearer(tok string) reqOpt { return withHeader("Authorization", "Bearer "+tok) }

func (e *env) do(method, path string, body any, opts ...reqOpt) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for _, o := range opts {
		o(r)
	}
	res, err := e.cl.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := resp{Status: res.StatusCode, Header: res.Header, Raw: raw, Cookies: res.Cookies()}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

func (r resp) cookie(name string) *http.Cookie {
	for _, c := range r.Cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func (r resp) code() string { s, _ := r.JSON["code"].(string); return s }

// bootstrap runs first-run setup and returns the admin password.
const adminPW = "correct horse battery staple"

func (e *env) setup() {
	e.t.Helper()
	tok := e.setupToken()
	r := e.do("POST", e.s.cfg.BasePath+"/auth/setup", map[string]string{"token": tok, "username": "root", "password": adminPW})
	if r.Status != 201 {
		e.t.Fatalf("setup: %d %s", r.Status, r.Raw)
	}
}

func (e *env) setupToken() string {
	e.t.Helper()
	out := e.out.String()
	i := strings.Index(out, `"token":"`)
	if i < 0 {
		e.t.Fatalf("no setup token printed: %q", out)
	}
	rest := out[i+len(`"token":"`):]
	return rest[:strings.Index(rest, `"`)]
}

// session is a logged-in browser.
type session struct {
	cookie, csrf string
}

func (e *env) login(user, pw string, opts ...reqOpt) (session, resp) {
	e.t.Helper()
	r := e.do("POST", e.s.cfg.BasePath+"/auth/login", map[string]string{"username": user, "password": pw}, opts...)
	var s session
	if c := r.cookie(cookieSession); c != nil {
		s.cookie = c.Value
	}
	if r.Status == 200 {
		s.csrf, _ = r.JSON["csrfToken"].(string)
	}
	return s, r
}

func (s session) opts() []reqOpt {
	return []reqOpt{withCookie(cookieSession, s.cookie), withHeader(headerCSRF, s.csrf)}
}

func (e *env) adminSession() session {
	e.t.Helper()
	e.setup()
	s, r := e.login("root", adminPW)
	if r.Status != 200 {
		e.t.Fatalf("login: %d %s", r.Status, r.Raw)
	}
	return s
}

func (e *env) mkUser(admin session, name string, roles ...string) {
	e.t.Helper()
	r := e.do("POST", e.s.cfg.BasePath+"/v1/auth/users", map[string]any{"username": name, "password": "a-long-password-" + name, "roles": roles}, admin.opts()...)
	if r.Status != 201 {
		e.t.Fatalf("create user %s: %d %s", name, r.Status, r.Raw)
	}
}
