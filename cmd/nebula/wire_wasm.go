package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"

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
	RegisterServeModule(ServeModule{Name: "wasmhost", Flags: func(fs *flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		enable := fs.Bool("wasm", false, "run sandboxed server-side (WASM) extensions found in the extensions directory")
		dir := fs.String("wasm-extensions", "", "directory scanned for extensions with a server entry (default <home>/extensions)")
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if !*enable {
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
			// Datasource and event services plug in here once M4 lands; until then those host operations
			// answer "unavailable" and the matching permissions are inert.
			h, err := wasmhost.New(wasmhost.Options{KV: kv, Logger: env.Log, CacheDir: cache})
			if err != nil {
				kv.Close()
				return httpapi.Module{}, nil, err
			}
			root := *dir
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
