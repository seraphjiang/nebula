// Command nebula is the Nebula server.
//
//	nebula serve [flags]    run the API (and, later, the embedded shell)
//	nebula version
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nebula.dev/nebula/api"
	devsup "nebula.dev/nebula/core/dev"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/corr"
	"nebula.dev/nebula/core/server/events"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/workflow"
)

var version = "0.1.0-dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		if err := serve(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "nebula:", err)
			var ce *exitCodeError
			if errors.As(err, &ce) {
				os.Exit(ce.code)
			}
			os.Exit(1)
		}
	case "dev":
		if err := runDev(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "nebula dev:", err)
			os.Exit(1)
		}
	case "healthcheck":
		if err := runHealthcheck(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "nebula healthcheck:", err)
			os.Exit(1)
		}
	case "ext":
		if err := runExt(os.Args[2:], os.Stdout); err != nil {
			code, msg := errExit(err)
			if msg != "" {
				fmt.Fprintln(os.Stderr, "nebula ext:", msg)
			}
			os.Exit(code)
		}
	case "center":
		if err := runCenter(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "nebula center:", err)
			os.Exit(1)
		}
	case "scan":
		os.Exit(runScan(os.Args[2:], os.Stdout, os.Stderr))
	case "provision":
		os.Exit(runProvision(os.Args[2:], os.Stdout, os.Stderr))
	case "config":
		os.Exit(runConfig(os.Args[2:], os.Stdout, os.Stderr))
	case "keys":
		os.Exit(runKeys(os.Args[2:], os.Stdout, os.Stderr))
	case "audit":
		os.Exit(runAudit(os.Args[2:], os.Stdout, os.Stderr))
	case "auth":
		os.Exit(runAuth(os.Args[2:], os.Stdout, os.Stderr))
	case "identity":
		os.Exit(runIdentity(os.Args[2:], os.Stdout, os.Stderr))
	case "access":
		os.Exit(runAccess(os.Args[2:], os.Stdout, os.Stderr))
	case "migrate":
		os.Exit(runMigrate(os.Args[2:], os.Stdout, os.Stderr))
	case "workflow-worker":
		// the child side of the workflow process executor (X41.2b); it is started by the server, not by hand
		os.Exit(workflow.WorkerMain(os.Args[2:]))
	case "version", "--version":
		fmt.Println("nebula", version, edition)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: nebula serve [flags] | nebula dev [flags] | nebula config show|validate|keys|docs|init | nebula keys init|status|rotate | nebula audit verify | nebula auth unlock <username> | nebula access migrate [--dry-run] | nebula access snapshot purge | nebula identity list|show|binding|disable|revoke | nebula provision | nebula migrate plan|run|resume|verify|types | nebula center keygen|inspect|review | nebula ext new|validate|build|dev|pack|sign|verify|publish|keygen|scan|test | nebula scan repo|rules | nebula healthcheck | nebula version")
}

