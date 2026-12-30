package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/integrations"
)

// Outbound OAuth integrations and webhooks (M6.3). The file name sorts after wire_extstore.go and wire_vault.go on purpose: the module needs the
// audit log and the vault (looked up lazily, at call time).
func init() {
	config.Default.Register(
		config.Key{Name: "integrations.redirect_base", Type: config.String, Flag: "integrations-redirect-base", Env: "NEBULA_INTEGRATIONS_REDIRECT_BASE",
			Description: "Public base URL of this server (for example https://nebula.example.com) that outbound OAuth providers redirect back to; the callback is <base>/integrations/oauth/callback and must be registered with each provider exactly. Empty: authorization code integrations cannot be started. Operator only."},
	)
	RegisterServeModule(ServeModule{Name: "integrations", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := integrations.Options{Log: env.Log, BasePath: env.BasePath}
			o.Vault = func() integrations.Secrets {
				if env.Services != nil && env.Services.Secrets != nil {
					return env.Services.Secrets
				}
				return nil
			}
			if env.Services != nil && env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			if env.Config != nil {
				cf := env.Config
				o.RedirectBase = func() string { return cf.String("integrations.redirect_base") }
				o.NoEffects = func() bool { return noEffects(cf) }
			}
			svc, err := integrations.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			svc.Start()
			if env.Services != nil && env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "integrations", svc.EraseUser)
			}
			return svc.Module(), svc, nil
		}
	}})
}
