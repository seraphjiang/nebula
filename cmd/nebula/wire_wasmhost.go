package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"
	"time"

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
		// Host ceilings for what a manifest may ask for in server.limits (R143-04). A manifest above one is refused at install and at load with a
		// plain message; nothing is clamped silently. The schema's own maximums (4095 MB, 10 min, 256 calls, 64 MB) bound every ceiling.
		config.Key{Name: "wasm.max_memory_mb", Type: config.Int, Default: 256, Min: ptr(int64(1)), Max: ptr(int64(4095)),
			Description: "Most memory (MB) a server extension's manifest may ask for in server.limits.memoryMb. Applies at restart and to installs."},
		config.Key{Name: "wasm.max_timeout", Type: config.Duration, Default: 30 * time.Second, Min: ptr(int64(1)), Max: ptr(int64(600)),
			Description: "Longest time per call a server extension's manifest may ask for in server.limits.timeoutMs."},
		config.Key{Name: "wasm.max_concurrent", Type: config.Int, Default: 32, Min: ptr(int64(1)), Max: ptr(int64(256)),
			Description: "Most calls in flight per extension a manifest may ask for in server.limits.maxConcurrent."},
		config.Key{Name: "wasm.max_response_kb", Type: config.Int, Default: 4096, Min: ptr(int64(1)), Max: ptr(int64(65536)),
			Description: "Largest response (KB) a manifest may ask for in server.limits.maxResponseKb."},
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
			opt := wasmhost.Options{KV: kv, Logger: env.Log, CacheDir: cache, Ceilings: wasmCeilings(env.Config)}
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
			wasmDrops = cat.Dropped() // R172-05: what this scan left out is told to the administrators too (wire_zdropped.go)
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

// wasmDrops is what the wasm host's own Scan of the extensions directory left out; wire_zdropped.go raises the notices for them.
var wasmDrops []manifest.Dropped

// wasmCeilings reads the operator's server limit ceilings (wasm.max_*); extstore admission uses the same values.
func wasmCeilings(c *config.Config) manifest.ServerCeilings {
	return manifest.ServerCeilings{MemoryMb: int(c.Int("wasm.max_memory_mb")), TimeoutMs: int(c.Duration("wasm.max_timeout") / time.Millisecond),
		MaxConcurrent: int(c.Int("wasm.max_concurrent")), MaxResponseKb: int(c.Int("wasm.max_response_kb"))}.WithDefaults()
}
