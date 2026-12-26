package httpapi

import (
	"crypto/subtle"
	"fmt"
	"net/http"

	"nebula.dev/nebula/core/server/tenant"
)

// Headers used between a trusted reverse proxy (for example the host-app gateway) and Nebula.
const (
	HeaderProxySecret = "X-Nebula-Proxy-Secret"
	HeaderUser        = "X-Forwarded-User"
)

// ProxyAuth trusts identity supplied by a reverse proxy that has already authenticated the user upstream
// (for example an ALB with OIDC). It only believes requests carrying the shared secret, so Nebula must also
// listen on loopback or a private network only. The secret proves "this came through my proxy", not who the user is.
type ProxyAuth struct {
	secret []byte
	tenant string
	admins map[string]bool // nil means everyone the proxy lets through is an admin (test sites only)
}

// NewProxyAuth builds the authenticator. The secret must be long enough to be unguessable.
func NewProxyAuth(secret, tenantID string, admins []string) (*ProxyAuth, error) {
	if len(secret) < 32 {
		return nil, fmt.Errorf("proxy secret must be at least 32 characters (got %d)", len(secret))
	}
	if tenantID == "" {
		return nil, fmt.Errorf("proxy auth needs a tenant id")
	}
	p := &ProxyAuth{secret: []byte(secret), tenant: tenantID}
	if len(admins) > 0 {
		p.admins = map[string]bool{}
		for _, a := range admins {
			p.admins[a] = true
		}
	}
	return p, nil
}

// EveryoneIsAdmin reports whether no admin allowlist is configured.
func (p *ProxyAuth) EveryoneIsAdmin() bool { return p.admins == nil }

func (p *ProxyAuth) Authenticate(r *http.Request) (tenant.Principal, bool) {
	got := r.Header.Get(HeaderProxySecret)
	if got == "" || subtle.ConstantTimeCompare([]byte(got), p.secret) != 1 {
		return tenant.Principal{}, false
	}
	user := r.Header.Get(HeaderUser)
	if user == "" || len(user) > 256 {
		return tenant.Principal{}, false
	}
	if p.admins == nil || p.admins[user] {
		return tenant.Principal{TenantID: p.tenant, UserID: user, Name: user, Roles: []string{"admin"}, Scopes: []string{"admin"}}, true
	}
	return tenant.Principal{TenantID: p.tenant, UserID: user, Name: user, Roles: []string{"user"}, Scopes: []string{"read", "query", "agent"}}, true
}
