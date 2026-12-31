package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/secscan"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/extsrc"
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
		config.Key{Name: "registry.advisory_key_file", Type: config.String, Env: "NEBULA_REGISTRY_ADVISORY_KEY",
			Description: "Minisign public key file of the operator advisory key. A revocation entry signed by it is honoured for any non first-party id, whichever registry carried it. Keep it offline and separate from index and publisher keys."},
		config.Key{Name: "registry.revoke_namespaces", Type: config.List, Env: "NEBULA_REGISTRY_REVOKE_NAMESPACES",
			Description: "Id prefixes (each ends with a dot, such as acme.) whose unsigned revocations the --registry sources may publish. Without a grant a registry's unsigned revocations are ignored and audited; the nebula. namespace can never be granted (first-party ids are revoked only by the first-party key compiled into core). Sources in extensions.sources use their own revokeNamespaces setting."},
		config.Key{Name: "registry.allow_unsigned_index", Type: config.Bool, Default: false, Env: "NEBULA_REGISTRY_ALLOW_UNSIGNED_INDEX",
			Description: "DEVELOPMENT ONLY. Let --registry sources reached over http(s) serve an index without a signature (S-005). Off by default: a network registry needs registry.index_key_file. Local directories and file:// registries never need a key. The server logs a warning at start when this is on."},
		config.Key{Name: "registry.refresh", Type: config.Duration, Flag: "registry-refresh", Default: 15 * time.Minute, Min: ptr(int64(0)),
			Description: "How often to re-read registry indexes for revocations (0 disables)."},
		config.Key{Name: "extensions.sources", Type: config.JSON, Default: "[]", Env: "NEBULA_EXTENSIONS_SOURCES",
			Description: "Platform extension sources as a JSON list of {name, type, settings}. Types: registry (http, https or file registry), s3 (registry in a bucket prefix; credentialsRef env:<VAR> or file:<path>), localdir (a directory listed in extensions.local_dirs), builtin (the shipped catalog). `nebula config keys` and GET /v1/store/registry-types show each type's settings schema. Credentials are references only. Added to --registry sources; the first source overall is the default."},
		config.Key{Name: "extensions.local_dirs", Type: config.List, Env: "NEBULA_EXTENSIONS_LOCAL_DIRS",
			Description: "Server side directories of .nebulaext packages (each with an optional .minisig) offered as install sources named dir-<basename>. Only these directories can be used by a localdir source; packages are verified like any other source. Empty by default."},
		config.Key{Name: "extensions.upload.enabled", Type: config.Bool, Default: true,
			Description: "Allow admins to upload extension packages (POST /v1/extensions/upload)."},
		config.Key{Name: "extensions.registries.tenant_enabled", Type: config.Bool, Default: true,
			Description: "Let tenant admins add their own extension registries (POST /v1/store/registries). Operator registries (registry.sources, extensions.sources) are unaffected."},
		config.Key{Name: "extensions.upload.max_concurrent", Type: config.Int, Default: 2, Min: ptr(int64(1)), Max: ptr(int64(64)),
			Description: "Uploads processed at once, server wide. An upload is held in memory while it is checked; extra uploads are refused with 429 and Retry-After."},
		config.Key{Name: "extensions.upload.quota_bytes", Type: config.Int, Default: 256 << 20, Min: ptr(int64(1 << 20)),
			Description: "Bytes one tenant may keep in its upload registry. Over the quota the oldest uploads that no install references are pruned; if that is not enough the upload is refused with 413 upload_quota_exceeded."},
		config.Key{Name: "extensions.upload.quota_versions", Type: config.Int, Default: 50, Min: ptr(int64(1)),
			Description: "Package versions one tenant may keep in its upload registry (same pruning and refusal as extensions.upload.quota_bytes)."},
		config.Key{Name: "extensions.upload.max_bytes", Type: config.Int, Default: 32 << 20, Min: ptr(int64(1024)), Max: ptr(int64(256 << 20)),
			Description: "Largest accepted upload (compressed .nebulaext bytes). Larger bodies are refused with 413 while streaming."},
		config.Key{Name: "extensions.scan.mode", Type: config.String, Default: "enforce", Env: "NEBULA_EXTENSIONS_SCAN_MODE", Enum: []string{"enforce", "warn", "off"},
			Description: "Static security scan of every extension at install, update, upload and store admission (docs/SECURITY-SCANNING.md). enforce: a package with an unallowlisted high or critical finding is refused (403 security_scan_blocked), medium findings are admitted and shown in the approval data; warn: nothing is refused, findings are shown and audited; off: no scan. The result is stored with the extension version and shown by GET /v1/extensions/{id}."},
		config.Key{Name: "extensions.scan.allowlist", Type: config.String, Env: "NEBULA_EXTENSIONS_SCAN_ALLOWLIST",
			Description: "File with operator allowlist entries for the extension scan (JSON). Every entry needs a justification and the sha256 digest of the one reviewed package it covers (extension ids and paths are chosen by the package author, so an entry that does not pin the bytes would cover any package that claims them)."},
		config.Key{Name: "extensions.storage.type", Type: config.String, Default: "local", Env: "NEBULA_EXTENSIONS_STORAGE",
			Description: "Where installed extension packages are kept: local (a versioned directory, default <server.home>/packages) or s3 (a bucket). Every version is kept for rollback and checked against its sha256 whenever it is loaded."},
		config.Key{Name: "extensions.storage.settings", Type: config.JSON, Default: "{}", Env: "NEBULA_EXTENSIONS_STORAGE_SETTINGS",
			Description: "Settings of extensions.storage.type, validated against its schema. local: {\"path\": dir}. s3: {\"bucket\", \"prefix\", \"region\", \"endpoint\", \"credentialsRef\": \"env:VAR\" or \"file:path\"}. Never put credentials here."},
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
			if env.Services != nil {
				env.Services.Audit = al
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
			var advisory *sign.Keyring
			if f := env.Config.String("registry.advisory_key_file"); f != "" {
				raw, err := os.ReadFile(f)
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("registry advisory key: %w", err)
				}
				pk, err := sign.ParsePublicKey(string(raw))
				if err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("registry advisory key: %w", err)
				}
				advisory = sign.NewKeyring(pk)
			}
			allowUnsignedIndex := env.Config.Bool("registry.allow_unsigned_index")
			if allowUnsignedIndex && env.Log != nil {
				env.Log.Warn("registry.allow_unsigned_index is on: network registries may serve an unsigned index (anyone on the path can hide revocations). Development only.")
			}
			for _, spec := range regs { // fail at start, with the fix, not on the first install
				if _, u, ok := strings.Cut(spec, "="); ok && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) && ring == nil && !allowUnsignedIndex {
					return httpapi.Module{}, nil, fmt.Errorf("--registry %q is a network registry but no index signature key is configured: set registry.index_key_file (--registry-index-key), or for development only registry.allow_unsigned_index", spec)
				}
			}
			var platform []extsrc.Config
			if raw := string(env.Config.JSON("extensions.sources")); raw != "" && raw != "null" {
				var list []struct {
					Name     string          `json:"name"`
					Type     string          `json:"type"`
					Settings json.RawMessage `json:"settings"`
				}
				if err := json.Unmarshal([]byte(raw), &list); err != nil {
					return httpapi.Module{}, nil, fmt.Errorf("extensions.sources: %w", err)
				}
				for _, e := range list {
					if extsrc.NeedsIndexKey(e.Type, e.Settings, ring != nil, allowUnsignedIndex) {
						return httpapi.Module{}, nil, fmt.Errorf("extensions.sources %q reads a network registry but has no index signature key: set its settings.indexKey (the registry's public key), or registry.index_key_file for all registries, or for development only registry.allow_unsigned_index", e.Name)
					}
					platform = append(platform, extsrc.Config{Name: e.Name, Type: e.Type, Settings: e.Settings, Scope: extsrc.ScopePlatform})
				}
			}
			localDirs := env.Config.List("extensions.local_dirs")
			used := map[string]bool{}
			for _, d := range localDirs {
				name := dirSourceName(d, used)
				platform = append(platform, extsrc.Config{Name: name, Type: "localdir", Scope: extsrc.ScopePlatform, Settings: json.RawMessage(fmt.Sprintf(`{"path":%q}`, d))})
			}
			var vaultSecrets func() extsrc.SecretStore = func() extsrc.SecretStore {
				if env.Services == nil || env.Services.Secrets == nil {
					return nil
				}
				return env.Services.Secrets
			}
			senv := extsrc.Env{
				Home: env.Home, AllowedDirs: localDirs,
				HTTP: func() *http.Client { return netguard.NewClient(netguard.Options{}) },
				Secret: func(ctx context.Context, sc extsrc.Scope, ref string) (map[string]string, error) {
					return extsrc.ResolveSecret(ctx, vaultSecrets, sc, ref)
				},
				IndexKeys: ring, Scope: extsrc.ScopePlatform,
			}
			var pkgs extsrc.PackageStore
			if typ := env.Config.String("extensions.storage.type"); typ != "local" || string(env.Config.JSON("extensions.storage.settings")) != "{}" {
				settings := json.RawMessage(env.Config.JSON("extensions.storage.settings"))
				if pkgs, err = extsrc.NewStore(senv, typ, settings); err != nil {
					al.Close()
					return httpapi.Module{}, nil, fmt.Errorf("extensions.storage: %w", err)
				}
			} else if pkgs, err = extsrc.NewStore(senv, "local", nil); err != nil {
				al.Close()
				return httpapi.Module{}, nil, err
			}
			allow, err := secscan.LoadAllowlist(env.Config.String("extensions.scan.allowlist"))
			if err != nil {
				al.Close()
				return httpapi.Module{}, nil, fmt.Errorf("extensions.scan.allowlist: %w", err)
			}
			scanSvc, err := extscan.Open(extscan.Config{DBDir: env.DBDir, Mode: env.Config.String("extensions.scan.mode"), Allowlist: allow, Ceilings: wasmCeilings(env.Config),
				Log: func(msg string, args ...any) { env.Log.Warn(msg, args...) },
				Audit: func(ctx context.Context, action, target, outcome string, detail map[string]any) {
					if err := al.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); err != nil {
						env.Log.Warn("extension scan audit failed", "err", err)
					}
				}})
			if err != nil {
				al.Close()
				return httpapi.Module{}, nil, err
			}
			if env.Ext != nil {
				env.Ext.SetScanner(scanSvc)
				env.Ext.OnUninstall(func(_ context.Context, tn, id string) { scanSvc.Forget(tn, id) })
			}
			ecfg := extstore.Config{Notice: func(ctx context.Context, tn, key, tpl string, vars map[string]any) {
				if currentNotify != nil {
					currentNotify.Notice(ctx, tn, key, tpl, vars, "", true)
				}
			}, ResolveNotice: func(ctx context.Context, tn, key string, prefix bool) {
				if currentNotify != nil {
					currentNotify.ResolveNoticeKey(ctx, tn, key, prefix)
				}
			}, Scanner: scanSvc, DBDir: env.DBDir, Dir: filepath.Join(env.Home, "store"), DefaultAllowUnsigned: env.Dev, Catalog: env.Cat, Deps: env.Deps,
				AdvisoryKeys: advisory, RegistryRevokeNamespaces: env.Config.List("registry.revoke_namespaces"), Dev: env.Dev,
				PlatformSources: platform, SourceEnv: senv, Packages: pkgs, Secrets: vaultSecrets,
				MaxUploadBytes: env.Config.Int("extensions.upload.max_bytes"),
				ForbidUnsigned: !(env.Config.Bool("extensions.allow_unsigned") || env.Dev), TenantRegistriesDisabled: !env.Config.Bool("extensions.registries.tenant_enabled"),
				MaxConcurrentUploads: int(env.Config.Int("extensions.upload.max_concurrent")), UploadQuotaBytes: env.Config.Int("extensions.upload.quota_bytes"),
				UploadQuotaVersions: int(env.Config.Int("extensions.upload.quota_versions")), UploadsDisabled: !env.Config.Bool("extensions.upload.enabled"),
				Log: func(msg string, args ...any) { env.Log.Warn(msg, args...) }}
			svc, err := extstore.OpenWithState(ecfg,
				env.Store, al, func(st registry.State) ([]*registry.Client, error) {
					var out []*registry.Client
					for _, spec := range regs {
						name, u, ok := strings.Cut(spec, "=")
						if !ok || name == "" || name == "local" {
							return nil, fmt.Errorf("--registry %q: want name=URL (the name 'local' is reserved)", spec)
						}
						c, err := registry.New(name, u, registry.Options{HTTP: netguard.NewClient(netguard.Options{Timeout: 30 * time.Second}), IndexKeys: ring, AllowUnsignedIndex: allowUnsignedIndex, State: st})
						if err != nil {
							return nil, err
						}
						out = append(out, c)
					}
					return out, nil
				})
			if err != nil {
				scanSvc.Close()
				al.Close()
				return httpapi.Module{}, nil, err
			}
			if env.Ext != nil {
				env.Ext.SetGate(svc)
				env.Ext.SetFirstPartyCheck(svc.FirstParty)
				env.Ext.SetRegistrySearch(svc.SearchRegistries) // searchStore also lists what the registries offer, for an administrator (M2.7)
			}
			if env.Services != nil {
				env.Services.ExtStore = svc
			}
			if env.Deps != nil {
				env.Deps.SetAudit(al)
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			if refresh > 0 { // tenant subscriptions are read too (R145-01), so the loop runs even without an operator source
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
				return errors.Join(svc.Close(), scanSvc.Close(), al.Close())
			}), nil
		}
	}})
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// dirSourceName names the source of a local directory dir-<basename>, made unique and valid.
func dirSourceName(dir string, used map[string]bool) string {
	base := strings.ToLower(filepath.Base(filepath.Clean(dir)))
	var b strings.Builder
	for _, r := range base {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	name := "dir-" + strings.Trim(b.String(), "-")
	if len(name) > 40 {
		name = name[:40]
	}
	for n, base := 2, name; used[name]; n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	used[name] = true
	return name
}
