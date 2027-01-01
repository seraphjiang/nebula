package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/sbx"
	"nebula.dev/nebula/core/server/viz"
)

// Visualizations (X28.2a, ADR 0002): the per tenant list of visualization types and the switches that turn a pack or a
// single type off. The state lives in two tenant overridable config keys, so it persists per tenant with the rest of the
// tenant settings. The file name sorts after wire_extstore.go on purpose (it needs the audit log).
func init() {
	config.Default.Register(
		config.Key{Name: viz.KeyDisabledTypes, Type: config.List, Tenant: true, Hot: true,
			Description: "Visualization type ids an admin turned off for the tenant (ADR 0002). Saved dashboards keep the panels; they show the fallback until the type is turned back on. Change it with setVisualizationState."},
		config.Key{Name: viz.KeyDisabledPacks, Type: config.List, Tenant: true, Hot: true,
			Description: "Extension ids whose visualization types an admin turned off for the tenant as a pack. Change it with setVisualizationPackState."},
		config.Key{Name: viz.KeyAllowInRealmPacks, Type: config.Bool, Default: false, Env: "NEBULA_VIZ_ALLOW_IN_REALM_PACKS",
			Description: "DEVELOPMENT AND TEST ONLY (R44-01, S-008). Since X32.2 packs that are not first-party run in the sandboxed frame runtime (viz.sandbox, on by default) and need no switch. This key is the explicit old behaviour: mount them in the application realm with the full session of the person using them, for debugging a pack or testing the realm path. It wins over the sandbox for every pack while it is on. The server refuses to start with it on unless --dev or test mode is on, and logs a warning when it is on."},
		config.Key{Name: "viz.sandbox", Type: config.Bool, Default: true, Env: "NEBULA_VIZ_SANDBOX",
			Description: "Run visualization packs that are not first-party in the sandboxed frame runtime (X32.2, ADR 0002 section 15): an iframe with an opaque origin, its own strict CSP and a message bridge, no network, no cookies, no access to the page or to other panels. On by default. Off blocks every third-party pack again (fail closed). Needs a restart."},
		config.Key{Name: "viz.sandbox_origin", Type: config.String, Env: "NEBULA_VIZ_SANDBOX_ORIGIN",
			Description: "PRODUCTION: the origin (scheme://host[:port]) the sandbox frame document is loaded from, on a different registrable domain than the shell (for example https://nebula-sbx.example.net for https://nebula.example.com), served by this same binary through the reverse proxy (it answers GET /_sbx/frame/<rev>/frame.html and needs no cookie). Needs viz.sandbox_shell_origin. Empty means the shell's own origin: the frame is still an opaque origin but shares the site, so the browser gives no separate process (fine for development, the server logs a warning outside --dev). A value that shares a registrable domain with the shell origin is refused outside --dev. Needs a restart."},
		config.Key{Name: "viz.sandbox_shell_origin", Type: config.String, Env: "NEBULA_VIZ_SANDBOX_SHELL_ORIGIN",
			Description: "The origin of the shell page (scheme://host[:port]); the only origin allowed to put the sandbox frame in a frame (frame-ancestors). Required with viz.sandbox_origin."},
		config.Key{Name: "ext.token_key", Type: config.String, Secret: true, Env: "NEBULA_EXT_TOKEN_KEY",
			Description: "Secret (at least 32 characters) that signs extension-bound capability tokens (X32.2). Empty uses a random key per process, which is right for one node: tokens then do not survive a restart (the shell asks for a new one). Set the same value on every node of a multi node deployment."},
	)
	RegisterServeModule(ServeModule{Name: "viz", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Ext == nil || env.Config == nil { // tests that build ServeEnv by hand
				return httpapi.Module{Name: "viz"}, nil, nil
			}
			o := viz.Options{Source: env.Ext, Settings: configSettings{env.Config}}
			if env.Config.Bool(viz.KeyAllowInRealmPacks) {
				if !env.Dev && !env.Config.Bool("testmode.enabled") {
					return httpapi.Module{}, nil, fmt.Errorf("%s is a development and test setting and this server was not started with --dev (S-008): it lets any visualization pack run with the full session of the person using it. Unset it; first-party packs need no setting", viz.KeyAllowInRealmPacks)
				}
				if env.Log != nil {
					env.Log.Warn(viz.KeyAllowInRealmPacks + " is on: visualization packs that are not first-party run in the application realm with the full session of the person using them. Development and tests only.")
				}
				o.AllowInRealmPacks = func() bool { return env.Config.Bool(viz.KeyAllowInRealmPacks) }
			}
			if env.Services != nil {
				o.Audit = env.Services.Audit
			}
			if env.Log != nil {
				o.Log = func(msg string, args ...any) { env.Log.Warn(msg, args...) }
			}
			mod := httpapi.Module{}
			if env.Config.Bool("viz.sandbox") {
				sb, err := sandboxService(env)
				if err != nil {
					return httpapi.Module{}, nil, err
				}
				o.Sandbox = func() *viz.Sandbox {
					i := sb.Info()
					return &viz.Sandbox{FrameURL: i.FrameURL, Rev: i.Rev, SeparateSite: i.SeparateSite}
				}
				mod = sb.Module()
			} else {
				mod = sbx.New(sbx.Config{Off: true}, nil, nil, nil).Module()
				if env.Log != nil {
					env.Log.Warn("viz.sandbox is off: visualization packs that are not first-party are blocked")
				}
			}
			svc := viz.New(o)
			// One hook on every path (R41-03): local installs here, upload review, install, update, approve and rollback in the store.
			env.Ext.OnInstallCheck(svc.CheckInstall)
			if env.Services != nil && env.Services.ExtStore != nil {
				env.Services.ExtStore.OnInstallCheck(svc.CheckInstall)
				env.Services.ExtStore.OnInstallCheck(env.Ext.CheckSurfaceClash) // R184-01: the same clash rule for an uploaded or stored package
				env.Services.ExtStore.OnInstallHold(env.Ext.ClaimSurfaces)      // R186-04: a real install holds its claim until it ends
			}
			vm := svc.Module()
			if mod.Name != "" { // merge the sandbox module: its handler, authenticator, frame route and shell frame-src hook
				for k, h := range mod.Handlers {
					vm.Handlers[k] = h
				}
				vm.Authenticators = append(vm.Authenticators, mod.Authenticators...)
				vm.FrameSrc = mod.FrameSrc
				if mod.Routes != nil {
					routes := vm.Routes
					vm.Routes = func(mux *http.ServeMux, base string) {
						if routes != nil {
							routes(mux, base)
						}
						mod.Routes(mux, base)
					}
				}
			}
			return vm, nil, nil
		}
	}})
}

