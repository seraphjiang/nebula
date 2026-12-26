package main

import (
	"flag"
	"io"
	"log/slog"
	"net/http"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/flags"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
)

// ServeEnv is what feature modules receive when `nebula serve` starts.
type ServeEnv struct {
	Home     string // data directory
	DBDir    string // directory for per-module SQLite files; empty means in-memory (no --db)
	BasePath string
	Dev      bool
	Log      *slog.Logger
	Store    store.Store
	Ext      *extensions.Service // lets a module attach hooks such as the revocation gate
	Config   *config.Config      // resolved configuration (nil only in tests that build ServeEnv by hand)
	Flags    *flags.Service      // feature flags: declare with Flags.Namespace("area.") and evaluate with Enabled(ctx, key)
	// ProxyAuth is the trusted-proxy authenticator when --proxy-secret-file is set (nil otherwise). The identity
	// module attaches itself to it so proxied users get roles.
	ProxyAuth *httpapi.ProxyAuth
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
