// Package testmode adds a login shortcut for browser tests: POST /_test/login issues a session for a named
// role (admin, editor, viewer) in a named tenant, as a cookie and as a bearer token. It exists so UI tests start
// logged in without clicking through a login page.
//
// Safety, in layers: the module is inert unless NEBULA_TEST_MODE=1 was set (registry key testmode.enabled, which
// only the environment can set); New refuses a listen address that is not a literal loopback IP; every request is
// refused unless it comes from a loopback peer and carries no proxy forwarding header; tokens live in memory only
// and die with the process. When disabled the route does not exist at all (404 like any unknown path).
package testmode

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

const (
	// CookieName carries the session token; it is HttpOnly and SameSite=Strict.
	CookieName = "nebula_test_session"
	// LoginPath is relative to the server base path.
	LoginPath = "/_test/login"
	// LogoutPath ends the test session.
	LogoutPath = "/_test/logout"
)

// Roles maps a test role to the scopes it receives.
var Roles = map[string][]string{
	"admin":  {"admin"},
	"editor": {"read", "write", "query", "agent"},
	"viewer": {"read"},
}

var tenantRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// Options configure the module.
type Options struct {
	Enabled       bool   // NEBULA_TEST_MODE=1
	Addr          string // the listen address the server will bind
	BasePath      string // used for the cookie path
	DefaultTenant string // tenant when the request names none; default "test"
	Log           *slog.Logger
}

// Module is the test login. Use New.
type Module struct {
	opts   Options
	mu     sync.Mutex
	tokens map[string]tenant.Principal
}

// New returns an inert httpapi.Module when test mode is off. When it is on, it fails unless addr is a literal
// loopback IP:port, so a deployment that leaks the variable cannot expose the shortcut.
func New(o Options) (httpapi.Module, error) {
	if !o.Enabled {
		return httpapi.Module{Name: "testmode"}, nil
	}
	if err := CheckLoopbackAddr(o.Addr); err != nil {
		return httpapi.Module{}, fmt.Errorf("NEBULA_TEST_MODE=1 refused: %w", err)
	}
	if o.DefaultTenant == "" {
		o.DefaultTenant = "test"
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	o.Log.Warn("TEST MODE: POST " + LoginPath + " grants any role on loopback; never enable this outside tests")
	m := &Module{opts: o, tokens: map[string]tenant.Principal{}}
	return httpapi.Module{
		Name:           "testmode",
		Authenticators: []httpapi.Authenticator{m},
		Routes: func(mux *http.ServeMux, base string) {
			mux.HandleFunc("POST "+LoginPath, m.login)
			mux.HandleFunc("POST "+LogoutPath, m.logout)
		},
	}, nil
}

// CheckLoopbackAddr accepts only host:port where host is a literal loopback IP. Names such as "localhost" are
// refused because they can resolve elsewhere, and an empty or wildcard host listens on every interface.
func CheckLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q is not host:port", addr)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address %q is not a loopback IP", addr)
	}
	return nil
}

func (m *Module) fromLoopback(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip", "Via"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Authenticate accepts the session cookie or a bearer token issued by login.
func (m *Module) Authenticate(r *http.Request) (tenant.Principal, bool) {
	if !m.fromLoopback(r) {
		return tenant.Principal{}, false
	}
	tok := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		tok = strings.TrimSpace(h[7:])
	} else if c, err := r.Cookie(CookieName); err == nil {
		tok = c.Value
	}
	if tok == "" {
		return tenant.Principal{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.tokens[tok]
	return p, ok
}

type loginReq struct {
	Role   string `json:"role"`
	Tenant string `json:"tenant"`
}

func (m *Module) login(w http.ResponseWriter, r *http.Request) {
	if !m.fromLoopback(r) {
		http.Error(w, "test login is loopback only", http.StatusForbidden)
		return
	}
	var req loginReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "body must be JSON {role, tenant}", http.StatusBadRequest)
		return
	}
	scopes, ok := Roles[req.Role]
	if !ok {
		http.Error(w, "unknown role (admin, editor, viewer)", http.StatusBadRequest)
		return
	}
	if req.Tenant == "" {
		req.Tenant = m.opts.DefaultTenant
	}
	if !tenantRe.MatchString(req.Tenant) {
		http.Error(w, "invalid tenant id", http.StatusBadRequest)
		return
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	p := tenant.Principal{TenantID: req.Tenant, UserID: "test-" + req.Role, Name: "Test " + req.Role,
		Roles: []string{req.Role}, Scopes: append([]string(nil), scopes...), AuthMethod: tenant.AuthSession}
	m.mu.Lock()
	m.tokens[tok] = p
	m.mu.Unlock()
	path := m.opts.BasePath + "/"
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: tok, Path: path, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"token": tok, "tenant": p.TenantID, "user": p.UserID, "role": req.Role, "scopes": p.Scopes})
}

func (m *Module) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		m.mu.Lock()
		delete(m.tokens, c.Value)
		m.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: m.opts.BasePath + "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	w.WriteHeader(http.StatusNoContent)
}
