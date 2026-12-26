package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/httpapi"
)

// Identity module (M3): local login, sessions, roles, API tokens, OIDC.
func init() {
	RegisterServeModule(ServeModule{Name: "auth", Flags: func(fs *flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		on := fs.Bool("auth", false, "enable the identity module: local login, sessions, roles, API tokens (data in <db dir>/auth.db)")
		defTenant := fs.String("auth-tenant", envOr("NEBULA_AUTH_TENANT", "default"), "tenant for local login when no --auth-tenant-domain matches; receives the first admin")
		domains := fs.String("auth-tenant-domain", envOr("NEBULA_AUTH_TENANT_DOMAINS", ""), "comma-separated host=tenant pairs: which tenant a login page on that host signs into")
		insecure := fs.Bool("auth-insecure-cookies", false, "drop the Secure cookie flag (plain http on loopback only; implied by --dev)")
		origins := fs.String("auth-trusted-origins", envOr("NEBULA_AUTH_TRUSTED_ORIGINS", ""), "extra comma-separated Origins allowed on cookie-authenticated writes")
		issuer := fs.String("oidc-issuer", envOr("NEBULA_OIDC_ISSUER", ""), "OIDC issuer URL; enables OIDC login (needs --auth)")
		clientID := fs.String("oidc-client-id", envOr("NEBULA_OIDC_CLIENT_ID", ""), "OIDC client id")
		secretFile := fs.String("oidc-client-secret-file", envOr("NEBULA_OIDC_CLIENT_SECRET_FILE", ""), "file (mode 0600) holding the OIDC client secret; omit for a public client")
		redirect := fs.String("oidc-redirect-url", envOr("NEBULA_OIDC_REDIRECT_URL", ""), "absolute URL of <public base>/auth/oidc/callback, as registered at the issuer")
		groups := fs.String("oidc-groups-claim", envOr("NEBULA_OIDC_GROUPS_CLAIM", "groups"), "ID token claim that lists the user's groups")
		tenantClaim := fs.String("oidc-tenant-claim", envOr("NEBULA_OIDC_TENANT_CLAIM", ""), "ID token claim that selects the tenant; logins without it are refused")
		defRole := fs.String("oidc-default-role", envOr("NEBULA_OIDC_DEFAULT_ROLE", "viewer"), "role for new OIDC users (\"-\" for none: only group mappings grant access)")
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if !*on {
				if *issuer != "" {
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
			cfg := auth.Config{DB: db, BasePath: env.BasePath, DefaultTenant: *defTenant, Log: env.Log,
				InsecureCookies: *insecure || env.Dev, TenantDomains: map[string]string{}}
			for _, p := range splitList(*domains) {
				h, t, ok := strings.Cut(p, "=")
				if !ok || h == "" || t == "" {
					return httpapi.Module{}, nil, fmt.Errorf("--auth-tenant-domain: %q is not host=tenant", p)
				}
				cfg.TenantDomains[strings.ToLower(h)] = t
			}
			cfg.TrustedOrigins = splitList(*origins)
			if *issuer != "" {
				oc := &auth.OIDCConfig{Issuer: *issuer, ClientID: *clientID, RedirectURL: *redirect, GroupsClaim: *groups,
					TenantClaim: *tenantClaim, DefaultRole: *defRole}
				if *secretFile != "" {
					if oc.ClientSecret, err = readSecretFile(*secretFile); err != nil {
						return httpapi.Module{}, nil, fmt.Errorf("oidc client secret: %w", err)
					}
				}
				cfg.OIDC = oc
			}
			svc, err := auth.New(cfg)
			if err != nil {
				db.Close()
				return httpapi.Module{}, nil, err
			}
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
