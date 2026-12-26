package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extstore"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
)

func init() {
	config.Default.Register(
		config.Key{Name: "registry.sources", Type: config.List, Repeat: true, Flag: "registry",
			Description: "Extension registries as name=URL (http, https, file or directory); the flag is repeatable and the first is the default."},
		config.Key{Name: "registry.index_key_file", Type: config.String, Flag: "registry-index-key", Env: "NEBULA_REGISTRY_INDEX_KEY",
			Description: "Minisign public key file; when set every registry index must be signed by it."},
		config.Key{Name: "registry.refresh", Type: config.Duration, Flag: "registry-refresh", Default: 15 * time.Minute, Min: ptr(int64(0)),
			Description: "How often to re-read registry indexes for revocations (0 disables)."},
	)
	RegisterServeModule(ServeModule{Name: "extstore", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			regs := env.Config.List("registry.sources")
			indexKey := env.Config.String("registry.index_key_file")
			refresh := env.Config.Duration("registry.refresh")
			al, err := audit.Open(env.DBDir)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			var ring *sign.Keyring
			if indexKey != "" {
				raw, err := os.ReadFile(indexKey)
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("registry index key: %w", err)
				}
				pk, err := sign.ParsePublicKey(string(raw))
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("registry index key: %w", err)
				}
				ring = sign.NewKeyring(pk)
			}
			svc, err := extstore.OpenWithState(extstore.Config{DBDir: env.DBDir, Dir: filepath.Join(env.Home, "store"), DefaultAllowUnsigned: env.Dev, Catalog: env.Cat, Deps: env.Deps},
				env.Store, al, func(st registry.State) ([]*registry.Client, error) {
					var out []*registry.Client
					for _, spec := range regs {
						name, u, ok := strings.Cut(spec, "=")
						if !ok || name == "" || name == "local" {
							return nil, fmt.Errorf("--registry %q: want name=URL (the name 'local' is reserved)", spec)
						}
						c, err := registry.New(name, u, registry.Options{IndexKeys: ring, State: st})
						if err != nil {
							return nil, err
						}
						out = append(out, c)
					}
					return out, nil
				})
			if err != nil {
				al.Close()
				return httpapi.Module{}, nil, err
			}
			if env.Ext != nil {
				env.Ext.SetGate(svc)
			}
			if env.Deps != nil {
				env.Deps.SetAudit(al)
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			if refresh > 0 && len(regs) > 0 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					t := time.NewTicker(refresh)
					defer t.Stop()
					for {
						select {
						case <-stop:
							return
						case <-t.C:
							ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
							if res, err := svc.Refresh(ctx); err != nil {
								env.Log.Warn("registry refresh failed", "err", err)
							} else if len(res.Revoked) > 0 {
								env.Log.Warn("extensions revoked", "revoked", res.Revoked, "affected", res.Affected)
							}
							cancel()
						}
					}
				}()
			}
			return extstore.Module(svc, al), closerFunc(func() error {
				close(stop)
				wg.Wait()
				return errors.Join(svc.Close(), al.Close())
			}), nil
		}
	}})
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }
