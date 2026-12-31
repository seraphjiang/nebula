package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/flags"
	"nebula.dev/nebula/core/server/httpapi"
)

// Settings of `nebula serve`. Everything environment specific is a key here, never a literal in code.
// Flag names, environment variables and defaults are the long standing ones; nothing changed when they moved
// into the registry.
func init() {
	config.Default.Register(
		config.Key{Name: "config.file", Type: config.String, Flag: "config", Env: "NEBULA_CONFIG", Bootstrap: true,
			Description: "Path of the YAML or JSON config file. Read before the file itself, so it can only be set by flag or environment."},
		config.Key{Name: "server.home", Type: config.String, Flag: "home", Env: "NEBULA_HOME", DefaultDoc: "<HOME>/.nebula",
			DefaultFunc: func() any { return filepath.Join(os.Getenv("HOME"), ".nebula") },
			Description: "Data directory."},
		config.Key{Name: "server.addr", Type: config.String, Flag: "addr", Env: "NEBULA_ADDR", Default: "127.0.0.1:8210",
			Description: "Listen address (host:port).", Validate: validateAddr},
		config.Key{Name: "server.extensions_dir", Type: config.String, Flag: "extensions", DefaultDoc: "<server.home>/extensions",
			Description: "Local extension registry directory."},
		config.Key{Name: "server.shell_dir", Type: config.String, Flag: "shell-dir",
			Description: "Serve the web shell from this directory instead of the build embedded in the binary. `nebula dev` sets it so a shell change needs no server rebuild."},
		config.Key{Name: "server.health_version", Type: config.Bool, Flag: "health-version",
			Description: "Include the release version in the unauthenticated /healthz answer (off by default so a scanner cannot read the build; signed-in callers use GET /v1/version). Turns on the version in the sign-in page footer."},
		config.Key{Name: "server.base_path", Type: config.String, Flag: "base-path", Env: "NEBULA_BASE_PATH",
			Description: "URL prefix the app is served under when a proxy mounts it below the root, for example /nebula."},
		config.Key{Name: "server.profile", Type: config.String, Flag: "profile", Env: "NEBULA_PROFILE", Default: "full", Enum: []string{"full", "center"},
			Description: "Which parts of the server run. full: everything. center: run-only Extension Center instance: only the center and its sign-in are built, and it refuses to start without center.enabled, a database and center.index_key_file (docs/EXTENSION-CENTER.md)."},
		config.Key{Name: "server.dev", Type: config.Bool, Flag: "dev",
			Description: "Development mode: static dev tokens, unsigned extensions allowed; loopback only."},
		config.Key{Name: "server.dev_local_only", Type: config.Bool, Flag: "dev-local-only", Env: "NEBULA_DEV_LOCAL_ONLY", Bootstrap: true,
			Description: "Operator statement that this server is reachable only from this machine. Positive proof for every dev or test start: server.dev and testmode.enabled are refused unless this is on, whatever the proxy settings, because a local reverse proxy (even at the root, with no base path or proxy auth configured) makes remote clients look like loopback. nebula dev and the test harness set it themselves. Dev tokens and the test login also refuse any request with a forwarding header (Forwarded, X-Forwarded-*, X-Real-Ip, Via) or a non-loopback peer. Environment or flag only, never the config file. Logs a SECURITY alarm at start when it is used. Never set in production."},
		config.Key{Name: KeyNoEffects, Type: config.Bool, Flag: "no-effects", Env: "NEBULA_NO_EFFECTS", Bootstrap: true,
			Description: "Start with every outbound background effect off (R92-06): the scheduler clock does not run (so no job, report, workflow or alert evaluation starts) and the notify dispatcher sends nothing; queued messages stay queued. For a smoke start on a copy of live data (scripts/predeploy-smoke.sh), never for service."},
		config.Key{Name: "server.data_lock_wait", Type: config.Duration, Default: 10 * time.Second, Min: ptr(int64(0)), Env: "NEBULA_DATA_LOCK_WAIT", Bootstrap: true,
			Description: "How long a starting server waits for another server to release the data directory (the lock file next to store.db) before it refuses to start with exit code 2. It makes a restart work: the old process is still exiting when the new one starts. Two servers on one data directory would fail with database busy errors and both write the audit chain, so a server that cannot get the directory never runs. 0 refuses at once. Not available on Windows, where no lock is taken."},
		config.Key{Name: "server.dev_child", Type: config.Bool, Flag: "dev-child", Bootstrap: true,
			Description: "Set by the nebula dev supervisor on the server it starts: the SECURITY alarm for server.dev_local_only is skipped, because every local dev start would fire it. Flag only; never set it yourself."},
		config.Key{Name: "auth.tokens_file", Type: config.String, Flag: "tokens-file", Env: "NEBULA_TOKENS_FILE",
			Description: "JSON file of bearer token to principal (mode 0600)."},
		config.Key{Name: "auth.proxy_secret_file", Type: config.String, Flag: "proxy-secret-file", Env: "NEBULA_PROXY_SECRET_FILE",
			Description: "Enable trusted-proxy auth with the shared secret in this file (mode 0600)."},
		config.Key{Name: "auth.proxy_tenant", Type: config.String, Flag: "proxy-tenant", Env: "NEBULA_PROXY_TENANT", Default: "demo",
			Description: "Tenant id for users authenticated by the trusted proxy."},
		config.Key{Name: "auth.admins", Type: config.List, Flag: "admins", Env: "NEBULA_ADMINS",
			Description: "Comma-separated identities that are admins in proxy-auth mode (empty: nobody is admin, except with --dev where everyone is)."},
		config.Key{Name: "auth.alb_signer", Type: config.String, Flag: "alb-signer", Env: "NEBULA_ALB_SIGNER",
			Description: "ARN of the load balancer to pin; requires its signed x-amzn-oidc-data token on every proxied request."},
		config.Key{Name: "store.db", Type: config.String, Flag: "db", Env: "NEBULA_DB",
			Description: "SQLite database file; empty keeps everything in memory (lost on restart)."},
		config.Key{Name: "extensions.allow_unsigned", Type: config.Bool, Flag: "allow-unsigned",
			Description: "Operator ceiling for unsigned extensions. Off: no tenant policy or request can install an unsigned package (uploads included, since extension server code runs on the shared host). On: the legacy local installer skips the per-request consent, and tenants may enable unsigned installs through their own policy. Dev mode allows it."},
		config.Key{Name: "log.level", Type: config.String, Default: "info", Env: "NEBULA_LOG_LEVEL", Flag: "log-level", Hot: true,
			Enum: []string{"debug", "info", "warn", "error"}, Description: "Log verbosity. Changes apply on reload."},
		config.Key{Name: "observability.trace.sample_percent", Type: config.Int, Default: 10, Hot: true, Min: ptr(int64(0)), Max: ptr(int64(100)),
			Description: "Head sampling of child spans (query path, extension host calls, background jobs) in percent, decided by the server from the trace id; a client's sampled flag is ignored. Request spans of the telemetry exporter are not sampled."},
	)
}

