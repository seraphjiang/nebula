package main

import (
	"flag"
	"io"

	"nebula.dev/nebula/core/server/correlation"
	"nebula.dev/nebula/core/server/httpapi"
)

// Correlations (G8.1): tenant scoped records that connect a field of a datasource's rows to a page of the shell by data (docs/INTERFACES.md, "Correlations").
// The file name sorts after wire_extstore.go, which opens the audit log the module writes to.
func init() {
	RegisterServeModule(ServeModule{Name: "correlation", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := correlation.Options{Log: env.Log}
			if env.Services != nil && env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			}
			svc, err := correlation.Open(env.DBDir, o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			return svc.Module(), svc, nil
		}
	}})
}
