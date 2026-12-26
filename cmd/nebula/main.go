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
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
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
			fmt.Fprintln(os.Stderr, "nebula ext:", err)
			os.Exit(1)
		}
	case "version", "--version":
		fmt.Println("nebula", version)
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: nebula serve [flags] | nebula dev [flags] | nebula ext pack|verify|keygen|sign | nebula healthcheck | nebula version")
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
	home := fs.String("home", envOr("NEBULA_HOME", filepath.Join(os.Getenv("HOME"), ".nebula")), "data directory")
	addr := fs.String("addr", envOr("NEBULA_ADDR", "127.0.0.1:8210"), "listen address")
	extDir := fs.String("extensions", "", "local extension registry directory (default <home>/extensions)")
	basePath := fs.String("base-path", envOr("NEBULA_BASE_PATH", ""), "URL prefix the app is served under, e.g. /host-app/nebula")
	dev := fs.Bool("dev", false, "development mode: static dev tokens, unsigned extensions allowed; loopback only")
	tokensFile := fs.String("tokens-file", envOr("NEBULA_TOKENS_FILE", ""), "JSON file of bearer token -> principal (mode 0600)")
	secretFile := fs.String("proxy-secret-file", envOr("NEBULA_PROXY_SECRET_FILE", ""), "enable trusted-proxy auth with the shared secret in this file (mode 0600)")
	proxyTenant := fs.String("proxy-tenant", envOr("NEBULA_PROXY_TENANT", "demo"), "tenant id for users authenticated by the trusted proxy")
	admins := fs.String("admins", envOr("NEBULA_ADMINS", ""), "comma-separated identities that are admins in proxy-auth mode (empty: nobody is admin, except with --dev where everyone is)")
	dbPath := fs.String("db", envOr("NEBULA_DB", ""), "SQLite database file; empty keeps everything in memory (lost on restart)")
	albSigner := fs.String("alb-signer", envOr("NEBULA_ALB_SIGNER", ""), "pin the ARN of the Application Load Balancer; requires its signed x-amzn-oidc-data token on every proxied request")
	unsigned := fs.Bool("allow-unsigned", false, "allow installing unsigned extensions without per-request consent")
	var builders []func(env ServeEnv) (httpapi.Module, io.Closer, error)
	for _, m := range serveModules {
		builders = append(builders, m.Flags(fs))
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	*basePath = strings.TrimRight(*basePath, "/")
	if *basePath != "" && !strings.HasPrefix(*basePath, "/") {
		return errors.New("--base-path must start with /")
	}
	if *extDir == "" {
		*extDir = filepath.Join(*home, "extensions")
	}

	var auth []httpapi.Authenticator
	if *dev {
		if !isLoopback(*addr) {
			return fmt.Errorf("--dev uses well-known tokens and must listen on loopback, not %s", *addr)
		}
		*unsigned = true
		auth = append(auth, httpapi.TokenAuth{
			"dev-admin": {TenantID: "dev", UserID: "dev-admin", Roles: []string{"admin"}, Scopes: []string{"admin"}},
			"dev-user":  {TenantID: "dev", UserID: "dev-user", Roles: []string{"user"}, Scopes: []string{"read", "query", "agent"}},
			"dev-other": {TenantID: "other", UserID: "dev-other", Roles: []string{"admin"}, Scopes: []string{"admin"}},
		})
		log.Warn("dev mode: tokens dev-admin, dev-user (tenant dev) and dev-other (tenant other) are active")
	}
	if *tokensFile != "" {
		raw, err := readSecretFile(*tokensFile)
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
	if *secretFile != "" {
		if !isLoopback(*addr) {
			return fmt.Errorf("trusted-proxy auth requires a loopback listen address, not %s", *addr)
		}
		secret, err := readSecretFile(*secretFile)
		if err != nil {
			return fmt.Errorf("proxy secret: %w", err)
		}
		var list []string
		for _, a := range strings.Split(*admins, ",") {
			if a = strings.TrimSpace(a); a != "" {
				list = append(list, a)
			}
		}
		pa, err := httpapi.NewProxyAuth(secret, *proxyTenant, list)
		if err != nil {
			return err
		}
		if *dev {
			pa.DevEveryoneAdmin()
		}
		if *albSigner != "" {
			v, err := httpapi.NewALBVerifier(*albSigner)
			if err != nil {
				return err
			}
			pa.WithALB(v, log)
			log.Info("proxy auth: verifying signed load balancer tokens", "signer", *albSigner)
		} else {
			log.Warn("proxy auth: --alb-signer is not set, the forwarded identity header is trusted as is; anyone who can reach the proxy port directly could forge it")
		}
		if pa.EveryoneIsAdmin() {
			log.Warn("proxy auth: --dev without --admins, every user the proxy lets through is an admin of tenant " + *proxyTenant)
		} else if pa.NoAdmins() {
			log.Warn("proxy auth: no --admins allowlist, so nobody is an admin of tenant " + *proxyTenant + "; proxied users get read, query and agent only. Set --admins (or NEBULA_ADMINS) to the admin emails or subjects")
		}
		auth = append(auth, pa)
	}
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		return err
	}
	cat, errs := manifest.Scan(*extDir)
	for _, e := range errs {
		log.Warn("extension skipped", "err", e.Error())
	}
	var st store.Store = store.NewMemory()
	if *dbPath != "" {
		db, err := store.OpenSQLite(*dbPath)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		defer db.Close()
		st = db
		log.Info("using SQLite", "path", *dbPath)
	}
	svc := extensions.New(st, cat, extensions.Config{AllowUnsigned: *unsigned, BasePath: *basePath})
	dbDir := ""
	if *dbPath != "" {
		dbDir = filepath.Dir(*dbPath)
	}
	env := ServeEnv{Home: *home, DBDir: dbDir, BasePath: *basePath, Dev: *dev, Log: log, Store: st, Ext: svc}
	var mods []httpapi.Module
	for _, b := range builders {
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
	srv, err := httpapi.New(httpapi.Config{Version: version, BasePath: *basePath, Auth: auth, Logger: log, Modules: mods}, sp, svc, cat)
	if err != nil {
		return err
	}

	hs := &http.Server{Addr: *addr, Handler: hooks.wrapHandler(srv), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("listening", "addr", *addr, "basePath", *basePath, "extensions", len(cat.All()), "extensionsDir", *extDir, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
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
