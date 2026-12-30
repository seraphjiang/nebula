package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector"
	_ "nebula.dev/nebula/core/server/connector/static" // demo connector, registers itself
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/vault"
)

// Query budget keys (M4.5 cost guard). All hot reloadable. A tenant may lower its own budgets, never raise them;
// the minimum is 1 because 0 would mean "unlimited" and a lower bound must not be a way around the limit.
func init() {
	one, big := int64(1), int64(10_000_000)
	budget := func(name, desc string, def int) config.Key {
		return config.Key{Name: name, Type: config.Int, Default: def, Hot: true, Tenant: true, TenantBound: "max", Min: &one, Max: &big, Description: desc}
	}
	config.Default.Register(
		budget("query.guard.tenant_per_minute", "Datasource queries one tenant may run per minute. Over the limit: 429 rate_limited with Retry-After. A tenant may lower it for itself, never raise it.", 600),
		budget("query.guard.token_per_minute", "Datasource queries one bearer token may run per minute. A tenant may lower it for itself, never raise it.", 120),
		budget("query.guard.max_concurrent", "Datasource queries one tenant may have running at once. A tenant may lower it for itself, never raise it.", 8),
		budget("query.guard.tenant_cost_per_minute", "Estimated cost units one tenant may spend per minute. A query costs 1, plus 1 per 500 rows allowed, plus 1 per day of time range. A tenant may lower it for itself, never raise it.", 6000),
		budget("query.guard.max_query_cost", "Largest estimated cost of a single query; above it the query is refused with 422 query_too_expensive. A tenant may lower it for itself, never raise it.", 1000),
	)
}

