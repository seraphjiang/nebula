package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"nebula.dev/nebula/core/server/agent"
	"nebula.dev/nebula/core/server/auth"
	"net/http"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/events"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/extstore"
	"nebula.dev/nebula/core/server/flags"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/store"
)

// ServeEnv is what feature modules receive when `nebula serve` starts.
// Services are in-process services modules share. Modules are built in registration order (file name order), so
// a producer's file must sort before its consumers': wire_vault.go (datasources) before wire_wasm.go.
type Services struct {
	Datasources *datasource.Service
	Events      *events.Bus
	Audit       *audit.Log // set by wire_extstore; nil until then
	// Secrets is the credential vault (set by wire_vault.go). Modules built earlier must look it up lazily, at call time.
	Secrets datasource.Secrets
	// Authz is the authorization engine (set by wire_authz.go, built before the modules that use it).
	Authz *authz.Engine
	// KV is extension storage (set by wire_extkv.go); the migration module saves imported dashboards through it.
	KV *extkv.Service
	// ExtStore is the extension store (set by wire_extstore.go); the visualization module registers its id clash check on it.
	ExtStore *extstore.Service
	// Identity is the identity service (set by wire_auth.go when --auth is on, nil otherwise). Modules that store data about a person
	// register an erasure hook with Identity.OnUserRemoved (S-029); they are built after wire_auth by file name order.
	Identity *auth.Service
	// Agent is the assistant gateway (set by wire_agent.go, which is built before the identity module: its erasure hook is registered by wire_zerasure.go).
	Agent *agent.Service
}

type ServeEnv struct {
	Services *Services
	Home     string // data directory
	DBDir    string // directory for per-module SQLite files; empty means in-memory (no --db)
	BasePath string
	Dev      bool
	Log      *slog.Logger
	Store    store.Store
	Cat      *manifest.Catalog   // runtime catalog, hot-loaded by the extension store
	Deps     *extdeps.Service    // dependency resolver and extension point registry (ADR 0001)
	Ext      *extensions.Service // lets a module attach hooks such as the revocation gate
	Config   *config.Config      // resolved configuration (nil only in tests that build ServeEnv by hand)
	Flags    *flags.Service      // feature flags: declare with Flags.Namespace("area.") and evaluate with Enabled(ctx, key)
	// ProxyAuth is the trusted-proxy authenticator when --proxy-secret-file is set (nil otherwise). The identity
	// module attaches itself to it so proxied users get roles.
	ProxyAuth *httpapi.ProxyAuth
	// Late holds what must close after every module has closed: the vault. A module that writes while it shuts down (the audit log seals its
	// final head in the vault) needs it open. Closers run in registration order after all module closers (main.go).
	Late *closers
}

// ServeModule lets a feature area add its own flags and build an httpapi.Module without editing main.go.
// Register it from an init() in a wire_<area>.go file. Flags are declared on the serve FlagSet before parsing;
// Build runs after parsing. The returned Closer (may be nil) is closed on shutdown.
type ServeModule struct {
	Name  string
	Flags func(fs *flag.FlagSet) (build func(env ServeEnv) (httpapi.Module, io.Closer, error))
}

var serveModules []ServeModule

func RegisterServeModule(m ServeModule) { serveModules = append(serveModules, m) }

// serveHooks lets a module wrap the whole server (for example request tracing) without editing main.go further.
// Wrappers are applied in registration order. Both are no-ops until something registers.
type serveHooks struct {
	auth    []func([]httpapi.Authenticator) []httpapi.Authenticator
	handler []func(http.Handler) http.Handler
	// resourceMetadata is the OAuth protected resource metadata URL advertised on 401 responses ("" when OAuth is off).
	resourceMetadata string
}

var hooks serveHooks

func (h *serveHooks) wrapAuth(a []httpapi.Authenticator) []httpapi.Authenticator {
	for _, f := range h.auth {
		a = f(a)
	}
	return a
}

func (h *serveHooks) wrapHandler(next http.Handler) http.Handler {
	for _, f := range h.handler {
		next = f(next)
	}
	return next
}

// requireAuthz returns the authorization engine for a module that decides access, or an error that names the cause. Modules are built in file
// name order and the engine is built by wire_authz.go, so a module whose file sorts before it would otherwise start with a nil engine (and
// answer every request with an error, or worse). Failing at start makes the mistake impossible to miss (X34.2d-2).
func requireAuthz(env ServeEnv, module string) (*authz.Engine, error) {
	if env.Services == nil || env.Services.Authz == nil {
		return nil, fmt.Errorf("module %s needs the authorization engine, which is built by wire_authz.go: its wire_ file name must sort after wire_authz.go", module)
	}
	return env.Services.Authz, nil
}
