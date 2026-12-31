package main

import (
	"context"
	"flag"
	"io"

	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/httpapi"
)

// Extension storage (M7): the key-value API behind ctx.storage. Always on; limits come from the config registry.
func init() {
	RegisterServeModule(ServeModule{Name: "extkv", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			limits := func() (int, int) { return 262144, 2000 }
			if env.Config != nil {
				limits = func() (int, int) {
					return int(env.Config.Int(extkv.KeyMaxValueBytes)), int(env.Config.Int(extkv.KeyMaxKeys))
				}
			}
			svc, err := extkv.Open(env.DBDir, limits)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil {
				env.Services.KV = svc
				if env.Services.Authz != nil { // dashboards documents are resources: owner, grants, share (X36.5a)
					svc.SetAccess(env.Services.Authz)
				}
			}
			if env.Config != nil { // R51-01: pre-move copies of documents expire (extensions.migration_snapshot_retention)
				if n, err := svc.ExpireSnapshots(context.Background(), env.Config.Duration(extkv.KeySnapshotRetention)); err != nil && env.Log != nil {
					env.Log.Warn("extkv: expiring old migration snapshots failed", "err", err.Error())
				} else if n > 0 && env.Log != nil {
					env.Log.Info("extkv: expired old migration snapshots", "rows", n)
				}
			}
			if env.Services != nil && env.Services.Identity != nil { // a removed person's snapshot rows go with them
				claimUserData(env.Services.Identity, "extkv", svc.EraseUser)
				countUserData(env.Services.Identity, svc.CountUser)
				if ue, ok := env.Store.(interface {
					EraseUser(context.Context, string, string) error
				}); ok {
					claimUserData(env.Services.Identity, "userprefs", ue.EraseUser)
				}
			}
			if env.Ext != nil {
				svc.SetKinds(env.Ext) // typed objects (G10.1): the kinds the installed extensions declare
				svc.SetGuard(env.Ext) // cross-extension reads are checked against kv:read:<id> on the server (S-003)
			}
			if env.Services != nil {
				svc.SetAudit(lazyAudit{env.Services})
			}
			if env.Ext != nil { // uninstalling an extension deletes what it stored in the tenant
				env.Ext.OnUninstall(func(ctx context.Context, tenantID, id string) {
					if err := svc.PurgeExt(ctx, tenantID, id); err != nil && env.Log != nil {
						env.Log.Warn("extkv: purge after uninstall failed", "ext", id, "err", err.Error())
					}
				})
			}
			return svc.Module(), svc, nil
		}
	}})
}
