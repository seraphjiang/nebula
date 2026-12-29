package integrations

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

type memVault struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (v *memVault) key(ctx context.Context, name string) string {
	t, _ := tenant.ID(ctx)
	return t + "|" + name
}
func (v *memVault) Put(ctx context.Context, name string, vals map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil {
		v.m = map[string]map[string]string{}
	}
	c := map[string]string{}
	for k, x := range vals {
		c[k] = x
	}
	v.m[v.key(ctx, name)] = c
	return nil
}
func (v *memVault) Get(ctx context.Context, name string) (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	m, ok := v.m[v.key(ctx, name)]
	if !ok {
		return nil, os.ErrNotExist
	}
	c := map[string]string{}
	for k, x := range m {
		c[k] = x
	}
	return c, nil
}
func (v *memVault) Delete(ctx context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, v.key(ctx, name))
	return nil
}

type memAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
}

func (a *memAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = append(a.rows, e)
	return nil
}
func (a *memAudit) all() []audit.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]audit.Entry(nil), a.rows...)
}
func (a *memAudit) actions(action string) []audit.Entry {
	var out []audit.Entry
	for _, r := range a.all() {
		if r.Action == action {
			out = append(out, r)
		}
	}
	return out
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t     *testing.T
	ts    *httptest.Server
	svc   *Service
	vault *memVault
	aud   *memAudit
	clk   *clock
}

type opt func(*Options)

func newEnv(t *testing.T, opts ...opt) *env {
	t.Helper()
	extDir := t.TempDir()
	d := filepath.Join(extDir, "plain")
	_ = os.MkdirAll(filepath.Join(d, "web"), 0o755)
	_ = os.WriteFile(filepath.Join(d, "nebula.json"), []byte(`{"id":"t.plain","name":"Plain","version":"1.0.0","engines":{"nebula":"^0.1.0"},"web":{"entry":"web/index.js"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(d, "web", "index.js"), []byte("export default {}"), 0o644)
	cat, errs := manifest.Scan(extDir)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	ext := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	e := &env{t: t, vault: &memVault{}, aud: &memAudit{}, clk: &clock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}}
	o := Options{Vault: func() Secrets { return e.vault }, Audit: e.aud, Now: e.clk.Now, AllowHTTP: true,
		HTTP: func() *http.Client {
			return netguard.NewClient(netguard.Options{AllowLoopback: true, Timeout: 5 * time.Second})
		},
		RedirectBase: func() string { return "https://nebula.example.com" }, BasePath: "",
		Backoff: []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}, MaxAttempts: 4}
	for _, f := range opts {
		f(&o)
	}
	svc, err := Open(t.TempDir(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	e.svc = svc
	pr := func(tn, u string, roles []string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: tn, UserID: u, Roles: roles, Scopes: scopes}
	}
	auth := httpapi.TokenAuth{
		"admin-a": pr("A", "adm", []string{"admin"}, "admin"),
		"user-a":  pr("A", "u1", []string{"analyst"}, "read", "query", "agent"),
		"admin-b": pr("B", "admb", []string{"admin"}, "admin"),
	}
	srv, err := httpapi.New(httpapi.Config{Version: "test", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{svc.Module()}}, sp, ext, cat)
	if err != nil {
		t.Fatal(err)
	}
	e.ts = httptest.NewServer(srv)
	t.Cleanup(e.ts.Close)
	return e
}

type resp struct {
	Status int
	Raw    []byte
	JSON   map[string]any
	Header http.Header
}

func (e *env) do(method, path, token string, body any) resp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer r.Body.Close()
	raw, _ := io.ReadAll(r.Body)
	out := resp{Status: r.StatusCode, Raw: raw, Header: r.Header}
	_ = json.Unmarshal(raw, &out.JSON)
	return out
}

func (e *env) want(r resp, status int, code string) resp {
	e.t.Helper()
	if r.Status != status {
		e.t.Fatalf("status %d want %d: %s", r.Status, status, r.Raw)
	}
	if code != "" && r.JSON["code"] != code {
		e.t.Fatalf("code %v want %s: %s", r.JSON["code"], code, r.Raw)
	}
	return r
}

// ctxFor builds the context of a signed-in person for the internal Token call.
func ctxFor(tn, user string, roles ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: user, Roles: roles, Scopes: []string{"read"}})
}

// provider is a fake OAuth provider: an authorize page is not needed, the test reads the URL the server built.
type provider struct {
	*httptest.Server
	mu          sync.Mutex
	challenge   string // from the authorize URL the test captured
	code        string
	grants      []string
	access      int
	expiresIn   int
	failRefresh bool
	seenSecret  string
	hold        chan struct{} // set: a request waits here until it is closed
	entered     chan struct{}
}

func newProvider(t *testing.T) *provider {
	p := &provider{code: "code-1", expiresIn: 3600}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := p.hold; h != nil {
			p.entered <- struct{}{}
			<-h
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		_ = r.ParseForm()
		g := r.PostForm.Get("grant_type")
		p.grants = append(p.grants, g)
		p.seenSecret = r.PostForm.Get("client_secret")
		deny := func() {
			http.Error(w, `{"error":"invalid_grant","error_description":"echo PROVIDER-SECRET-TEXT"}`, 400)
		}
		switch g {
		case "authorization_code":
			if r.PostForm.Get("code") != p.code || r.PostForm.Get("redirect_uri") != "https://nebula.example.com/integrations/oauth/callback" ||
				pkce(r.PostForm.Get("code_verifier")) != p.challenge {
				deny()
				return
			}
		case "refresh_token":
			if p.failRefresh || !strings.HasPrefix(r.PostForm.Get("refresh_token"), "RT-") {
				deny()
				return
			}
		case "client_credentials":
		default:
			deny()
			return
		}
		p.access++
		out := map[string]any{"access_token": "AT-secret-" + string(rune('0'+p.access)), "token_type": "Bearer", "expires_in": p.expiresIn}
		if g != "client_credentials" {
			out["refresh_token"] = "RT-secret-" + string(rune('0'+p.access))
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *provider) grantList() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.grants...)
}

func (e *env) putInt(token, name string, in map[string]any) resp {
	return e.do("PUT", "/v1/integrations/"+name, token, in)
}

func authInput(p *provider) map[string]any {
	return map[string]any{"flow": "authorization_code", "authUrl": p.URL + "/authorize", "tokenUrl": p.URL + "/token", "clientId": "cid",
		"clientSecret": "client-secret-VALUE-1234", "scopes": []string{"read", "write"}, "allowedRoles": []string{"analyst"}}
}

// authorize starts the flow and returns the state and the challenge from the URL the server built.
func (e *env) authorize(name string, p *provider) (state string) {
	e.t.Helper()
	r := e.want(e.do("POST", "/v1/integrations/"+name+"/authorize", "admin-a", nil), 200, "")
	u, err := url.Parse(r.JSON["authorizeUrl"].(string))
	if err != nil {
		e.t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || q.Get("client_id") != "cid" ||
		q.Get("redirect_uri") != "https://nebula.example.com/integrations/oauth/callback" || q.Get("scope") != "read write" {
		e.t.Fatalf("authorize url: %s", u)
	}
	p.mu.Lock()
	p.challenge = q.Get("code_challenge")
	p.mu.Unlock()
	return q.Get("state")
}

func (e *env) callback(state, code string, extra ...string) resp {
	q := url.Values{"state": {state}, "code": {code}}
	for i := 0; i+1 < len(extra); i += 2 {
		q.Set(extra[i], extra[i+1])
	}
	return e.do("GET", "/integrations/oauth/callback?"+q.Encode(), "", nil)
}
