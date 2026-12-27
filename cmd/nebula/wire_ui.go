package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"regexp"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
)

var themeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// UI settings (M2e): which theme the shell loads and whether the browser automation API (window.nebula.commands and
// window.nebula.page) is active. Both are reported to the shell by /v1/boot, per tenant.
func init() {
	config.Default.Register(
		config.Key{Name: "ui.theme", Type: config.String, Default: "nebula", Hot: true, Tenant: true,
			Validate: func(v any) error {
				if s, _ := v.(string); !themeName.MatchString(s) {
					return fmt.Errorf("theme names are lowercase letters, digits and dashes (max 32)")
				}
				return nil
			},
			Description: "Name of the shell theme (a file under the shell's themes directory; the build ships nebula and paper). A user can still switch at runtime; an unknown name falls back to nebula."},
		config.Key{Name: "ui.automation.enabled", Type: config.Bool, Env: "NEBULA_UI_AUTOMATION", Hot: true, Tenant: true,
			Description: "Allow scripted control of the UI through window.nebula.commands and window.nebula.page (Playwright, browser MCP, the in-app agent). When unset it is on with server.dev or test mode and off otherwise. A tenant may switch it off for itself, never on."},
		config.Key{Name: "ui.devtools.enabled", Type: config.Bool, Env: "NEBULA_UI_DEVTOOLS", Hot: true, Tenant: true,
			Description: "Let the shell publish window.nebula.diagnostics (recent API calls with request and trace ids, extension load timings) to administrators, which the nebula.devtools extension shows. When unset it is on with server.dev or test mode and off otherwise. A tenant may switch it off for itself, never on."},
		config.Key{Name: "ui.automation.auto_confirm", Type: config.Bool, Env: "NEBULA_UI_AUTOCONFIRM",
			Description: "Headless test runs only: let scripted UI commands pre-approve destructive actions with confirm: true instead of waiting for a person to click Allow. Ignored unless test mode (NEBULA_TEST_MODE) is on, so it never has an effect in production."},
	)
	RegisterServeModule(ServeModule{Name: "ui", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			cf := env.Config
			if cf == nil || env.Ext == nil {
				return httpapi.Module{Name: "ui"}, nil, nil
			}
			env.Ext.SetUI(func(ctx context.Context) extensions.BootUI {
				on := automationEnabled(cf, ctx, env.Dev)
				return extensions.BootUI{Theme: cf.For(ctx).String("ui.theme"), Automation: extensions.BootAutomate{Enabled: on, AutoConfirm: on && autoConfirm(cf)}, Devtools: extensions.BootDevtools{Enabled: devtoolsEnabled(cf, ctx, env.Dev)},
					Journey: extensions.BootJourney{Mode: string(journeyMode(cf, ctx, env.Dev))}}
			})
			return httpapi.Module{Name: "ui"}, nil, nil
		}
	}})
}

// autoConfirm is honoured only in test mode: a production server never lets a script approve its own destructive actions.
func autoConfirm(cf *config.Config) bool {
	return cf.Bool("ui.automation.auto_confirm") && cf.Bool("testmode.enabled")
}

// automationEnabled: the platform value (default: on in dev and test mode, off elsewhere) decides; a tenant can only
// switch it off for itself.
func automationEnabled(cf *config.Config, ctx context.Context, dev bool) bool {
	on := cf.Bool("ui.automation.enabled")
	if cf.Source("ui.automation.enabled") == config.LayerDefault && (dev || cf.Bool("server.dev") || cf.Bool("testmode.enabled")) {
		on = true
	}
	if !on {
		return false
	}
	v := cf.For(ctx)
	return !(v.Overridden("ui.automation.enabled") && !v.Bool("ui.automation.enabled"))
}

// devtoolsEnabled follows the same rule as automationEnabled for ui.devtools.enabled: on by default in dev and test mode only,
// and a tenant can only switch it off for itself.
func devtoolsEnabled(cf *config.Config, ctx context.Context, dev bool) bool {
	on := cf.Bool("ui.devtools.enabled")
	if cf.Source("ui.devtools.enabled") == config.LayerDefault && (dev || cf.Bool("server.dev") || cf.Bool("testmode.enabled")) {
		on = true
	}
	if !on {
		return false
	}
	v := cf.For(ctx)
	return !(v.Overridden("ui.devtools.enabled") && !v.Bool("ui.devtools.enabled"))
}
