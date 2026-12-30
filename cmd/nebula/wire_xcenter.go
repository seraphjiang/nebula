package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/center"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/sign"
)

// The Extension Center (X45.2a, docs/EXTENSION-CENTER.md, ADR 0011): publishers, namespaces, submissions, approval records and the signed tree.
// Off unless center.enabled; without center.index_key_file it takes signups and submissions but publishes nothing. The file name sorts after
// wire_extstore (the audit log).
func init() {
	config.Default.Register(
		config.Key{Name: center.KeyEnabled, Type: config.Bool, Default: false, Hot: true, Env: "NEBULA_CENTER_ENABLED",
			Description: "Run this instance as an extension center: publishers join by invite, submit signed packages and an administrator approves and publishes them into a signed registry tree (docs/EXTENSION-CENTER.md). Off by default."},
		config.Key{Name: center.KeyIndexKeyFile, Type: config.String, Env: "NEBULA_CENTER_INDEX_KEY",
			Description: "File with the center's secret index key (minisign secret key). It signs attestations and the index, only for digests that have an approval record. Subscribers pin the public half. Never returned by any API. Without it the center publishes nothing."},
		config.Key{Name: center.KeyPublic, Type: config.Bool, Default: false, Hot: true, Env: "NEBULA_CENTER_PUBLIC",
			Description: "Serve the signed tree of the center read only and without credentials at /center/v1/ (index.json, index.json.minisig, packages, signatures, attestations). Only approved and published versions are in it. Subscribers pin the index key and read it as a registry."},
		config.Key{Name: center.KeyPublicTenant, Type: config.String, Default: "default", Env: "NEBULA_CENTER_PUBLIC_TENANT",
			Description: "The tenant whose center tree /center/v1/ serves."},
		config.Key{Name: center.KeyMaxPackage, Type: config.Int, Default: 32 << 20, Env: "NEBULA_CENTER_MAX_PACKAGE_BYTES", Min: ptr(int64(1 << 16)), Max: ptr(int64(64 << 20)),
			Description: "Largest package a publisher may submit, in bytes."},
		config.Key{Name: center.KeyMaxOpen, Type: config.Int, Default: 10, Env: "NEBULA_CENTER_OPEN_SUBMISSIONS", Min: ptr(int64(1)), Max: ptr(int64(1000)),
			Description: "Open (submitted or approved, not yet published) submissions one publisher may have."},
		config.Key{Name: center.KeyMaxPerDay, Type: config.Int, Default: 20, Env: "NEBULA_CENTER_SUBMISSIONS_PER_DAY", Min: ptr(int64(1)), Max: ptr(int64(10000)),
			Description: "Submissions one publisher may make in 24 hours."},
		config.Key{Name: center.KeyMaxExts, Type: config.Int, Default: 50, Env: "NEBULA_CENTER_EXTENSIONS", Min: ptr(int64(1)), Max: ptr(int64(10000)),
			Description: "Extensions one publisher may hold."},
	)
	RegisterServeModule(ServeModule{Name: "center", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			o := center.Options{Dir: env.DBDir, TreeDir: env.Home + "/center", Log: env.Log, Notifier: lateCenterNotifier{}}
			if env.Services != nil && env.Services.Audit != nil {
				o.Audit = env.Services.Audit
			} else if env.Config != nil && env.Config.String("server.profile") == profileCenter {
				al, err := audit.Open(env.DBDir) // the extension store module is not built in this profile
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("center audit log: %w", err)
				}
				o.Audit = al
				if env.Services != nil {
					env.Services.Audit = al
				}
			}
			cf := env.Config
			if cf != nil {
				o.Public = func(ctx context.Context) bool {
					return cf.Bool(center.KeyEnabled) && cf.Bool(center.KeyPublic)
				}
				o.PublicTenant = func() string { return cf.String(center.KeyPublicTenant) }
				o.Enabled = func(ctx context.Context) bool { return cf.For(ctx).Bool(center.KeyEnabled) }
				o.Limits = center.Limits{MaxPackage: cf.Int(center.KeyMaxPackage), OpenSubmissions: int(cf.Int(center.KeyMaxOpen)),
					SubmissionsA: int(cf.Int(center.KeyMaxPerDay)), Extensions: int(cf.Int(center.KeyMaxExts))}
				if f := cf.String(center.KeyIndexKeyFile); f != "" {
					raw, err := os.ReadFile(f)
					if err != nil {
						return httpapi.Module{}, nil, fmt.Errorf("center index key: %w", err)
					}
					sk, err := sign.ParseSecretKey(strings.TrimSpace(string(raw)))
					if err != nil {
						return httpapi.Module{}, nil, fmt.Errorf("center index key: %w", err)
					}
					o.IndexKey = &sk
				}
			}
			svc, err := center.Open(o)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil && env.Services.Identity != nil {
				claimUserData(env.Services.Identity, "center", svc.EraseUser)
			}
			return svc.Module(), svc, nil
		}
	}})
}

// lateCenterNotifier hands the notices of center events to the notification service once it exists (X34.4d). The center profile and a server
// without the notify module have none: nothing is sent and the center works as before.
type lateCenterNotifier struct{}

func (lateCenterNotifier) Notice(ctx context.Context, tn string, n center.Notice) {
	if currentNotify == nil {
		return
	}
	currentNotify.Notice(ctx, tn, n.Key, n.Template, n.Vars, n.Contact, n.Admins)
}