func readSecretFile(path string) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must not be readable by group or others (chmod 600)", path)
	}
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	config.Default.BindFlags(fs) // every setting in the registry that has a flag name
	printTemplate := fs.Bool("print-config-template", false, "print a commented starter config file with placeholders and exit")
	var builders []func(env ServeEnv) (httpapi.Module, io.Closer, error)
	var builderNames []string
	for _, m := range serveModules {
		builders = append(builders, m.Flags(fs))
		builderNames = append(builderNames, m.Name)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *printTemplate {
		fmt.Print(ConfigTemplate(config.Default))
		return nil
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return err
	}
	logLevel := new(slog.LevelVar)
	// X43.3a/X43.2: every log line passes the redaction engine (sink "log": floor, field and pattern rules, control characters
	// escaped, values capped) and carries the correlation id, trace id and span id of the request that made it.
	log := slog.New(redact.NewHandler(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel}), redact.Default(), corr.LogAttrs))
	logLevel.Set(parseLevel(cfg.String("log.level")))
	corr.SetSampling(int(cfg.Int("observability.trace.sample_percent")))
	cfg.Watch(func(config.Change) { corr.SetSampling(int(cfg.Int("observability.trace.sample_percent"))) }, "observability.trace.sample_percent")
	// Security ratchet (X37.3a, S-049): a security setting that is looser than the stored floor is ignored with an alarm. Before any
	// module reads a value; skipped for a site with no data directory (in memory) and in dev and test mode.
	if fdir := securityFloorDir(cfg); fdir != "" {
		cfg.SetFloorAuth(func() []byte { return floorKey(cfg) }, func() bool { return siteHasHistory(cfg) })
		if err := cfg.ApplySecurityFloor(filepath.Join(fdir, "security-floor.json")); err != nil {
			return err
		}
		for _, a := range cfg.SecurityStatus(context.Background()).Alarms {
			log.Error("SECURITY: a looser value for a security setting was ignored; the stricter stored value stays in force (health is degraded)", "key", a.Key, "requested", a.Requested, "kept", a.Kept, "source", a.Source)
		}
	}
	if err := checkDevSurfaces(cfg, log); err != nil {
		return err
	}
	if err := checkProfile(cfg); err != nil {
		return err
	}
	profile := cfg.String("server.profile")
	home, addr, extDir := cfg.String("server.home"), cfg.String("server.addr"), cfg.String("server.extensions_dir")
	basePath, dev, unsigned := cfg.String("server.base_path"), cfg.Bool("server.dev"), cfg.Bool("extensions.allow_unsigned")
	tokensFile, secretFile := cfg.String("auth.tokens_file"), cfg.String("auth.proxy_secret_file")
	proxyTenant, admins, albSigner := cfg.String("auth.proxy_tenant"), cfg.List("auth.admins"), cfg.String("auth.alb_signer")
	dbPath := cfg.String("store.db")
	cfg.Watch(func(config.Change) { logLevel.Set(parseLevel(cfg.String("log.level"))) }, "log.level")
	basePath = strings.TrimRight(basePath, "/")
	if basePath != "" && !strings.HasPrefix(basePath, "/") {
		return errors.New("--base-path must start with /")
	}
	if extDir == "" {
		extDir = filepath.Join(home, "extensions")
	}

	var auth []httpapi.Authenticator
	var proxyAuth *httpapi.ProxyAuth
	if dev {
		if !isLoopback(addr) {
			return fmt.Errorf("--dev uses well-known tokens and must listen on loopback, not %s", addr)
		}
		unsigned = true
		auth = append(auth, httpapi.LocalOnly(httpapi.TokenAuth{
			"dev-admin": {TenantID: "dev", UserID: "dev-admin", Roles: []string{"admin"}, Scopes: []string{"admin"}},
			"dev-user":  {TenantID: "dev", UserID: "dev-user", Roles: []string{"user"}, Scopes: []string{"read", "query", "agent"}},
			"dev-other": {TenantID: "other", UserID: "dev-other", Roles: []string{"admin"}, Scopes: []string{"admin"}},
		}, addr))
		log.Warn("dev mode: tokens dev-admin, dev-user (tenant dev) and dev-other (tenant other) are active")
	}
	if tokensFile != "" {
		raw, err := readSecretFile(tokensFile)
		if err != nil {
			return fmt.Errorf("tokens file: %w", err)
		}
		m := httpapi.TokenAuth{}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return fmt.Errorf("tokens file: %w", err)
		}
		for tok, p := range m {
			if len(tok) < 24 {
				return errors.New("tokens file: every token must be at least 24 characters")
			}
			if p.TenantID == "" || p.UserID == "" {
				return errors.New("tokens file: every principal needs tenant and user")
			}
		}
		auth = append(auth, m)
	}
	if secretFile != "" {
		if !isLoopback(addr) {
			return fmt.Errorf("trusted-proxy auth requires a loopback listen address, not %s", addr)
		}
		secret, err := readSecretFile(secretFile)
		if err != nil {
			return fmt.Errorf("proxy secret: %w", err)
		}
		pa, err := httpapi.NewProxyAuth(secret, proxyTenant, admins)
		if err != nil {
			return err
		}
		if dev {
			pa.DevEveryoneAdmin()
		}
		proxyAuth = pa
		if albSigner != "" {
			v, err := httpapi.NewALBVerifier(albSigner)
			if err != nil {
				return err
			}
			pa.WithALB(v, log)
			log.Info("proxy auth: verifying signed load balancer tokens", "signer", albSigner)
		} else {
			log.Warn("proxy auth: --alb-signer is not set, the forwarded identity header is trusted as is; anyone who can reach the proxy port directly could forge it")
		}
		if pa.EveryoneIsAdmin() {
			log.Warn("proxy auth: --dev without --admins, every user the proxy lets through is an admin of tenant " + proxyTenant)
		} else if pa.NoAdmins() {
			log.Warn("proxy auth: no --admins allowlist, so nobody is an admin of tenant " + proxyTenant + "; proxied users get read, query and agent only. Set --admins (or NEBULA_ADMINS) to the admin emails or subjects")
		}
		auth = append(auth, pa)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		return err
	}
	// X49.1: one server per data directory, taken before anything is opened or written (the extension directory, the databases). A restart waits a
	// bounded time for the old process to exit; `nebula audit reseal` refuses while it is held.
	if dbPath != "" {
		lk, err := lockServerDir(filepath.Dir(dbPath), cfg.Duration("server.data_lock_wait"), 100*time.Millisecond)
		if err != nil {
			if errors.Is(err, errServerRunning) {
				return &exitCodeError{code: 2, err: err}
			}
			return fmt.Errorf("data directory: %w", err)
		}
		defer lk.Close()
	}
	bootstrapDataDir := home // the floor file sits beside the database when there is one, else in the home directory
	if dbPath != "" {
		bootstrapDataDir = filepath.Dir(dbPath)
	}
	bootstrapTree(cfg, extDir, bootstrapDataDir, log)
	cat, errs := manifest.Scan(extDir)
	for _, e := range errs {
		log.Warn("extension skipped", "err", e.Error())
	}
	var st store.Store = store.NewMemory()
	if dbPath != "" {
		db, err := store.OpenSQLite(dbPath)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		defer db.Close()
		st = db
		log.Info("using SQLite", "path", dbPath)
	}
	svc := extensions.New(st, cat, extensions.Config{AllowUnsigned: unsigned, BasePath: basePath})
	deps := extdeps.New(st, cat)
	svc.SetDeps(deps)
	dbDir := ""
	if dbPath != "" {
		dbDir = filepath.Dir(dbPath)
	}
	late := &closers{}
	defer late.Close() // declared before any module closer is deferred, so it runs after all of them: the vault outlives the modules that write at shutdown
	env := ServeEnv{Late: late, Services: &Services{Events: events.New()}, Home: home, DBDir: dbDir, BasePath: basePath, Dev: dev, Log: log, Store: st, Cat: cat, Ext: svc, Deps: deps, Config: cfg, ProxyAuth: proxyAuth}
	var mods []httpapi.Module
	cmod, fl, ccloser, err := openConfigModule(env)
	if err != nil {
		return err
	}
	defer ccloser.Close()
	env.Flags = fl
	mods = append(mods, cmod)
	for i, b := range builders {
		if !profileAllows(profile, builderNames[i]) {
			continue
		}
		mod, closer, err := b(env)
		if err != nil {
			return err
		}
		if closer != nil {
			defer closer.Close()
		}
		mods = append(mods, mod)
	}
	if len(auth) == 0 && !hasModuleAuth(mods) {
		return errors.New("no authentication configured: use --dev, --tokens-file, --proxy-secret-file or --auth")
	}
	auth = hooks.wrapAuth(auth)
	srv, err := httpapi.New(httpapi.Config{Version: version, HealthNotes: func() map[string]string {
		if bootstrapSkipped.Load() {
			return map[string]string{"bootstrap": "skipped"}
		}
		return nil
	}, HealthVersion: cfg.Bool("server.health_version"), Degraded: func() bool {
		return cfg.Degraded() || schedulerLagDegraded() || auditChainBroken() // only instance wide conditions (R89-03); the audit chain state word, no detail (R153-01)
	}, BasePath: basePath, OnlyHandled: profile == profileCenter, ShellDir: cfg.String("server.shell_dir"), Auth: auth, Logger: log, Modules: mods, ResourceMetadataURL: hooks.resourceMetadata}, sp, svc, cat)
	if err != nil {
		return err
	}

	hs := &http.Server{Addr: addr, Handler: hooks.wrapHandler(srv), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("listening", "addr", addr, "basePath", basePath, "extensions", len(cat.All()), "extensionsDir", extDir, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), devsup.ServerShutdownGrace)
	defer cancel()
	log.Info("shutting down")
	return hs.Shutdown(sctx)
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func hasModuleAuth(mods []httpapi.Module) bool {
	for _, m := range mods {
		if len(m.Authenticators) > 0 {
			return true
		}
	}
	return false
}

// exitCodeError ends the process with a code of its own (a refusal that is not a crash, exit 2).
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }
