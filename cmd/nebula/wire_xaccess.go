package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"nebula.dev/nebula/core/server/httpapi"
)

// Moves the documents written before the access model (dashboards in user and tenant scope) to resources, once (a marker is stored, later starts skip it; the rows are snapshotted and the report saved first, R50-03), keeping today's
// behaviour (ADR 0004 section 10). It is its own module only because it needs the audit log, which wire_extstore.go opens: the file name
// sorts after it.  The dry run is `nebula access migrate --dry-run`.
func init() {
	RegisterServeModule(ServeModule{Name: "access-migrate", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.KV == nil || env.Services.Authz == nil {
				return httpapi.Module{Name: "access-migrate"}, nil, nil
			}
			rep, err := env.Services.KV.MigrateManagedOnce(context.Background())
			if err != nil {
				return httpapi.Module{}, nil, fmt.Errorf("moving documents to the access model: %w", err)
			}
			if len(rep.Lines) > 0 && env.Log != nil {
				renamed := 0
				for _, l := range rep.Lines {
					if l.Renamed {
						renamed++
					}
				}
				env.Log.Info("access: documents moved to the access model", "count", len(rep.Lines), "run", rep.Run)
				if renamed > 0 {
					env.Log.Warn("access: documents were renamed because their key was taken; links to them changed, see the migration report (table ext_kv_migrations) and the audit rows extstorage.migrate_rename", "renamed", renamed)
				}
			}
			return httpapi.Module{Name: "access-migrate"}, nil, nil
		}
	}})
}
