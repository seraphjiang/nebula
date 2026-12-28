package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
)

// Identity module (M3): local login, sessions, roles, API tokens, OIDC.
func init() {
	config.Default.Register(
		config.Key{Name: "identity.enabled", Type: config.Bool, Flag: "auth",
			Description: "Enable the identity module: local login, sessions, roles, API tokens (data in <db dir>/auth.db). Works together with trusted-proxy auth."},
		config.Key{Name: "identity.tenant", Type: config.String, Flag: "auth-tenant", Env: "NEBULA_AUTH_TENANT", Default: "default",
			Description: "Tenant for local login when no identity.tenant_domains entry matches; receives the first admin."},
		config.Key{Name: "identity.tenant_domains", Type: config.Map, Flag: "auth-tenant-domain", Env: "NEBULA_AUTH_TENANT_DOMAINS",
			Description: "host=tenant pairs: which tenant a login page on that host signs into."},
		config.Key{Name: "identity.insecure_cookies", Type: config.Bool, Flag: "auth-insecure-cookies",
			Description: "Drop the Secure cookie flag (plain http on loopback only; implied by server.dev)."},
		config.Key{Name: "identity.token_max_ttl", Type: config.Duration, Default: 90 * 24 * time.Hour, Min: ptr(int64(60)), Max: ptr(int64(366 * 86400)), Hot: true,
			Tenant: true, TenantBound: "max",
			Description: "Longest lifetime an API token may be created or rotated with (POST /v1/tokens). A tenant may lower it for itself, never raise it."},
		config.Key{Name: "identity.external_token_ttl", Type: config.Duration, Default: 24 * time.Hour, Min: ptr(int64(60)), Max: ptr(int64(366 * 86400)),
			Description: "For users who sign in through an identity provider (OIDC or trusted proxy): the longest lifetime of their API tokens, and how long a token keeps working after the provider last vouched for its owner (a login or proxied request). Deprovisioning at the provider therefore takes effect within this window."},
		config.Key{Name: "identity.token_rate", Type: config.Int, Default: 10, Min: ptr(int64(1)), Max: ptr(int64(10000)),
			Description: "API tokens one user may create or rotate per minute."},
		config.Key{Name: "identity.token_max_active", Type: config.Int, Default: 100, Min: ptr(int64(1)), Max: ptr(int64(100000)),
			Description: "Active (unrevoked, unexpired) API tokens one user may hold."},
		config.Key{Name: "identity.trusted_origins", Type: config.List, Flag: "auth-trusted-origins", Env: "NEBULA_AUTH_TRUSTED_ORIGINS",
			Description: "Extra Origins allowed on cookie-authenticated writes, as scheme://host."},
		config.Key{Name: "oauth.enabled", Type: config.Bool, Flag: "oauth",
			Description: "Serve the OAuth 2.1 authorization server for MCP clients (authorization code with PKCE, dynamic client registration). Needs identity.enabled and oauth.issuer."},
		config.Key{Name: "oauth.issuer", Type: config.String, Flag: "oauth-issuer", Env: "NEBULA_OAUTH_ISSUER",
			Description: "Public base URL of this deployment including the base path, for example https://<public-host>/<proxy-prefix>. Advertised in the OAuth metadata; never taken from the request."},
		config.Key{Name: "oauth.token_ttl", Type: config.Duration, Flag: "oauth-token-ttl", Default: time.Hour, Hot: true, Min: ptr(int64(60)), Max: ptr(int64(7 * 24 * 3600)),
			Description: "Lifetime of access tokens issued through OAuth."},
		config.Key{Name: "oauth.max_clients", Type: config.Int, Default: 1000, Hot: true, Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Cap on dynamically registered OAuth clients (registration is open to anyone who can reach the server)."},
		config.Key{Name: "oauth.allowed_schemes", Type: config.List, Env: "NEBULA_OAUTH_ALLOWED_SCHEMES",
			Description: "Private-use URI schemes native MCP clients may use as redirect URIs (besides https and loopback http); empty allows none."},
		config.Key{Name: "oidc.issuer", Type: config.String, Flag: "oidc-issuer", Env: "NEBULA_OIDC_ISSUER",
			Description: "OIDC issuer URL; enables OIDC login (needs identity.enabled)."},
		config.Key{Name: "oidc.client_id", Type: config.String, Flag: "oidc-client-id", Env: "NEBULA_OIDC_CLIENT_ID",
			Description: "OIDC client id."},
		config.Key{Name: "oidc.client_secret_file", Type: config.String, Flag: "oidc-client-secret-file", Env: "NEBULA_OIDC_CLIENT_SECRET_FILE",
			Description: "File (mode 0600) holding the OIDC client secret; omit for a public client."},
		config.Key{Name: "oidc.redirect_url", Type: config.String, Flag: "oidc-redirect-url", Env: "NEBULA_OIDC_REDIRECT_URL",
			Description: "Absolute URL of <public base>/auth/oidc/callback, as registered at the issuer."},
		config.Key{Name: "oidc.groups_claim", Type: config.String, Flag: "oidc-groups-claim", Env: "NEBULA_OIDC_GROUPS_CLAIM", Default: "groups",
			Description: "ID token claim that lists the user's groups."},
		config.Key{Name: "oidc.tenant_claim", Type: config.String, Flag: "oidc-tenant-claim", Env: "NEBULA_OIDC_TENANT_CLAIM",
			Description: "ID token claim that selects the tenant; logins without it are refused."},
		config.Key{Name: "oidc.default_role", Type: config.String, Flag: "oidc-default-role", Env: "NEBULA_OIDC_DEFAULT_ROLE", Default: "viewer",
			Description: "Role for new OIDC users (\"-\" for none: only group mappings grant access)."},
	)
	RegisterServeModule(ServeModule{Name: "auth", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			c := env.Config
			issuer := c.String("oidc.issuer")
			if !c.Bool("identity.enabled") {
				if issuer != "" {
					return httpapi.Module{}, nil, errors.New("--oidc-issuer needs --auth")
				}
				return httpapi.Module{Name: "auth"}, nil, nil
			}
			db, err := auth.OpenDB(env.DBDir)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.DBDir == "" {
				env.Log.Warn("auth: no --db, users and sessions live in memory and are lost on restart")
			}
			cfg := auth.Config{DB: db, BasePath: env.BasePath, DefaultTenant: c.String("identity.tenant"), Log: env.Log,
				InsecureCookies: c.Bool("identity.insecure_cookies") || env.Dev, TenantDomains: map[string]string{}}
			for h, t := range c.Map("identity.tenant_domains") {
				if h == "" || t == "" {
					return httpapi.Module{}, nil, fmt.Errorf("--auth-tenant-domain: %q is not host=tenant", h+"="+t)
				}
				cfg.TenantDomains[strings.ToLower(h)] = t
			}
			cfg.TrustedOrigins = c.List("identity.trusted_origins")
			cfg.TokenMaxTTL, cfg.TokenRate, cfg.TokenMaxActive = c.Duration("identity.token_max_ttl"), int(c.Int("identity.token_rate")), int(c.Int("identity.token_max_active"))
			cfg.ExternalTokenTTL = c.Duration("identity.external_token_ttl")
			cfg.TokenMaxTTLFor = func(ctx context.Context) time.Duration { return c.For(ctx).Duration("identity.token_max_ttl") }
			if env.Services != nil {
				cfg.Audit = lazyAudit{env.Services} // the audit log is opened by a later module
			}
			if issuer != "" {
				oc := &auth.OIDCConfig{Issuer: issuer, ClientID: c.String("oidc.client_id"), RedirectURL: c.String("oidc.redirect_url"),
					GroupsClaim: c.String("oidc.groups_claim"), TenantClaim: c.String("oidc.tenant_claim"), DefaultRole: c.String("oidc.default_role")}
				if secretFile := c.String("oidc.client_secret_file"); secretFile != "" {
					if oc.ClientSecret, err = readSecretFile(secretFile); err != nil {
						return httpapi.Module{}, nil, fmt.Errorf("oidc client secret: %w", err)
					}
				}
				cfg.OIDC = oc
			}
			if c.Bool("oauth.enabled") {
				cfg.OAuth = &auth.OAuthConfig{Issuer: c.String("oauth.issuer"), MaxClients: int(c.Int("oauth.max_clients")),
					AllowedSchemes: c.List("oauth.allowed_schemes"), TokenTTL: func() time.Duration { return c.Duration("oauth.token_ttl") }}
			}
			svc, err := auth.New(cfg)
			if err != nil {
				db.Close()
				return httpapi.Module{}, nil, err
			}
			if env.ProxyAuth != nil {
				svc.AddAuthenticator(env.ProxyAuth)    // proxied users can approve OAuth consents too
				env.ProxyAuth.WithMapper(svc.MapProxy) // proxied identities become stored users with roles
				env.Log.Info("auth: trusted-proxy identities are mapped to identity module users")
			}
			if env.Services != nil {
				env.Services.Identity = svc
			}
			hooks.resourceMetadata = svc.ResourceMetadataURL()
			return svc.Module(), db, nil
		}
	}})
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// lazyAudit forwards to the audit log once the extension store module has opened it.
type lazyAudit struct{ s *Services }

func (l lazyAudit) Record(ctx context.Context, e audit.Entry) error {
	if l.s.Audit == nil {
		return nil
	}
	return l.s.Audit.Record(ctx, e)
}
