package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"

	"nebula.dev/nebula/core/server/connector"
	_ "nebula.dev/nebula/core/server/connector/static" // demo connector, registers itself
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/vault"
)

// Credential vault and datasource API (M4.1, M4.5).
func init() {
	RegisterServeModule(ServeModule{Name: "datasource", Flags: func(fs *flag.FlagSet) func(env ServeEnv) (httpapi.Module, io.Closer, error) {
		keyFile := fs.String("vault-key-file", envOr("NEBULA_VAULT_KEY_FILE", ""), "master key file for the credential vault (mode 0600, generated on first run; default <home>/vault.key)")
		rotate := fs.Bool("vault-rotate-master", false, "rotate the vault master key at startup and re-wrap every tenant data key, then continue")
		maxRows := fs.Int("query-max-rows", datasource.DefaultHardCap, "hard cap on rows any datasource query may return")
		timeout := fs.Duration("query-timeout", datasource.DefaultTimeout, "time limit for one datasource query or test")
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			path := *keyFile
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
			if *rotate {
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
				HardCap: *maxRows, Timeout: *timeout,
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