// openConfigModule starts the parts of the config system that need the data directory: per-tenant overrides, the
// feature flag service and hot reload. serve calls it before every other module so they can use env.Flags.
func openConfigModule(env ServeEnv) (httpapi.Module, *flags.Service, io.Closer, error) {
	cfg := env.Config
	if cfg == nil {
		return httpapi.Module{}, nil, nil, errors.New("config module: ServeEnv.Config is not set")
	}
	aud := logConfigAuditor{env.Log}
	ts, err := config.OpenTenantStore(env.DBDir)
	if err != nil {
		return httpapi.Module{}, nil, nil, err
	}
	cfg.AttachTenantStore(ts)
	cfg.SetAuditor(aud)
	fl, err := flags.Open(env.DBDir, cfg, aud)
	if err != nil {
		ts.Close()
		return httpapi.Module{}, nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cfg.AutoReload(ctx, env.Log, 0) // SIGHUP and config file changes
	mod := cfg.Module()
	mod.Name = "config+flags"
	for id, h := range fl.Module().Handlers {
		mod.Handlers[id] = h
	}
	env.Log.Info("config ready", "file", cfg.FilePath())
	return mod, fl, closers{voidCloser(cancel), fl, ts}, nil
}

type voidCloser func()

func (f voidCloser) Close() error { f(); return nil }

func validateAddr(v any) error {
	s, _ := v.(string)
	if s == "" {
		return errors.New("must not be empty")
	}
	if _, _, err := net.SplitHostPort(s); err != nil {
		return errors.New("must be host:port, for example 127.0.0.1:8210")
	}
	return nil
}

func parseLevel(s string) slog.Level {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return slog.LevelInfo
	}
	return l
}

// logConfigAuditor writes configuration and flag changes to the structured log until the audit module takes over.
type logConfigAuditor struct{ log *slog.Logger }

func (a logConfigAuditor) Record(_ context.Context, e config.AuditEvent) {
	a.log.Info("audit", "action", e.Action, "tenant", e.Tenant, "user", e.User, "target", e.Target,
		"before", e.Before, "after", e.After, "outcome", e.Outcome, "source", e.Source)
}

// KeyNoEffects is the setting that turns every outbound background effect off (R92-06).
const KeyNoEffects = "server.no_effects"

func noEffects(cf *config.Config) bool { return cf != nil && cf.Bool(KeyNoEffects) }
