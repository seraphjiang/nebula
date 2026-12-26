package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/wasmhost"
)

// wasmCloser closes the host and the KV database on shutdown.
type wasmCloser struct {
	h  *wasmhost.Host
	kv *wasmhost.SQLiteKV
}

func (c wasmCloser) Close() error {
	c.h.Close(context.Background())
	return c.kv.Close()
}

func init() {
	config.Default.Register(
		config.Key{Name: "wasm.enabled", Type: config.Bool, Flag: "wasm",
			Description: "Run sandboxed server-side (WASM) extensions found in the extensions directory."},
		config.Key{Name: "wasm.extensions_dir", Type: config.String, Flag: "wasm-extensions", DefaultDoc: "<server.home>/extensions",
			Description: "Directory scanned for extensions with a server entry."},
	)
	RegisterServeModule(ServeModule{Name: "wasmhost", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if !env.Config.Bool("wasm.enabled") {
				return httpapi.Module{Name: "wasmhost"}, nil, nil
			}
			kv, err := wasmhost.OpenSQLiteKV(env.DBDir)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			cache := ""
			if env.DBDir != "" {
				cache = filepath.Join(env.DBDir, "wasm-cache")
			}
			// Datasource queries run as the calling principal through the datasource service (scopes, token
			// allowlist, tenant, budgets and audit all apply); events go to the in-process bus, tenant scoped.
			opt := wasmhost.Options{KV: kv, Logger: env.Log, CacheDir: cache}
			if env.Services != nil {
				if env.Services.Datasources != nil {
					opt.Datasources = datasource.HostQuerier{S: env.Services.Datasources}
				}
				if env.Services.Events != nil {
					opt.Events = env.Services.Events
				}
			}
			if env.Ext != nil {
				opt.Enabled = env.Ext.Enabled
			}
			h, err := wasmhost.New(opt)
			if err != nil {
				kv.Close()
				return httpapi.Module{}, nil, err
			}
			root := env.Config.String("wasm.extensions_dir")
			if root == "" {
				root = filepath.Join(env.Home, "extensions")
			}
			cat, errs := manifest.Scan(root)
			for _, e := range errs {
				env.Log.Warn("wasm: skipping extension", "err", e)
			}
			for _, e := range cat.All() {
				if ext, err := h.LoadManifest(context.Background(), e.Manifest, e.Dir); err != nil {
					env.Log.Warn("wasm: extension not loaded", "id", e.Manifest.ID, "err", err)
				} else if ext != nil {
					env.Log.Info("wasm: extension loaded", "id", e.Manifest.ID)
				}
			}
			return h.Module(), wasmCloser{h, kv}, nil
		}
	}})
}