// Credential vault and datasource API (M4.1, M4.5).
func init() {
	config.Default.Register(
		config.Key{Name: "vault.key_file", Type: config.String, Flag: "vault-key-file", Env: "NEBULA_VAULT_KEY_FILE", DefaultDoc: "<server.home>/vault.key",
			Description: "Master key file for the credential vault (mode 0600, generated on first run)."},
		config.Key{Name: "vault.rotate_master", Type: config.Bool, Flag: "vault-rotate-master",
			Description: "Rotate the vault master key at startup and re-wrap every data key, then continue. Same as running `nebula keys rotate` first. With vault.master_key it only re-wraps under the configured key (see docs/CREDENTIALS.md)."},
		config.Key{Name: "vault.provider", Type: config.String, Default: "local", Env: "NEBULA_VAULT_PROVIDER",
			Description: "Where the master key (KEK) lives: local (a static key from vault.master_key, else the key file vault.key_file) or the name of a KMS provider registered by the build (none ships in this binary; see docs/CREDENTIALS.md)."},
		config.Key{Name: "vault.master_key", Type: config.String, Secret: true, Env: "NEBULA_VAULT_MASTER_KEY",
			Description: "Master key as base64 of 32 random bytes (generate with `nebula keys init --print`). When set it wins over vault.key_file. Prefer the environment variable or a secret manager over the config file; never commit it."},
		config.Key{Name: "vault.previous_master_keys", Type: config.List, Secret: true, Env: "NEBULA_VAULT_PREVIOUS_MASTER_KEYS",
			Description: "Older base64 master keys that may still wrap data keys. Keep the previous key here while rotating with vault.master_key, run `nebula keys rotate`, then remove it."},
		config.Key{Name: "vault.kms_key_id", Type: config.String, Env: "NEBULA_VAULT_KMS_KEY_ID",
			Description: "Key id, ARN or alias for a KMS vault.provider. Ignored by the local provider."},
		config.Key{Name: "vault.dek_cache_ttl", Type: config.Duration, Default: vault.DefaultDEKTTL,
			Description: "How long an unwrapped data key may stay in memory so repeated credential reads do not call the key provider (a KMS round trip each). 0 disables the cache. Changes apply at restart."},
		config.Key{Name: "vault.dek_cache_size", Type: config.Int, Default: vault.DefaultDEKCacheSize, Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Most unwrapped data keys kept in memory at once."},
		config.Key{Name: "datasource.query_max_rows", Type: config.Int, Flag: "query-max-rows", Default: datasource.DefaultHardCap, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Hard cap on rows any datasource query may return. A tenant may lower it for itself, never raise it."},
		config.Key{Name: "datasource.query_timeout", Type: config.Duration, Flag: "query-timeout", Default: datasource.DefaultTimeout, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(3600)),
			Description: "Time limit for one datasource query or test. A tenant may shorten it for itself, never extend it."},
		config.Key{Name: "datasource.health_interval", Type: config.Duration, Default: 5 * time.Minute, Hot: true, Min: ptr(int64(0)), Max: ptr(int64(86400)),
			Description: "How often the server probes each datasource's connection in the background to keep GET /v1/datasources/health current. 0 turns the background probe off (statuses stay unknown until an administrator refreshes). Failing datasources are probed less often (exponential backoff, never more often than every 15 minutes)."},
		config.Key{Name: "datasource.health_max_backoff", Type: config.Duration, Default: time.Hour, Hot: true, Min: ptr(int64(60)), Max: ptr(int64(604800)),
			Description: "Longest wait between probes of a datasource that keeps failing."},
		config.Key{Name: "datasource.health_concurrency", Type: config.Int, Default: 4, Hot: true, Min: ptr(int64(1)), Max: ptr(int64(64)),
			Description: "Connection probes in flight at once across all tenants; one tenant may use at most 2 of them."},
		config.Key{Name: "datasource.health_metered_types", Type: config.List, Hot: true,
			Description: "Datasource types that bill or throttle per API call (cloudwatch, datadog, s3) which the background probe may nevertheless call. Empty (default): such types are never probed and report status skipped."},
		config.Key{Name: "datasource.health_refresh_min_interval", Type: config.Duration, Default: 30 * time.Second, Hot: true, Min: ptr(int64(1)), Max: ptr(int64(3600)),
			Description: "Least time between two administrator refreshes (POST /v1/datasources/health/refresh) of one tenant."},
	)
	RegisterServeModule(ServeModule{Name: "datasource", Flags: func(*flag.FlagSet) func(env ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			cf := env.Config
			if err := applyNetguard(cf, env.Log); err != nil {
				return httpapi.Module{}, nil, err
			}
			path := vaultKeyFile(cf, env.Home)
			opts := vaultOptions(cf, path)
			opts.CreateKeyFile = true
			// A missing key file is only created on a fresh install. If the vault already holds secrets, a new
			// key would silently strand them, so refuse and say what to do.
			if opts.MasterKey == "" && (opts.Provider == "" || opts.Provider == "local") {
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					has, herr := vault.HasSecrets(env.DBDir)
					if herr != nil {
						return httpapi.Module{}, nil, herr
					}
					if has {
						return httpapi.Module{}, nil, fmt.Errorf("vault key file %s is missing but the vault already holds encrypted credentials: restore the key file from backup, or set vault.master_key; a new key could not open them", path)
					}
				}
			}
			kp, err := vault.OpenProvider(opts)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			v, err := vault.Open(env.DBDir, kp)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			v.SetDEKCache(cf.Duration("vault.dek_cache_ttl"), int(cf.Int("vault.dek_cache_size")))
			if cf.Bool("vault.rotate_master") {
				n, err := rotateMaster(context.Background(), kp, v)
				if err != nil {
					v.Close()
					return httpapi.Module{}, nil, fmt.Errorf("vault rotate: %w", err)
				}
				env.Log.Info("vault master key rotated", "dataKeysRewrapped", n)
			}
			dcfg := datasource.Config{
				Registry: connector.Default, Secrets: v, Auditor: newAuditLogAuditor(env.Log, func() *audit.Log {
					if env.Services == nil {
						return nil
					}
					return env.Services.Audit
				}), Log: env.Log,
				HardCap: int(cf.Int("datasource.query_max_rows")), Timeout: cf.Duration("datasource.query_timeout"),
				Limits: datasourceLimits(cf),
				Guard:  datasource.NewGuard(guardLimits(cf)),
				Health: func() datasource.HealthSettings {
					return datasource.HealthSettings{Interval: cf.Duration("datasource.health_interval"), MaxBackoff: cf.Duration("datasource.health_max_backoff"),
						Concurrency: int(cf.Int("datasource.health_concurrency")), PerTenant: 2, MeteredOptIn: cf.List("datasource.health_metered_types"),
						RefreshMin: cf.Duration("datasource.health_refresh_min_interval")}
				},
			}
			// Datasource types contributed by extensions (contributes.datasourceTypes). They are visible only to
			// tenants that have the extension enabled. A backend resolver for in-process or WASM implementations
			// plugs in here (nil: the type is validated and listed, and answers datasource_type_backend_unavailable).
			if env.Cat != nil {
				for _, err := range datasource.RegisterManifestTypes(connector.Default, query.Default, env.Cat.All(), nil) {
					env.Log.Warn("datasource type skipped", "err", err.Error())
				}
			}
			if env.Ext != nil {
				dcfg.TypeGate = func(ctx context.Context, d connector.Descriptor) bool {
					ok, err := env.Ext.Enabled(ctx, d.Source)
					return err == nil && ok
				}
			}
			svc, err := datasource.Open(env.DBDir, dcfg)
			if err != nil {
				v.Close()
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil {
				env.Services.Datasources = svc
				env.Services.Secrets = v
			}
			env.Log.Info("vault ready", "provider", kp.CurrentKeyID(), "connectors", connector.Default.Types())
			if env.Late != nil { // the vault closes after every module: the audit log seals its last head in it at shutdown
				*env.Late = append(*env.Late, v)
				return svc.Module(), svc, nil
			}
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
		"outcome", e.Outcome, "rows", e.Rows, "truncated", e.Truncated, "ms", e.Duration.Milliseconds(), "error", e.Error, "source", e.Source)
}

func ptr[T any](v T) *T { return &v }

// datasourceLimits reads the row cap and timeout per call: hot reload and the caller's tenant overrides apply at once.
func datasourceLimits(cf *config.Config) func(context.Context) (int, time.Duration) {
	return func(ctx context.Context) (int, time.Duration) {
		v := cf.For(ctx)
		return int(v.Int("datasource.query_max_rows")), v.Duration("datasource.query_timeout")
	}
}

// guardLimits reads the query budgets per call, so hot reload and the calling tenant's lowered overrides apply at once.
func guardLimits(cf *config.Config) func(context.Context) datasource.GuardLimits {
	return func(ctx context.Context) datasource.GuardLimits {
		v := cf.For(ctx)
		return datasource.GuardLimits{
			TenantPerMinute: int(v.Int("query.guard.tenant_per_minute")), TokenPerMinute: int(v.Int("query.guard.token_per_minute")),
			MaxConcurrent: int(v.Int("query.guard.max_concurrent")), TenantCostPerMinute: int(v.Int("query.guard.tenant_cost_per_minute")),
			MaxQueryCost: int(v.Int("query.guard.max_query_cost")),
		}
	}
}

// vaultKeyFile resolves the master key file: vault.key_file when set, else an existing <server.home>/vault.key,
// else a key file `nebula keys init` put in the user's config directory, else <server.home>/vault.key (created
// on a fresh install).
func vaultKeyFile(cf *config.Config, home string) string {
	if p := cf.String("vault.key_file"); p != "" {
		return p
	}
	def := filepath.Join(home, "vault.key")
	if _, err := os.Stat(def); err == nil {
		return def
	}
	if p, err := vault.DefaultKeyFile(); err == nil {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return def
}

func vaultOptions(cf *config.Config, keyFile string) vault.Options {
	return vault.Options{
		Provider: cf.String("vault.provider"), MasterKey: cf.String("vault.master_key"),
		PreviousMasterKeys: cf.List("vault.previous_master_keys"), KeyFile: keyFile, KMSKeyID: cf.String("vault.kms_key_id"),
	}
}

// rotateMaster moves every data key under the provider's current master key. With a key file it first adds a
// new master key; with a configured key (vault.master_key) the operator already changed it, so it only re-wraps.
func rotateMaster(ctx context.Context, kp vault.KeyProvider, v *vault.Vault) (int, error) {
	if lp, ok := kp.(*vault.LocalProvider); ok {
		if err := lp.RotateMaster(); err != nil && !errors.Is(err, vault.ErrStaticRing) {
			return 0, err
		}
	}
	return v.RewrapAll(ctx)
}
