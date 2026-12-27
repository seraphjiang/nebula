package httpapi

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"nebula.dev/nebula/core/server/tenant"
)

// Headers used between a trusted reverse proxy (for example the host-app gateway) and Nebula.
const (
	HeaderProxySecret = "X-Nebula-Proxy-Secret"
	HeaderUser        = "X-Forwarded-User"
	// HeaderGroups optionally carries the user's groups (comma separated), set by the proxy after it dropped any
	// client supplied copy. With the identity module they feed the group to role mappings.
	HeaderGroups = "X-Forwarded-Groups"
)

// ProxyIdentity is what the trusted proxy vouched for, handed to a ProxyMapper.
type ProxyIdentity struct {
	Subject string   // stable identity (the forwarded user, or the signed token subject)
	Display string   // human readable name (email when known)
	Groups  []string // from HeaderGroups
	Admin   bool     // listed in the admin allowlist
}

// ProxyMapper turns the proxy principal into the principal of a stored user (the identity module). Returning false
// refuses the request, for example because the user is disabled.
type ProxyMapper func(ctx context.Context, base tenant.Principal, id ProxyIdentity) (tenant.Principal, bool)

// ProxyAuth trusts identity supplied by a reverse proxy that has already authenticated the user upstream
// (for example an ALB with OIDC). It only believes requests carrying the shared secret, so Nebula must also
// listen on loopback or a private network only. The secret proves "this came through my proxy", not who the user is.
type ProxyAuth struct {
	secret []byte
	tenant string
	admins map[string]bool // allowlist of identities that are admins; empty means nobody is admin
	devAll bool            // --dev only: with no allowlist, everyone the proxy lets through is an admin
	alb    *ALBVerifier    // optional: also require a valid signed load balancer token
	mapper ProxyMapper     // optional: maps the proxy identity onto an identity module user
	log    *slog.Logger
}

// WithALB makes the authenticator require a valid, pinned load balancer token. The identity then comes from
// the signed token, and the forwarded user header must agree with it, so a forged header is not enough even if
// someone can reach the proxy's port directly.
func (p *ProxyAuth) WithALB(v *ALBVerifier, log *slog.Logger) *ProxyAuth {
	p.alb, p.log = v, log
	return p
}

// WithMapper makes the authenticator hand every accepted identity to the identity module, which provisions a user
// for it and merges roles from the admin allowlist, stored roles and group mappings. Set it before serving.
func (p *ProxyAuth) WithMapper(m ProxyMapper) *ProxyAuth { p.mapper = m; return p }

func (p *ProxyAuth) reject(reason string, err error) (tenant.Principal, bool) {
	if p.log != nil {
		p.log.Warn("proxy auth rejected", "reason", reason, "err", fmt.Sprint(err))
	}
	return tenant.Principal{}, false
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

// DevEveryoneAdmin makes an empty allowlist mean "everyone is admin". Only for --dev. Without it an empty
// allowlist means nobody is admin (H6): everyone the proxy lets through is a plain user.
func (p *ProxyAuth) DevEveryoneAdmin() *ProxyAuth { p.devAll = true; return p }

// EveryoneIsAdmin reports whether every proxied user is an admin (dev mode with no allowlist).
func (p *ProxyAuth) EveryoneIsAdmin() bool { return p.devAll && len(p.admins) == 0 }

// NoAdmins reports whether nobody can be admin (empty allowlist outside dev mode).
func (p *ProxyAuth) NoAdmins() bool { return !p.devAll && len(p.admins) == 0 }

func (p *ProxyAuth) isAdmin(ids ...string) bool {
	if p.EveryoneIsAdmin() {
		return true
	}
	for _, id := range ids {
		if id != "" && p.admins[id] {
			return true
		}
	}
	return false
}

func (p *ProxyAuth) principal(user, display string, admin bool) tenant.Principal {
	if admin {
		return tenant.Principal{TenantID: p.tenant, UserID: user, Name: display, Roles: []string{"admin"}, Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	}
	return tenant.Principal{TenantID: p.tenant, UserID: user, Name: display, Roles: []string{"user"}, Scopes: []string{"read", "query", "agent"}, AuthMethod: tenant.AuthSession}
}

func (p *ProxyAuth) Authenticate(r *http.Request) (tenant.Principal, bool) {
	got := r.Header.Get(HeaderProxySecret)
	if got == "" || subtle.ConstantTimeCompare([]byte(got), p.secret) != 1 {
		return tenant.Principal{}, false
	}
	user := r.Header.Get(HeaderUser)
	if user == "" || len(user) > 256 {
		return tenant.Principal{}, false
	}
	display := user
	if p.alb != nil {
		tok := r.Header.Get(HeaderALBData)
		if tok == "" {
			return p.reject("missing "+HeaderALBData, nil)
		}
		id, err := p.alb.Verify(r.Context(), tok)
		if err != nil {
			return p.reject("token verification failed", err)
		}
		if id.Subject != user {
			return p.reject("forwarded user does not match the signed token", nil)
		}
		if id.Email != "" {
			display = id.Email
		}
		return p.finish(r, id.Subject, display, p.isAdmin(id.Email, id.Subject))
	}
	return p.finish(r, user, display, p.isAdmin(user))
}

func (p *ProxyAuth) finish(r *http.Request, subject, display string, admin bool) (tenant.Principal, bool) {
	base := p.principal(subject, display, admin)
	if p.mapper == nil {
		return base, true
	}
	var groups []string
	if h := r.Header.Get(HeaderGroups); h != "" && len(h) <= 4096 {
		for _, g := range strings.Split(h, ",") {
			if g = strings.TrimSpace(g); g != "" && len(g) <= 256 {
				groups = append(groups, g)
			}
		}
		if len(groups) > 100 {
			groups = groups[:100]
		}
	}
	return p.mapper(r.Context(), base, ProxyIdentity{Subject: subject, Display: display, Groups: groups, Admin: admin})
}
