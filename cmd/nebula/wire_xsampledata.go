package main

import (
	"context"
	"flag"
	"io"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/sampledata"
)

// Sample data (X18): the API behind the nebula.sample-data extension. The file name sorts after wire_vault.go and
// wire_extstore.go on purpose: modules are built in file name order and this one needs the datasource service and
// the audit log.
func init() {
	config.Default.Register(
		config.Key{Name: sampledata.KeyEnabled, Type: config.Bool, Default: true, Hot: true, Env: "NEBULA_SAMPLEDATA_ENABLED",
			Description: "Allow admins to install sample data into datasources (writes demo logs, traces and metrics to the datasource they choose). Turn it off on production deployments that must never receive demo data."},
		config.Key{Name: sampledata.KeyJobTimeout, Type: config.Duration, Default: 15 * time.Minute, Hot: true,
			Env: "NEBULA_SAMPLEDATA_JOB_TIMEOUT", Description: "Longest an install or remove job of sample data may run."},
	)
	RegisterServeModule(ServeModule{Name: "sampledata", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := sampledata.Options{Log: env.Log}
			if env.Services != nil {
				if env.Services.Datasources != nil {
					o.Datasources = env.Services.Datasources
				}
				if env.Services.Audit != nil {
					o.Audit = env.Services.Audit
				}
			}
			if o.Datasources == nil {
				return httpapi.Module{}, nil, nil // no datasource service in this build: nothing to install into
			}
			if env.Config != nil {
				cf := env.Config
				o.Enabled = func(ctx context.Context) bool { return cf.For(ctx).Bool(sampledata.KeyEnabled) }
				o.JobTimeout = func(ctx context.Context) time.Duration { return cf.For(ctx).Duration(sampledata.KeyJobTimeout) }
			}
			svc, err := sampledata.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			return svc.Module(), svc, nil
		}
	}})
}
