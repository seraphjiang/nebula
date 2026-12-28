package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"nebula.dev/nebula/core/server/httpapi"
)

// Moves the documents written before the access model (dashboards in user and tenant scope) to resources, once per start, keeping today's
// behaviour (ADR 0004 section 10). It is its own module only because it needs the audit log, which wire_extstore.go opens: the file name
// sorts after it. Idempotent: a start with nothing left to move does nothing. The dry run is `nebula access migrate --dry-run`.
func init() {
	RegisterServeModule(ServeModule{Name: "access-migrate", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.KV == nil || env.Services.Authz == nil {
				return httpapi.Module{Name: "access-migrate"}, nil, nil
			}
			rep, err := env.Services.KV.MigrateManaged(context.Background(), false)
			if err != nil {
				return httpapi.Module{}, nil, fmt.Errorf("moving documents to the access model: %w", err)
			}
			if len(rep.Lines) > 0 && env.Log != nil {
				env.Log.Info("access: documents moved to the access model", "count", len(rep.Lines))
			}
			return httpapi.Module{Name: "access-migrate"}, nil, nil
		}
	}})
}