// sandboxService builds the frame host and the token minter from the configuration (X32.2). Outside --dev a frame origin that shares a registrable
// domain with the shell is refused (R43-07), and a missing frame origin is logged: the sandbox still works, the browser just cannot isolate it in its own process.
func sandboxService(env ServeEnv) (*sbx.Service, error) {
	origin, err := sbx.NormalizeOrigin(env.Config.String("viz.sandbox_origin"))
	if err != nil {
		return nil, fmt.Errorf("viz.sandbox_origin: %w", err)
	}
	shellOrigin, err := sbx.NormalizeOrigin(env.Config.String("viz.sandbox_shell_origin"))
	if err != nil {
		return nil, fmt.Errorf("viz.sandbox_shell_origin: %w", err)
	}
	if origin != "" {
		if shellOrigin == "" {
			return nil, fmt.Errorf("viz.sandbox_origin needs viz.sandbox_shell_origin (the origin allowed to frame the sandbox document)")
		}
		if !env.Dev && !env.Config.Bool("testmode.enabled") && sbx.SameSite(origin, shellOrigin) {
			return nil, fmt.Errorf("viz.sandbox_origin %s shares a registrable domain with the shell origin %s (R43-07): cookies and the browser process would be shared. Use another domain, or --dev", origin, shellOrigin)
		}
		if env.Log != nil {
			env.Log.Info("sandbox frames load from a separate origin", "origin", origin, "sameSite", sbx.SameSite(origin, shellOrigin))
		}
	} else if !env.Dev && !env.Config.Bool("testmode.enabled") && env.Log != nil {
		env.Log.Warn("viz.sandbox_origin is not set: sandboxed visualization packs run in an opaque origin on the shell's own site. Set it to another domain in production (docs/ISOLATION.md).")
	}
	var g sbx.Guard
	if env.Ext != nil {
		g = env.Ext
	}
	var a sbx.Recorder
	if env.Services != nil && env.Services.Audit != nil {
		a = env.Services.Audit
	}
	key := []byte(string(env.Config.Secret("ext.token_key")))
	if err := sbx.ValidateKey(key); err != nil {
		return nil, err
	}
	return sbx.New(sbx.Config{BasePath: env.BasePath, Origin: origin, ShellOrigin: shellOrigin}, key, g, a), nil
}

// configSettings keeps the per tenant lists in the config system (tenant overrides, audited as config.set).
type configSettings struct{ c *config.Config }

func (s configSettings) Disabled(ctx context.Context, key string) []string {
	return s.c.For(ctx).List(key)
}

func (s configSettings) Set(ctx context.Context, key string, ids []string) error {
	if len(ids) == 0 {
		_, err := s.c.PatchTenant(ctx, config.Patch{Unset: []string{key}}, false)
		return err
	}
	_, err := s.c.PatchTenant(ctx, config.Patch{Set: map[string]any{key: ids}}, false)
	return err
}
