package main

import (
	"context"
	"flag"
	"io"
	"net/http"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/builtin"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/migratesvc"
	"nebula.dev/nebula/core/server/viz"
)

// Migration (M9.6): the API behind the nebula.migrate extension. The file name sorts after wire_vault.go, wire_extkv.go
// and wire_extstore.go on purpose: it needs the datasource service, the vault, extension storage and the audit log.
func init() {
	config.Default.Register(
		config.Key{Name: migratesvc.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Env: "NEBULA_MIGRATE_ENABLED",
			Description: "Allow admins to define and run migrations from other systems into OpenTelemetry storage (reads from the source, writes to the target they choose). Turn it off where data must never be moved by the UI or API."},
		config.Key{Name: migratesvc.KeyJobTimeout, Type: config.Duration, Default: 24 * time.Hour, Hot: true, Env: "NEBULA_MIGRATE_JOB_TIMEOUT",
			Description: "Longest one run or verification of a migration may take; a run that hits it ends as failed and can be resumed."},
	)
	RegisterServeModule(ServeModule{Name: "migrate", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if err := builtin.Register(migrate.Default); err != nil {
				return httpapi.Module{}, nil, err
			}
			o := migratesvc.Options{Registry: migrate.Default, Log: env.Log,
				HTTP: func(narrow []string) (*http.Client, error) {
					r, err := netguard.ParseRanges(narrow)
					if err != nil {
						return nil, err
					}
					return netguard.NewClient(netguard.Options{Narrow: r, Timeout: 30 * time.Minute}), nil
				}}
			if env.Services != nil {
				sv := env.Services
				if sv.Datasources != nil {
					o.Datasources = sv.Datasources
				}
				o.Secrets = func() migratesvc.Secrets {
					if sv.Secrets == nil {
						return nil
					}
					return sv.Secrets
				}
				o.KV = func() migratesvc.KV {
					if sv.KV == nil {
						return nil
					}
					return sv.KV
				}
				o.DashboardsOwner = func(ctx context.Context) (string, error) {
					if env.Deps == nil {
						return "", nil
					}
					pts, err := env.Deps.Points(ctx, "dashboards.importer")
					if err != nil || len(pts) == 0 {
						return "", err
					}
					return pts[0].Owner, nil
				}
				o.Audit = func() migratesvc.Auditor {
					if sv.Audit == nil {
						return nil
					}
					return sv.Audit
				}
			}
			if env.Ext != nil && env.Config != nil {
				// X28.8: a read only view of the visualization registry (the same list GET /v1/visualizations answers) for alias mapping.
				vs := viz.New(viz.Options{Source: env.Ext, Settings: configSettings{env.Config}})
				o.VizTypes = func(ctx context.Context) (map[string]string, error) {
					l, err := vs.List(ctx)
					if err != nil {
						return nil, err
					}
					m := map[string]string{}
					for _, t := range l.Items {
						if t.State == "blocked" {
							continue
						}
						m[t.ID] = t.ID
						for _, a := range t.Aliases {
							m[a] = t.ID
						}
					}
					return m, nil
				}
			}
			if env.Config != nil {
				cf := env.Config
				o.Enabled = func(ctx context.Context) bool { return cf.For(ctx).Bool(migratesvc.KeyEnabled) }
				o.JobTimeout = func(ctx context.Context) time.Duration { return cf.For(ctx).Duration(migratesvc.KeyJobTimeout) }
			}
			svc, err := migratesvc.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			return svc.Module(), svc, nil
		}
	}})
}
