package svcid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	T "nebula.dev/nebula/core/server/authz/authztest"
	"nebula.dev/nebula/core/server/tenant"
)

type recAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	fail bool
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return context.DeadlineExceeded
	}
	a.rows = append(a.rows, e)
	return nil
}

func (a *recAudit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.rows {
		out = append(out, r.Action+":"+r.Outcome)
	}
	return out
}

func (a *recAudit) count(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return n
}

type env struct {
	t       *testing.T
	svc     *Service
	w       *T.World
	aud     *recAudit
	mu      sync.Mutex
	now     time.Time
	level   string
	stepUp  bool
	creds   bool
	sleeps  []time.Duration
	routes  map[string]bool
	auth    *Authenticator
	people  *people
	noWrite map[string]bool // subjects the caller may not write: kind/id
}

// people is the live directory the binding checks read (the resolver of the workflow module in production).
type people struct {
	mu sync.Mutex
	m  map[string]tenant.Principal
}

func (pp *people) Resolve(_ context.Context, tn, id string) (tenant.Principal, bool, error) {
	pp.mu.Lock()
	defer pp.mu.Unlock()
	p, ok := pp.m[tn+"/"+id]
	return p, ok, nil
}
func (pp *people) set(p tenant.Principal) {
	pp.mu.Lock()
	pp.m[p.TenantID+"/"+p.UserID] = p
	pp.mu.Unlock()
}
func (pp *people) remove(tn, id string) { pp.mu.Lock(); delete(pp.m, tn+"/"+id); pp.mu.Unlock() }

func (e *env) clock() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }
func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func newEnv(t *testing.T, level string) *env {
	t.Helper()
	var st authz.TypeDef
	for _, d := range authz.CoreTypes() {
		if d.Name == authz.ServiceIdentityType {
			st = d
		}
	}
	e := &env{t: t, w: T.NewWorld(t, st), aud: &recAudit{}, now: time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC), level: level,
		routes: map[string]bool{"GET /v1/version": true, "GET /v1/datasources": true}, people: &people{m: map[string]tenant.Principal{}}, noWrite: map[string]bool{}}
	svc, err := Open(t.TempDir(), Options{Authz: e.w.Eng, Audit: e.aud, Now: e.clock,
		Level:              func(context.Context, string) string { return e.level },
		StepUp:             func(context.Context, tenant.Principal) bool { return e.stepUp },
		CredentialsEnabled: func(context.Context) bool { return e.creds },
		Principals:         e.people,
		SubjectWrite: func(_ context.Context, _ tenant.Principal, kind, id string) error {
			if e.noWrite[kind+"/"+id] {
				return apierr.Forbidden("forbidden_resource", "no write", "")
			}
			return nil
		},
		Sleep:     func(_ context.Context, d time.Duration) { e.mu.Lock(); e.sleeps = append(e.sleeps, d); e.mu.Unlock() },
		FailDelay: time.Millisecond * 7})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	e.svc = svc
	e.auth = svc.Authenticator()
	e.auth.SetServiceRoutes(func(p string) bool { return e.routes[p] })
	return e
}

func admin(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"admin"}, Scopes: []string{"read", "write", "query", "admin"}}
}

func viewer(tn, id string) tenant.Principal {
	return tenant.Principal{AuthMethod: tenant.AuthSession, TenantID: tn, UserID: id, Roles: []string{"viewer"}, Scopes: []string{"read"}}
}

func as(p tenant.Principal) context.Context { return tenant.WithPrincipal(context.Background(), p) }

func ds(ids ...string) *[]string { return &ids }

func (e *env) create(p tenant.Principal, name string, scopes []string, d *[]string) *Identity {
	e.t.Helper()
	x, err := e.svc.Create(as(p), CreateRequest{Name: name, Purpose: "nightly report", PurposeKind: "report", Scopes: scopes, Datasources: d})
	if err != nil {
		e.t.Fatalf("create %s: %v", name, err)
	}
	return x
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return apierr.From(err).Code
}

func status(err error) int {
	if err == nil {
		return 0
	}
	return apierr.From(err).Status
}

// call sends a request with a bearer through the authenticator (the Pattern is set like the mux does).
func (e *env) call(tok, pattern, remote string, hdr ...string) (tenant.Principal, bool) {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/version", nil)
	r.Pattern = pattern
	r.RemoteAddr = remote
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	return e.auth.Authenticate(r)
}

func (e *env) issue(p tenant.Principal, id string, now bool) *IssuedCredential {
	e.t.Helper()
	c, err := e.svc.IssueCredential(as(p), id, IssueRequest{Now: now})
	if err != nil {
		e.t.Fatalf("issue: %v", err)
	}
	return c
}

func has(s, sub string) bool { return strings.Contains(s, sub) }

func newReq(tok, pattern, remote string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/version", nil)
	r.Pattern, r.RemoteAddr = pattern, remote
	r.Header.Set("Authorization", "Bearer "+tok)
	return r
}
