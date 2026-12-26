package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector"
	_ "nebula.dev/nebula/core/server/connector/static" // demo connector, registers itself
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/vault"
)

// Credential vault and datasource API (M4.1, M4.5).
func init() {
	config.Default.Register(
		config.Key{Name: "vault.key_file", Type: config.String, Flag: "vault-key-file", Env: "NEBULA_VAULT_KEY_FILE", DefaultDoc: "<server.home>/vault.key",
			Description: "Master key file for the credential vault (mode 0600, generated on first run)."},
		config.Key{Name: "vault.rotate_master", Type: config.Bool, Flag: "vault-rotate-master",
			Description: "Rotate the vault master key at startup and re-wrap every tenant data key, then continue."},
		config.Key{Name: "datasource.query_max_rows", Type: config.Int, Flag: "query-max-rows", Default: datasource.DefaultHardCap, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Hard cap on rows any datasource query may return. A tenant may lower it for itself, never raise it."},
		config.Key{Name: "datasource.query_timeout", Type: config.Duration, Flag: "query-timeout", Default: datasource.DefaultTimeout, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(3600)),
			Description: "Time limit for one datasource query or test. A tenant may shorten it for itself, never extend it."},
	)
	RegisterServeModule(ServeModule{Name: "datasource", Flags: func(*flag.FlagSet) func(env ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			cf := env.Config
			path := cf.String("vault.key_file")
			if path == "" {
				path = filepath.Join(env.Home, "vault.key")
			}
			prov, err := vault.OpenLocalProvider(path)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			v, err := vault.Open(env.DBDir, prov)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if cf.Bool("vault.rotate_master") {
				if err := prov.RotateMaster(); err != nil {
					return httpapi.Module{}, nil, err
				}
				n, err := v.RewrapAll(context.Background())
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("vault rewrap: %w", err)
				}
				env.Log.Info("vault master key rotated", "dataKeysRewrapped", n)
			}
			svc, err := datasource.Open(env.DBDir, datasource.Config{
				Registry: connector.Default, Secrets: v, Auditor: logAuditor{env.Log}, Log: env.Log,
				HardCap: int(cf.Int("datasource.query_max_rows")), Timeout: cf.Duration("datasource.query_timeout"),
				Limits: datasourceLimits(cf),
			})
			if err != nil {
				v.Close()
				return httpapi.Module{}, nil, err
			}
			env.Log.Info("vault ready", "keyFile", path, "connectors", connector.Default.Types())
			return svc.Module(), closers{svc, v}, nil
		}
	}})
}

type closers []io.Closer

func (c closers) Close() error {
	var first error
	for _, x := range c {
		if err := x.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// logAuditor writes datasource audit events to the structured log until the audit module (M3) takes over.
type logAuditor struct{ log *slog.Logger }

func (a logAuditor) Record(ctx context.Context, e datasource.AuditEvent) {
	a.log.Info("audit", "action", e.Action, "tenant", e.Tenant, "user", e.User, "datasource", e.DatasourceID, "type", e.Type,
		"outcome", e.Outcome, "rows", e.Rows, "truncated", e.Truncated, "ms", e.Duration.Milliseconds(), "error", e.Error)
}

func ptr[T any](v T) *T { return &v }

// datasourceLimits reads the row cap and timeout per call: hot reload and the caller's tenant overrides apply at once.
func datasourceLimits(cf *config.Config) func(context.Context) (int, time.Duration) {
	return func(ctx context.Context) (int, time.Duration) {
		v := cf.For(ctx)
		return int(v.Int("datasource.query_max_rows")), v.Duration("datasource.query_timeout")
	}
}
