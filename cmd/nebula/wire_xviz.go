package main

import (
	"context"
	"flag"
	"io"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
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
	)
	RegisterServeModule(ServeModule{Name: "viz", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Ext == nil || env.Config == nil { // tests that build ServeEnv by hand
				return httpapi.Module{Name: "viz"}, nil, nil
			}
			o := viz.Options{Source: env.Ext, Settings: configSettings{env.Config}}
			if env.Services != nil {
				o.Audit = env.Services.Audit
			}
			if env.Log != nil {
				o.Log = func(msg string, args ...any) { env.Log.Warn(msg, args...) }
			}
			svc := viz.New(o)
			// One hook on every path (R41-03): local installs here, upload review, install, update, approve and rollback in the store.
			env.Ext.OnInstallCheck(svc.CheckInstall)
			if env.Services != nil && env.Services.ExtStore != nil {
				env.Services.ExtStore.OnInstallCheck(svc.CheckInstall)
			}
			return svc.Module(), nil, nil
		}
	}})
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
