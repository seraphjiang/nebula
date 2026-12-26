package main

import (
	"flag"
	"io"
	"log/slog"

	"nebula.dev/nebula/core/server/config"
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
	Config   *config.Config // resolved configuration (nil only in tests that build ServeEnv by hand)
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
