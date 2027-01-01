// Package extstore is the extension app store backend: install from a registry, signature and policy checks,
// the update flow (a new version waits as pending until an admin approves its new permissions), rollback,
// fleet-wide revocation and audit of every admin action. It plugs into the HTTP API as an httpapi.Module and
// into extensions.Service through the Gate hook.
package extstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"nebula.dev/nebula/core/server/extscan"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/pkg"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

var migrations = []string{`
CREATE TABLE trust_keys (
  tenant TEXT NOT NULL, key_id TEXT NOT NULL, pubkey TEXT NOT NULL, label TEXT NOT NULL,
  added_by TEXT NOT NULL, added_at TEXT NOT NULL, PRIMARY KEY (tenant, key_id));
CREATE TABLE tenant_policy (tenant TEXT PRIMARY KEY, allow_unsigned INTEGER NOT NULL);
CREATE TABLE versions (
  tenant TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL,
  status TEXT NOT NULL CHECK (status IN ('active','pending','previous','retired')),
  permissions TEXT NOT NULL, digest TEXT NOT NULL, signer TEXT NOT NULL, registry TEXT NOT NULL,
  dir TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY (tenant, ext_id, version));
CREATE TABLE revocations (
  registry TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, reason TEXT NOT NULL,
  seen_at TEXT NOT NULL, PRIMARY KEY (registry, ext_id, version));
CREATE TABLE registry_state (registry TEXT PRIMARY KEY, serial INTEGER NOT NULL, digest TEXT NOT NULL);
`, `
CREATE TABLE sources (
  tenant TEXT NOT NULL, name TEXT NOT NULL, type TEXT NOT NULL, settings TEXT NOT NULL,
  created_by TEXT NOT NULL, created_at TEXT NOT NULL, PRIMARY KEY (tenant, name));
`, `
CREATE TABLE revoked_digests (
  digest TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, reason TEXT NOT NULL, seen_at TEXT NOT NULL,
  PRIMARY KEY (digest, ext_id, version));
`, `
CREATE TABLE revocations_scoped (
  registry TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, signer TEXT NOT NULL, reason TEXT NOT NULL,
  seen_at TEXT NOT NULL, PRIMARY KEY (registry, ext_id, version, signer));
`, `
ALTER TABLE revocations ADD COLUMN signed INTEGER NOT NULL DEFAULT 0;
`, `
CREATE TABLE signer_pins (
  tenant TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, key_id TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('active','pending','retired')), via TEXT NOT NULL, from_key TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (tenant, ext_id, version, key_id));
CREATE UNIQUE INDEX signer_pins_active ON signer_pins (tenant, ext_id) WHERE state = 'active';
INSERT INTO signer_pins (tenant, ext_id, version, key_id, state, via, from_key, at)
  SELECT tenant, ext_id, version, signer, 'active', 'migrated', '', created_at FROM versions WHERE status = 'active' AND signer <> '';
`, `
-- R91-01: a row written before the signed flag was kept right (or before the upsert kept MAX(signed)) may stand for an advisory signed
-- entry that a registry listed again unsigned. Its authority is unknown, so it is treated as signed: only a signed withdrawal lifts it.
UPDATE revocations SET signed = 1 WHERE signed = 0;
`, `
-- R92-05: the public key an administrator confirmed when staging an update; it joins the trusted set only when the update is approved.
ALTER TABLE versions ADD COLUMN pending_key TEXT NOT NULL DEFAULT '';
`, `
-- X45.0d: the namespaces a trusted key may sign for, comma separated. Empty means the administrator trusted the key for every id (addTrustedKey).
-- A key added from a center listing is limited to the namespaces the center lists it for.
ALTER TABLE trust_keys ADD COLUMN namespaces TEXT NOT NULL DEFAULT '';
`, `
-- R145-01: revocations read from a tenant's own sources (a center or registry the tenant subscribed to). They bind only that tenant.
-- Sticky like the platform table: a row goes away only by a withdrawal from the same source.
CREATE TABLE tenant_revocations (
  tenant TEXT NOT NULL, registry TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, reason TEXT NOT NULL, seen_at TEXT NOT NULL,
  PRIMARY KEY (tenant, registry, ext_id, version));
`, `
-- R147-01: keys a tenant confirmed from a center listing before the namespaces column existed (label "center <registry>") have an empty
-- value, which means "every id". Give each of them the exact ids installed with that signer; a key that signed nothing gets "-", which
-- allows no id at all (never "every id"). Hand-added keys keep the empty value. A migration runs once, so this is idempotent by construction.
-- A later confirmation from the center unions the center's namespaces into the list (addTrustedKeyTx).
UPDATE trust_keys SET namespaces = COALESCE(
  (SELECT group_concat(DISTINCT v.ext_id) FROM versions v WHERE v.tenant = trust_keys.tenant AND upper(v.signer) = upper(trust_keys.key_id)), '-')
WHERE label LIKE 'center %' AND namespaces = '';
`}

type Config struct {
	// Notice tells the administrators of a tenant about an event of the store (a version blocked by the tenant's own source). Nil sends
	// nothing; the audit row and the revocations list carry the facts either way. It must never block and never carries a reason.
	Notice func(ctx context.Context, tenant, key, template string, vars map[string]any)
	// ResolveNotice closes the notice of one incident (its key; every key that starts with it when prefix) when the incident ends: a source that answers again, a block that is lifted. Nil does nothing.
	ResolveNotice func(ctx context.Context, tenant, key string, prefix bool)
	// SourceTimeout bounds one read of a tenant source (default 10 s); TenantTimeout all reads of one tenant per refresh (default 20 s).
	// One tenant's slow source can then never keep another tenant's revocations unread (R148-01).
	SourceTimeout, TenantTimeout time.Duration
	DBDir                        string // directory for the module SQLite files; empty means in-memory
	Dir                          string // where verified packages are extracted (shared, content addressed). Required.
	// DefaultAllowUnsigned is the tenant policy before an admin sets one (dev mode only). It needs Dev: a production start with
	// it set is refused (S-019), so a development configuration cannot reach a production binary by accident.
	DefaultAllowUnsigned bool
	// Dev says the server runs with --dev (loopback, well-known tokens).
	Dev        bool
	Registries []*registry.Client // wrapped as platform sources; the first one is the default
	Limits     pkg.Limits
	// PlatformSources are operator configured extension sources (config key extensions.sources), built through the
	// source type registry after Registries; the first source overall is the default.
	PlatformSources []extsrc.Config
	// SourceEnv is what source factories may use (netguard HTTP client, secret resolver, allowed directories...).
	// The service fills RegistryState, Uploads and Catalog.
	SourceEnv extsrc.Env
	// Packages keeps every installed package version (content addressed, integrity checked on load). Default: a local
	// versioned directory below Dir. Uploads defaults to Packages (isolated per tenant by namespace).
	Packages extsrc.PackageStore
	Uploads  extsrc.PackageStore
	// Secrets gives access to the credential vault for registry credentials (looked up lazily: the vault module is
	// built after this one). Nil or returning nil disables setRegistryCredentials.
	Secrets func() extsrc.SecretStore
	// ForbidUnsigned is the operator ceiling (config extensions.allow_unsigned false): no tenant policy can allow
	// unsigned extensions. A tenant setting can only narrow what the platform allows.
	ForbidUnsigned bool
	// TenantRegistriesDisabled refuses addRegistry (config extensions.registries.tenant_enabled false).
	TenantRegistriesDisabled bool
	// MaxConcurrentUploads bounds uploads being read at once, server wide (default 2); the rest get 429.
	MaxConcurrentUploads int
	// UploadQuotaBytes and UploadQuotaVersions bound what one tenant keeps in its upload registry (defaults 256 MiB, 50).
	// Beyond them the oldest versions that no install references are pruned; if that is not enough the upload is refused.
	UploadQuotaBytes    int64
	UploadQuotaVersions int
	// UploadsDisabled turns off uploadExtension (config extensions.upload.enabled).
	UploadsDisabled bool
	// MaxUploadBytes bounds an uploaded package (compressed); 0 means 32 MiB.
	MaxUploadBytes int64
	// Log receives operational warnings (a stored version failed its integrity check at startup). Optional.
	Log func(msg string, args ...any)
	// AdvisoryKeys is the operator advisory ring (config registry.advisory_key_file): a revocation entry signed by one of
	// these keys is honoured for any non-first-party id, whichever registry carried it.
	AdvisoryKeys *sign.Keyring
	// FirstPartyKeys overrides the first-party ring compiled into core (tests only). Ids in the nebula. namespace can be
	// revoked only by an entry signed with a first-party key; no registry grant, advisory key or pin reaches them.
	FirstPartyKeys *sign.Keyring
	// RegistryRevokeNamespaces is the operator grant for the registries given as Registries (config registry.revoke_namespaces):
	// id prefixes (such as "acme.") whose unsigned revocations they may publish. Sources configured through PlatformSources
	// carry their own "revokeNamespaces" setting.
	RegistryRevokeNamespaces []string
	// Catalog, when set, is hot-loaded: installs, approvals and rollbacks appear in boot and asset serving at
	// once, and the active versions found in the database are loaded at startup.
	Catalog *manifest.Catalog
	// Deps, when set, enforces extension dependencies on install, update and rollback and offers this
	// store's registries as a source of dependencies to the planner.
	Deps *extdeps.Service
	// Scanner is the static security scan (X29.3). Every package that reaches verify (registry, upload, local
	// directory) is scanned before it can be installed or staged; nil disables it (unit tests of other areas).
	Scanner *extscan.Service
}

type Service struct {
	cfg   Config
	db    *sql.DB
	st    store.Store
	audit *audit.Log
	mgr   *extsrc.Manager
	pkgs  extsrc.PackageStore
	upSem chan struct{}
	now   func() time.Time

	mu      sync.RWMutex
	revoked map[string]string            // "id@version" or "id@*" -> reason
	scoped  map[string]map[string]string // "id@version" or "id@*" -> signer key id -> reason (R44-03)
	tenRev  map[string]map[string]string // tenant -> "id@version" or "id@*" -> reason, from the tenant's own sources (R145-01)
	rotate  uint64                       // start offset of the next tenant refresh (R148-01)
	srcFail map[string]int               // tenant|source -> consecutive failed reads
	rejSeen map[string]bool              // tenant revocation entries already logged as outside the grants (once per process)

	checks []func(ctx context.Context, m *manifest.Manifest) error

	searchMu       sync.Mutex
	searchCache    map[string]searchEntry // registry listings kept for the store search (sources.go)
	searchListFn   searchList             // tests replace how one registry is asked
	searchDeadline time.Duration          // tests shorten the overall deadline
	hold           func(ctx context.Context, m *manifest.Manifest) (func(), error)
}

// OnInstallCheck registers a check that runs on every path that can put a manifest in front of a tenant: upload review,
// install, staging an update, approving it and rollback (the same hook extensions.Service runs for local installs).
// A returned error refuses the operation before anything is written. The visualization id and alias clash check
// (core/server/viz) is registered here and there, so no path skips it (R41-03). Register at start-up, before serving.
func (s *Service) OnInstallCheck(f func(ctx context.Context, m *manifest.Manifest) error) {
	s.checks = append(s.checks, f)
}

// OnInstallHold registers the claim a real (not dry) install takes on what its manifest declares until it ends (R186-04, extensions.Service.ClaimSurfaces):
// two installs started together cannot both pass the clash check. Register at start-up, before serving.
func (s *Service) OnInstallHold(f func(ctx context.Context, m *manifest.Manifest) (func(), error)) {
	s.hold = f
}

// holdSurfaces takes the install claim of OnInstallHold for an operation that writes (not a dry run), or nothing when no hook is registered; call the
// returned release with defer (R187-04: approval, staging, rollback and a dependency install hold their surfaces like an install does).
func (s *Service) holdSurfaces(ctx context.Context, m *manifest.Manifest) (func(), error) {
	if s.hold == nil {
		return func() {}, nil
	}
	return s.hold(ctx, m)
}

func (s *Service) runChecks(ctx context.Context, m *manifest.Manifest) error {
	for _, chk := range s.checks {
		if err := chk(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// Open creates the service with registry clients that are already built (tests, no replay persistence).
func Open(cfg Config, st store.Store, al *audit.Log) (*Service, error) {
	return OpenWithState(cfg, st, al, func(registry.State) ([]*registry.Client, error) { return cfg.Registries, nil })
}

func (s *Service) Close() error { return s.db.Close() }

// DBState persists registry replay state in this service's database, so a restart cannot be used to roll
// a registry back.
type DBState struct{ DB *sql.DB }

func (d DBState) Seen(ctx context.Context, r string) (int64, string, bool, error) {
	var serial int64
	var digest string
	err := d.DB.QueryRowContext(ctx, `SELECT serial, digest FROM registry_state WHERE registry = ?`, r).Scan(&serial, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	return serial, digest, err == nil, err
}
func (d DBState) Record(ctx context.Context, r string, serial int64, digest string) error {
	_, err := d.DB.ExecContext(ctx, `INSERT INTO registry_state (registry, serial, digest) VALUES (?,?,?)
		ON CONFLICT(registry) DO UPDATE SET serial = excluded.serial, digest = excluded.digest`, r, serial, digest)
	return err
}

// OpenWithState opens the database first, then asks build for the registry clients, handing it a State
// that persists replay protection in that database (so a restart cannot be used to roll a registry back).
func OpenWithState(cfg Config, st store.Store, al *audit.Log, build func(registry.State) ([]*registry.Client, error)) (*Service, error) {
	if cfg.Dir == "" {
		return nil, errors.New("extstore: package directory is required")
	}
	if cfg.DefaultAllowUnsigned && !cfg.Dev {
		return nil, errors.New("extstore: the tenant default allow_unsigned=true is a development default and this server was not started with --dev; refusing to start. " +
			"Run with --dev on loopback for development, or leave unsigned extensions off (tenants then need signed packages). " +
			"To allow unsigned extensions deliberately, set extensions.allow_unsigned=true in the configuration file: that is the operator ceiling, and tenant admins still opt in per tenant")
	}
	db, err := store.OpenModuleDB(cfg.DBDir, "extstore", migrations)
	if err != nil {
		return nil, err
	}
	if cfg.Registries, err = build(DBState{DB: db}); err != nil {
		db.Close()
		return nil, err
	}
	s := &Service{cfg: cfg, db: db, st: st, audit: al, now: time.Now}
	if cfg.MaxConcurrentUploads <= 0 {
		cfg.MaxConcurrentUploads = 2
	}
	if cfg.UploadQuotaBytes <= 0 {
		cfg.UploadQuotaBytes = 256 << 20
	}
	if cfg.UploadQuotaVersions <= 0 {
		cfg.UploadQuotaVersions = 50
	}
	s.cfg = cfg
	s.upSem = make(chan struct{}, cfg.MaxConcurrentUploads)
	if s.pkgs = cfg.Packages; s.pkgs == nil {
		if s.pkgs, err = extsrc.NewLocalStore(filepath.Join(cfg.Dir, "_packages")); err != nil {
			db.Close()
			return nil, err
		}
	}
	env := cfg.SourceEnv
	env.RegistryState, env.Catalog = DBState{DB: db}, cfg.Catalog
	if env.Uploads = cfg.Uploads; env.Uploads == nil && !cfg.UploadsDisabled {
		env.Uploads = s.pkgs
	}
	s.mgr = extsrc.NewManager(env, s)
	for _, r := range cfg.Registries {
		if err := s.mgr.AddPlatform(extsrc.FromRegistry(r).WithRevokeNamespaces(cfg.RegistryRevokeNamespaces)); err != nil {
			db.Close()
			return nil, err
		}
	}
	for _, c := range cfg.PlatformSources {
		if err := s.mgr.BuildPlatform(c.Type, c.Name, c.Settings); err != nil {
			db.Close()
			return nil, err
		}
	}
	if cfg.Deps != nil {
		cfg.Deps.SetSourceProvider(s.depSources)
	}
	if err := s.loadRevocations(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.loadCatalog(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// publish hot-loads one extracted version into the runtime catalog and points the tenant at it. The dir name is
// "<version>-<digest>", which is the content address used in asset URLs.
func (s *Service) publish(tn, id, dir string) error {
	if s.cfg.Catalog == nil {
		return nil
	}
	// R172-01: this is content that was installed (the install paths hold the name rules); restoring it must not apply a rule that is newer than the install
	m, err := manifest.LoadLenient(dir)
	if err != nil {
		err = fmt.Errorf("catalog: %s: %w", dir, err)
		s.notLoaded(tn, id, dir, err)
		return err
	}
	if m.ID != id {
		err := fmt.Errorf("catalog: %s holds %s, expected %s", dir, m.ID, id)
		s.notLoaded(tn, id, dir, err)
		return err
	}
	if err := s.cfg.Catalog.Put(&manifest.Entry{Manifest: m, Dir: dir, Rev: filepath.Base(dir)}); err != nil {
		s.notLoaded(tn, id, dir, err)
		return err
	}
	s.cfg.Catalog.Assign(tn, id, filepath.Base(dir))
	if len(id) > manifest.MaxExtensionIDLen { // installed before the cap: it keeps running and the workspace's administrators are told (R177-02b)
		s.cfg.Catalog.RecordDrop(manifest.Dropped{ID: id, Dir: dir, Reason: "extension id is longer than the install limit", Version: filepath.Base(dir), Category: "id-length", Tenants: []string{tn}, Loaded: true})
	}
	return nil
}

func (s *Service) logf(msg string, args ...any) {
	if s.cfg.Log != nil {
		s.cfg.Log(msg, args...)
	}
}

// notLoaded records a version of an extension that could not be put into the catalog for one workspace, so the administrators of that workspace are told
// (R172-01, R172-03) and the log has the reason. The extension id is the one the store knows, never text from the package.
func (s *Service) notLoaded(tn, id, dir string, err error) {
	if s.cfg.Catalog != nil {
		s.cfg.Catalog.RecordDrop(manifest.Dropped{ID: id, Dir: dir, Reason: err.Error(), Version: filepath.Base(dir), Category: manifest.DropCategory(err), Tenants: []string{tn}})
	}
}

// ensure makes sure dir holds exactly the stored package: it reads the package from the package store (digest
// checked), and re-extracts when the directory is missing or differs. A version the store cannot vouch for is never
// loaded. Installs made before package storage existed have no stored copy; their directory is used as is.
func (s *Service) ensure(ctx context.Context, id, version, digest, dir string) error {
	return s.ensureAs(ctx, id, version, digest, dir, false)
}

// ensureAs is ensure; strict reads the package as an install does (the name rules too). Approving a staged version is a new install decision (R173-04), so
// it is strict; restore and rollback return to what was already installed and are lenient (R172-01).
func (s *Service) ensureAs(ctx context.Context, id, version, digest, dir string, strict bool) error {
	b, _, err := s.pkgs.Get(ctx, id, version, digest)
	if errors.Is(err, extsrc.ErrNotFound) {
		if _, serr := os.Stat(dir); serr == nil {
			return nil
		}
		return fmt.Errorf("package %s@%s is missing from the package store and its directory is gone", id, version)
	}
	if err != nil {
		return err
	}
	read := pkg.ReadInstalled // R172-01: a package already installed is read the way a restart reads it
	if strict {
		read = pkg.Read
	}
	pk, err := read(b, s.cfg.Limits)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		if pk.VerifyDir(dir) == nil {
			return nil
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return pk.Extract(dir)
}

// activate verifies the stored version, then points the tenant at it in the runtime catalog.
func (s *Service) activate(ctx context.Context, tn, id, version, digest, dir string) error {
	if err := s.ensure(ctx, id, version, digest, dir); err != nil {
		s.notLoaded(tn, id, dir, err)
		return err
	}
	return s.publish(tn, id, dir)
}

// loadCatalog restores every tenant's active version into the catalog after a restart. A version whose files
// are gone is skipped with the tenant left without content (it will not boot) rather than failing startup.
func (s *Service) loadCatalog(ctx context.Context) error {
	if s.cfg.Catalog == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, ext_id, version, digest, dir FROM versions WHERE status = 'active'`)
	if err != nil {
		return err
	}
	type ent struct{ tn, id, version, digest, dir string }
	var all []ent
	for rows.Next() {
		var e ent
		if err := rows.Scan(&e.tn, &e.id, &e.version, &e.digest, &e.dir); err != nil {
			rows.Close()
			return err
		}
		all = append(all, e)
	}
	rows.Close()
	for _, e := range all {
		if err := s.activate(ctx, e.tn, e.id, e.version, e.digest, e.dir); err != nil && s.cfg.Log != nil {
			// The tenant is left without content for this extension (it will not boot) rather than running bytes
			// that fail their integrity check.
			s.cfg.Log("stored extension version not loaded", "tenant", e.tn, "id", e.id, "version", e.version, "err", err.Error())
		}
	}
	return rows.Err()
}

// ---- API types ----

type VersionInfo struct {
	Version        string    `json:"version"`
	Status         string    `json:"status"`
	Permissions    []string  `json:"permissions"`
	NewPermissions []string  `json:"newPermissions"`
	Digest         string    `json:"digest"`
	Signer         string    `json:"signer,omitempty"`
	Signed         bool      `json:"signed"`
	Registry       string    `json:"registry"`
	Revoked        bool      `json:"revoked"`
	CreatedAt      time.Time `json:"createdAt"`
	// SignerVia says how the signer of a pending version relates to the key pinned for the extension: same, rotation (the pinned key named it),
	// admin (the admin accepted it) or first (nothing was pinned). The approval dialog shows a change of signer prominently (S-004).
	SignerVia string `json:"signerVia,omitempty"`
	// TrustsKey is the id of a signer key that approving this pending version adds to the keys trusted for every source of the workspace (R93-09).
	// The approval dialog shows it, so the administrator knows approving is also a trust decision.
	TrustsKey string `json:"trustsKey,omitempty"`
	// Security is the static scan result of this version (X29.3): shown in the approval dialog before the admin approves.
	Security *extscan.Summary `json:"security,omitempty"`
}

type ExtensionVersions struct {
	ID                string       `json:"id"`
	Active            *VersionInfo `json:"active"`
	Pending           *VersionInfo `json:"pending"`
	Previous          *VersionInfo `json:"previous"`
	RollbackAvailable bool         `json:"rollbackAvailable"`
}

type InstallRequest struct {
	// WithDependencies confirms that missing required dependencies are installed first (blocked, no grants).
	WithDependencies bool              `json:"withDependencies"`
	Confirm          string            `json:"confirm"` // the plan token (see extdeps.InstallToken)
	Sources          map[string]string `json:"sources"` // extension id -> source where several offer it
	ExpectDigest     string            `json:"-"`       // set by the dependency installer: the digest the plan pinned
	Version          string            `json:"version"`
	Registry         string            `json:"registry"`
	AllowUnsigned    bool              `json:"allowUnsigned"`
	GrantPermissions []string          `json:"grantPermissions"`
	// TrustSigner is the key id (16 hex digits) of a publisher key the administrator confirms to trust for this install. Only a center source
	// can supply the key (from its signed index, for the namespace of the id); the key joins the tenant's trusted keys with an audit row.
	TrustSigner string `json:"trustSigner"`
}

type UpdateRequest struct {
	Version       string `json:"version"`
	Registry      string `json:"registry"`
	AllowUnsigned bool   `json:"allowUnsigned"`
	// AcceptSigner is the key id of a signer other than the one pinned for the extension that the admin accepts for this update after
	// checking it out of band. Without it, a release signed by another key is refused with signer_changed unless the pinned key named the new one.
	AcceptSigner string `json:"acceptSigner"`
	// TrustSigner works as in InstallRequest: a key the center lists for the id's namespace, trusted after the update passed every check.
	// It does not replace the signer pin: a signer other than the pinned one still needs a rotation statement or AcceptSigner.
	TrustSigner string `json:"trustSigner"`
}

type ApproveRequest struct {
	Version          string   `json:"version"`
	GrantPermissions []string `json:"grantPermissions"`
}

type TrustedKey struct {
	KeyID     string    `json:"keyId"`
	PublicKey string    `json:"publicKey"`
	Label     string    `json:"label"`
	AddedBy   string    `json:"addedBy"`
	AddedAt   time.Time `json:"addedAt"`
	// Namespaces is what the key may sign: empty means every id (the administrator trusted it); otherwise id prefixes ending in a dot and
	// exact ids. Scope says the same in plain words.
	Namespaces []string `json:"namespaces"`
	Scope      string   `json:"scope"`
}

type Policy struct {
	AllowUnsigned bool `json:"allowUnsigned"`
	// BlockedByOperator is true when the platform forbids unsigned extensions (config extensions.allow_unsigned).
	BlockedByOperator bool `json:"blockedByOperator"`
	// ScanMode is the operator setting extensions.scan.mode (enforce, warn or off). Admins see a notice when it is not enforce (R44-04).
	ScanMode    string       `json:"scanMode"`
	TrustedKeys []TrustedKey `json:"trustedKeys"`
}

type Revocation struct {
	Registry string    `json:"registry"`
	ID       string    `json:"id"`
	Version  string    `json:"version"`
	Reason   string    `json:"reason"`
	SeenAt   time.Time `json:"seenAt"`
}

type RefreshResult struct {
	Registries int          `json:"registries"`
	Errors     []string     `json:"errors"`
	Rejected   []string     `json:"rejected"` // revocation entries ignored because the source had no authority over the id
	Revoked    []Revocation `json:"revoked"`
	Affected   []string     `json:"affected"` // "tenant: id@version" installs now disabled
}

// ---- helpers ----

func admin(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("no authenticated principal")
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("admin_required", "this operation needs the admin scope", "Use a token or role with the admin scope.")
	}
	return p, nil
}

func (s *Service) record(ctx context.Context, action, target string, err error, detail map[string]any) error {
	out := "ok"
	if err != nil {
		out = "failed"
		var ae *apierr.Error
		if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusUnauthorized) {
			out = "denied"
		}
		if detail == nil {
			detail = map[string]any{}
		}
		detail["error"] = err.Error()
	}
	if aerr := s.audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: out, Detail: detail}); aerr != nil {
		if err == nil {
			return fmt.Errorf("audit log write failed: %w", aerr)
		}
	}
	return err
}

func (s *Service) src(ctx context.Context, name string) (extsrc.Source, error) {
	if name == "local" {
		return nil, apierr.Validation("the 'local' registry is installed with installExtension", "Pass a registry name from your server configuration, or 'upload'.")
	}
	r, err := s.mgr.Resolve(ctx, name)
	switch {
	case errors.Is(err, extsrc.ErrNotFound) && name == "":
		return nil, apierr.NotFound("no remote registry is configured", "Start the server with --registry name=URL, or add one with addRegistry.")
	case errors.Is(err, extsrc.ErrNotFound):
		return nil, apierr.NotFound("registry "+name+" is not configured", "List the registries with listRegistries.")
	case err != nil:
		return nil, apierr.Validation("registry "+name+" is not usable: "+err.Error(), "")
	}
	return r, nil
}

// Manager exposes the source registry (platform sources, tenant sources, uploads).
func (s *Service) Manager() *extsrc.Manager { return s.mgr }

func missing(want, have []string) []string {
	var out []string
	for _, w := range want {
		if !slices.Contains(have, w) {
			out = append(out, w)
		}
	}
	return out
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	slices.Sort(out)
	return out
}

// ---- policy and trusted keys ----

func (s *Service) allowUnsigned(ctx context.Context, tn string) bool {
	if s.cfg.ForbidUnsigned {
		return false // operator ceiling: a tenant can only narrow it
	}
	var v int
	if err := s.db.QueryRowContext(ctx, `SELECT allow_unsigned FROM tenant_policy WHERE tenant = ?`, tn).Scan(&v); err != nil {
		return s.cfg.DefaultAllowUnsigned
	}
	return v == 1
}

func (s *Service) keyring(ctx context.Context, tn string) (*sign.Keyring, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT pubkey FROM trust_keys WHERE tenant = ?`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []sign.PublicKey
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if pk, err := sign.ParsePublicKey(raw); err == nil {
			keys = append(keys, pk)
		}
	}
	return sign.NewKeyring(keys...), rows.Err()
}

func (s *Service) scanMode() string {
	if s.cfg.Scanner == nil {
		return extscan.ModeOff
	}
	return s.cfg.Scanner.Mode()
}

func (s *Service) GetPolicy(ctx context.Context) (Policy, error) {
	p, err := admin(ctx)
	if err != nil {
		return Policy{}, err
	}
	pol := Policy{AllowUnsigned: s.allowUnsigned(ctx, p.TenantID), TrustedKeys: []TrustedKey{}, BlockedByOperator: s.cfg.ForbidUnsigned, ScanMode: s.scanMode()}
	rows, err := s.db.QueryContext(ctx, `SELECT key_id, pubkey, label, added_by, added_at, namespaces FROM trust_keys WHERE tenant = ? ORDER BY key_id`, p.TenantID)
	if err != nil {
		return pol, err
	}
	defer rows.Close()
	for rows.Next() {
		var k TrustedKey
		var at, ns string
		if err := rows.Scan(&k.KeyID, &k.PublicKey, &k.Label, &k.AddedBy, &at, &ns); err != nil {
			return pol, err
		}
		k.AddedAt, _ = time.Parse(time.RFC3339Nano, at)
		k.Namespaces, k.Scope = keyScope(ns)
		pol.TrustedKeys = append(pol.TrustedKeys, k)
	}
	return pol, rows.Err()
}

func (s *Service) SetAllowUnsigned(ctx context.Context, allow bool, dry bool) (Policy, error) {
	p, err := admin(ctx)
	if err != nil {
		return Policy{}, err
	}
	if allow && s.cfg.ForbidUnsigned {
		return Policy{}, s.record(ctx, "store.policy.set", "allowUnsigned", apierr.Forbidden("unsigned_blocked_by_operator", "this server does not allow unsigned extensions", "The operator can lift this with the config key extensions.allow_unsigned. Sign the package and trust the publisher's key instead."), nil)
	}
	if !dry {
		if _, err := s.db.ExecContext(ctx, `INSERT INTO tenant_policy (tenant, allow_unsigned) VALUES (?,?)
			ON CONFLICT(tenant) DO UPDATE SET allow_unsigned = excluded.allow_unsigned`, p.TenantID, b2i(allow)); err != nil {
			return Policy{}, err
		}
		if err := s.record(ctx, "store.policy.set", "allowUnsigned", nil, map[string]any{"allowUnsigned": allow}); err != nil {
			return Policy{}, err
		}
	}
	pol, err := s.GetPolicy(ctx)
	if dry {
		pol.AllowUnsigned = allow
	}
	return pol, err
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Service) AddTrustedKey(ctx context.Context, publicKey, label string, dry bool) (TrustedKey, error) {
	p, err := admin(ctx)
	if err != nil {
		return TrustedKey{}, err
	}
	pk, perr := sign.ParsePublicKey(publicKey)
	if perr != nil {
		return TrustedKey{}, apierr.Validation("That is not a minisign public key.", "Paste the whole .pub file of the publisher, or only its second line of letters and digits.")
	}
	k := TrustedKey{KeyID: pk.ID.String(), PublicKey: pk.String(), Label: label, AddedBy: p.UserID, AddedAt: s.now().UTC()}
	if dry {
		return k, nil
	}
	// an administrator's own decision trusts the key for every id, also when it was added from a center listing before (namespaces cleared)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO trust_keys (tenant, key_id, pubkey, label, added_by, added_at, namespaces) VALUES (?,?,?,?,?,?, '')
		ON CONFLICT(tenant, key_id) DO UPDATE SET label = excluded.label, namespaces = ''`, p.TenantID, k.KeyID, k.PublicKey, label, p.UserID, k.AddedAt.Format(time.RFC3339Nano)); err != nil {
		return k, err
	}
	return k, s.record(ctx, "store.trust.add", k.KeyID, nil, map[string]any{"label": label})
}

// addTrustedKeyTx adds a confirmed key to the tenant's trusted set inside the caller's transaction (R92-05): the key is trusted only if the
// install or the approval it belongs to commits.
func (s *Service) addTrustedKeyTx(ctx context.Context, tx *sql.Tx, tn, user string, pk sign.PublicKey, label string, namespaces []string) error {
	// A key already trusted without limits stays so (the administrator decided that earlier); a limited key gains the new namespaces.
	var have string
	switch err := tx.QueryRowContext(ctx, `SELECT namespaces FROM trust_keys WHERE tenant = ? AND key_id = ?`, tn, pk.ID.String()).Scan(&have); {
	case err == sql.ErrNoRows:
		have = strings.Join(namespaces, ",")
	case err != nil:
		return err
	case have != "":
		have = strings.Join(unionStrings(strings.Split(have, ","), namespaces), ",")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO trust_keys (tenant, key_id, pubkey, label, added_by, added_at, namespaces) VALUES (?,?,?,?,?,?,?)
		ON CONFLICT(tenant, key_id) DO UPDATE SET label = CASE WHEN trust_keys.namespaces = '' THEN trust_keys.label ELSE excluded.label END, namespaces = excluded.namespaces`, tn, pk.ID.String(), pk.String(), label, user, s.now().UTC().Format(time.RFC3339Nano), have)
	return err
}

// noIDs in trust_keys.namespaces means the key may sign no id at all (a legacy center key that signed nothing yet); empty means every id.
const noIDs = "-"

func unionStrings(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range append(append([]string{}, a...), b...) {
		if x != "" && x != noIDs && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// nsAllows reports whether id is inside one of the namespaces: an entry ending in a dot is a prefix, any other entry is one exact id.
func nsAllows(namespaces []string, id string) bool {
	for _, n := range namespaces {
		if (strings.HasSuffix(n, ".") && strings.HasPrefix(id, n) && len(id) > len(n)) || n == id {
			return true
		}
	}
	return false
}

// centerNamespaces are the namespaces a trusted center key is limited to: the ones the center lists it for within this source's grants; when
// the listing cannot be read again (the key is being approved later), the one extension it was confirmed for.
func (s *Service) centerNamespaces(ctx context.Context, src extsrc.Source, id string, pk sign.PublicKey) []string {
	if cs, ok := src.(*extsrc.CenterSource); ok {
		if ns, err := cs.NamespacesOfKey(ctx, pk.ID.String()); err == nil && len(ns) > 0 && nsAllows(ns, id) {
			return ns
		}
	}
	return []string{id}
}

// guardIdentity is the one rule between a package's id and who vouches for it (S-004, X45.0d), run on every store path that takes a package
// (verify) and at upload:
//  1. the reserved ids (nebula., core.) install only from an operator source or when the signer is a first-party release key; a tenant's
//     uploads, a tenant's registries, a center and a key the administrator trusted can never put a first-party id on a workspace;
//  2. a trusted key that was added from a center listing signs only inside the namespaces the center lists it for.
//
// confirmed are keys the administrator named for this install: they are center-listed for this id by construction.
func (s *Service) guardIdentity(ctx context.Context, tn, srcName, id, signer string, confirmed []sign.PublicKey) error {
	if manifest.IsReservedID(id) {
		first := false
		if kid, err := sign.ParseKeyID(signer); err == nil && signer != "" && s.firstPartyKeyring().Has(kid) {
			first = true
		}
		if !first && s.sourceTrust(ctx, srcName) != extdeps.TrustOperator {
			return apierr.Forbidden("reserved_namespace", id+" is a reserved first-party id and cannot be installed from "+srcName,
				"Ids that start with nebula. or core. belong to the project's own extensions; choose an id of your own, such as yourcompany.name.")
		}
		return nil
	}
	if signer == "" {
		return nil
	}
	for _, k := range confirmed {
		if strings.EqualFold(k.ID.String(), signer) {
			return nil
		}
	}
	var ns string
	if err := s.db.QueryRowContext(ctx, `SELECT namespaces FROM trust_keys WHERE tenant = ? AND key_id = ?`, tn, strings.ToUpper(signer)).Scan(&ns); err != nil || ns == "" {
		return nil // not a stored key, or one the administrator trusted for everything
	}
	if !nsAllows(strings.Split(ns, ","), id) {
		return apierr.Forbidden("signer_outside_namespace", "the key that signed "+id+" was trusted only for "+strings.ReplaceAll(ns, ",", ", ")+", which does not include this extension",
			"Trust the publisher's key for every extension with addTrustedKey if you really mean that, or install this extension from its own publisher.")
	}
	return nil
}

// centerSignerKey returns the publisher key a center lists for the namespace of id, for a key id the administrator named in the install
// request (the confirmation the install dialog collects after showing the fingerprint). It is trusted for that install only until it succeeds.
func (s *Service) centerSignerKey(ctx context.Context, src extsrc.Source, id, keyID string) (sign.PublicKey, error) {
	cs, ok := src.(*extsrc.CenterSource)
	if !ok {
		return sign.PublicKey{}, apierr.Validation("trustSigner is only for a center source", "Trust other publishers' keys with addTrustedKey.")
	}
	if _, perr := sign.ParseKeyID(keyID); perr != nil {
		return sign.PublicKey{}, apierr.Validation("trustSigner must be a key id of 16 hex digits", "")
	}
	pk, err := cs.SignerKey(ctx, id, keyID)
	if err != nil {
		return sign.PublicKey{}, apierr.Forbidden("signer_not_listed", err.Error(), "Only a key the center lists for this extension's namespace can be trusted this way.")
	}
	return pk, nil
}

// ReviewRegistryExtension is what the install dialog shows before anything is stored: permission words, signer fingerprint, scan result,
// dependencies. Only center sources have it; every check of an install (namespaces, attestation, listed signer) ran on the way.
func (s *Service) ReviewRegistryExtension(ctx context.Context, registry, id, version string) (*extsrc.Review, error) {
	p, err := admin(ctx)
	if err != nil {
		return nil, err
	}
	src, err := s.src(ctx, registry)
	if err != nil {
		return nil, err
	}
	cs, ok := src.(*extsrc.CenterSource)
	if !ok {
		return nil, apierr.Validation("registry "+registry+" is not a center subscription", "Install from it directly; only center sources have a review.")
	}
	ring, err := s.keyring(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	// the center lists its signers; the dialog offers to trust the listed one, so verification here uses the listed key as well as the trusted set
	keys := ring
	if pks, kerr := cs.ListedSigners(ctx, id); kerr == nil && len(pks) > 0 {
		keys = sign.NewKeyring(append(pks, ring.All()...)...)
	}
	rv, err := cs.Review(ctx, id, version, keys, s.cfg.Scanner)
	switch {
	case errors.Is(err, extsrc.ErrNotFound), errors.Is(err, extsrc.ErrOutsideNamespaces):
		return nil, apierr.NotFound(id+" is not offered by "+registry, "Use listRegistryExtensions.")
	case err != nil:
		return nil, apierr.Conflict("review_failed", err.Error(), "")
	}
	rv.SignerTrusted = ring.Has(mustKeyID(rv.SignerFingerprint))
	return rv, nil
}

func mustKeyID(s string) sign.KeyID { k, _ := sign.ParseKeyID(s); return k }

func (s *Service) RemoveTrustedKey(ctx context.Context, keyID string, dry bool) error {
	p, err := admin(ctx)
	if err != nil {
		return err
	}
	id, perr := sign.ParseKeyID(keyID)
	if perr != nil {
		return apierr.Validation("keyId must be 16 hex digits", "")
	}
	keyID = id.String()
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM trust_keys WHERE tenant = ? AND key_id = ?`, p.TenantID, keyID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return apierr.NotFound("key "+keyID+" is not trusted", "")
	}
	if dry {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM trust_keys WHERE tenant = ? AND key_id = ?`, p.TenantID, keyID); err != nil {
		return err
	}
	return s.record(ctx, "store.trust.remove", keyID, nil, nil)
}

// ---- verification ----

type verified struct {
	scan    *extscan.Summary
	pkg     *pkg.Package
	signer  string
	rots    []extsrc.Rotation
	trust   extsrc.Trust
	archive []byte
	sig     string
}

// verify fetches one version from a source and applies every check, in this order: revocation, digest promised by
// the source, signature (bytes from an unknown or wrong signer are never parsed), unsigned policy, package structure
// and limits, manifest identity. Nothing a source returns is trusted without these.
func (s *Service) verify(ctx context.Context, tn string, src extsrc.Source, id, version string, allowUnsigned bool, extra ...sign.PublicKey) (*verified, error) {
	dl, err := src.Fetch(ctx, id, version)
	switch {
	case errors.Is(err, extsrc.ErrNotFound):
		return nil, apierr.NotFound(id+" "+version+" is not in registry "+src.Name(), "Use listRegistryExtensions to see what is available.")
	case errors.Is(err, extsrc.ErrInvalid):
		return nil, apierr.Validation(err.Error(), "")
	case err != nil:
		return nil, apierr.Conflict("registry_error", err.Error(), "Check the registry, or retry later.")
	}
	version = dl.Version
	if rv, why := s.isRevoked(id, version); rv {
		return nil, apierr.Forbidden("revoked", id+"@"+version+" is revoked: "+why, "Choose another version.")
	}
	if rv, why := s.digestRevoked(ctx, extsrc.Digest(dl.Archive)); rv { // same bytes under another version string or registry
		return nil, apierr.Forbidden("revoked", id+"@"+version+" has the same content as a revoked package: "+why, "Choose another version.")
	}
	if dl.Meta.Digest != "" && extsrc.Digest(dl.Archive) != dl.Meta.Digest {
		return nil, apierr.Conflict("registry_error", "the package from "+src.Name()+" does not match the digest it listed", "The source is inconsistent or was tampered with; nothing was installed.")
	}
	ring, err := s.keyring(ctx, tn)
	if err != nil {
		return nil, err
	}
	if len(extra) > 0 { // a key the administrator confirmed for this install only; it is stored after the install succeeds
		ring = sign.NewKeyring(append(ring.All(), extra...)...)
	}
	trust, err := src.Verify(ctx, dl, ring)
	var te *extsrc.TrustError
	if errors.As(err, &te) {
		return nil, apierr.Forbidden(te.Code, "signature check failed: "+te.Error(), "Trust the publisher's key (addTrustedKey) or choose a properly signed release. A bad signature is never overridden by allowUnsigned.")
	} else if err != nil {
		return nil, apierr.Conflict("registry_error", err.Error(), "")
	}
	if trust.Level == extsrc.TrustUnsigned && !(allowUnsigned && s.allowUnsigned(ctx, tn)) {
		hint := "Ask the publisher for a signed release."
		if s.cfg.ForbidUnsigned {
			hint = "This server's operator does not allow unsigned extensions at all (extensions.allow_unsigned). Sign the package and trust the publisher's key."
		} else if allowUnsigned {
			hint = "The tenant policy does not allow unsigned extensions (setStorePolicy)."
		}
		return nil, apierr.Forbidden("unsigned_extension", id+"@"+version+" is not signed", hint)
	}
	pk, err := pkg.Read(dl.Archive, s.cfg.Limits)
	if err != nil {
		return nil, apierr.Validation("package rejected: "+err.Error(), "The archive is malformed or violates package limits.")
	}
	if pk.Manifest.ID != id || pk.Manifest.Version != version {
		return nil, apierr.Validation(fmt.Sprintf("package contains %s@%s but the registry listed %s@%s", pk.Manifest.ID, pk.Manifest.Version, id, version), "The registry entry does not match the package.")
	}
	if err := s.guardIdentity(ctx, tn, src.Name(), id, trust.Signer, extra); err != nil {
		return nil, err
	}
	if rv, why := s.revokedSigner(id, version, trust.Signer); rv { // revoked by a key pinned for it, and this copy is signed by that key (R44-03)
		return nil, apierr.Forbidden("revoked", id+"@"+version+" is revoked: "+why, "Choose another version.")
	}
	if why, rv := s.tenantRevoked(tn, id, version); rv { // revoked by a source this tenant subscribed to (R145-01)
		return nil, apierr.Forbidden("revoked", id+"@"+version+" is revoked by one of your sources: "+why, "Choose another version.")
	}
	v := &verified{pkg: pk, signer: trust.Signer, rots: dl.Rotations, trust: trust, archive: dl.Archive, sig: dl.Signature}
	if s.cfg.Scanner != nil && s.cfg.Scanner.Mode() != extscan.ModeOff {
		sum, err := s.cfg.Scanner.Admit(ctx, extscan.Input{ID: id, Version: version, Digest: pk.Digest, Files: pk.Files})
		if err != nil {
			return nil, err
		}
		v.scan = &sum
	}
	return v, nil
}

// recordScan stores the admission result with the version record (after the install or stage was committed).
func (s *Service) recordScan(ctx context.Context, v *verified) {
	if s.cfg.Scanner != nil && v.scan != nil {
		if err := s.cfg.Scanner.Record(ctx, v.pkg.Manifest.ID, v.pkg.Manifest.Version, v.pkg.Digest, *v.scan); err != nil && s.cfg.Log != nil {
			s.cfg.Log("extstore: storing the scan result failed", "id", v.pkg.Manifest.ID, "err", err.Error())
		}
	}
}

// materialize stores the verified package (every version is kept) and extracts it to its content addressed
// directory, which doubles as the run cache.
func (s *Service) materialize(ctx context.Context, v *verified) (string, error) {
	m := v.pkg.Manifest
	if _, err := s.pkgs.Put(ctx, m.ID, m.Version, v.archive, v.sig); err != nil {
		return "", fmt.Errorf("package store: %w", err)
	}
	dir := filepath.Join(s.cfg.Dir, m.ID, m.Version+"-"+v.pkg.Digest[:16])
	if _, err := os.Lstat(dir); err == nil {
		if v.pkg.VerifyDir(dir) == nil {
			return dir, nil // content addressed: same digest, same bytes
		}
		if err := os.RemoveAll(dir); err != nil {
			return dir, err
		}
	}
	return dir, v.pkg.Extract(dir)
}

// ---- version bookkeeping ----

type row struct {
	version, status, digest, signer, registry, dir string
	perms                                          []string
	created                                        time.Time
}

func (s *Service) rows(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, tn, id string) ([]row, error) {
	rs, err := q.QueryContext(ctx, `SELECT version, status, permissions, digest, signer, registry, dir, created_at FROM versions WHERE tenant = ? AND ext_id = ?`, tn, id)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []row
	for rs.Next() {
		var r row
		var perms, at string
		if err := rs.Scan(&r.version, &r.status, &perms, &r.digest, &r.signer, &r.registry, &r.dir, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(perms), &r.perms)
		r.created, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, r)
	}
	return out, rs.Err()
}

func find(rs []row, status string) *row {
	for i := range rs {
		if rs[i].status == status {
			return &rs[i]
		}
	}
	return nil
}

func (s *Service) info(ctx context.Context, r *row, granted []string, id string) *VersionInfo {
	if r == nil {
		return nil
	}
	rv, _ := s.revokedSigner(id, r.version, r.signer)
	if _, tr := s.tenantRevokedCtx(ctx, id, r.version); tr {
		rv = true
	}
	via := ""
	if r.status == "pending" {
		pr, _ := tenant.PrincipalFrom(ctx)
		_ = s.db.QueryRowContext(ctx, `SELECT via FROM signer_pins WHERE tenant = ? AND ext_id = ? AND version = ? AND state = 'pending' AND key_id = ?`, pr.TenantID, id, r.version, r.signer).Scan(&via)
		if via == "" && r.signer != "" {
			via = viaSame
		}
	}
	vi := &VersionInfo{SignerVia: via, Version: r.version, Status: r.status, Permissions: nzs(r.perms), NewPermissions: nzs(missing(r.perms, granted)),
		Digest: r.digest, Signer: r.signer, Signed: r.signer != "", Registry: r.registry, Revoked: rv, CreatedAt: r.created}
	if s.cfg.Scanner != nil {
		dir := r.dir
		vi.Security = s.cfg.Scanner.Current(ctx, id, r.version, r.digest, false, func() (map[string][]byte, error) { return extscan.LoadDir(dir, false) })
	}
	return vi
}

func nzs(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *Service) view(ctx context.Context, tn, id string) (ExtensionVersions, error) {
	rs, err := s.rows(ctx, s.db, tn, id)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var granted []string
	if te, ok, err := s.st.GetExt(ctx, id); err != nil {
		return ExtensionVersions{}, err
	} else if ok {
		granted = te.Granted
	}
	out := ExtensionVersions{ID: id, Active: s.info(ctx, find(rs, "active"), granted, id), Pending: s.info(ctx, find(rs, "pending"), granted, id), Previous: s.info(ctx, find(rs, "previous"), granted, id)}
	if out.Pending != nil {
		var pk string
		if err := s.db.QueryRowContext(ctx, `SELECT pending_key FROM versions WHERE tenant = ? AND ext_id = ? AND version = ?`, tn, id, out.Pending.Version).Scan(&pk); err == nil && pk != "" {
			if key, perr := sign.ParsePublicKey(pk); perr == nil {
				out.Pending.TrustsKey = key.ID.String()
			}
		}
	}
	out.RollbackAvailable = out.Previous != nil && !out.Previous.Revoked
	return out, nil
}

func (s *Service) Versions(ctx context.Context, id string) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	v, err := s.view(ctx, p.TenantID, id)
	if err != nil {
		return v, err
	}
	// An extension that was not installed from a registry has no versions: that is an answer (nothing active, pending or previous), not an
	// error. The admin console asks about every installed extension, and a 404 each logged a console error per extension (P9-16).
	return v, nil
}

func (s *Service) insertVersion(ctx context.Context, tx *sql.Tx, tn, id, status string, v *verified, dir, regName string) error {
	perms, _ := json.Marshal(nzs(v.pkg.Manifest.Permissions))
	_, err := tx.ExecContext(ctx, `INSERT INTO versions (tenant, ext_id, version, status, permissions, digest, signer, registry, dir, created_at) VALUES (?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant, ext_id, version) DO UPDATE SET status = excluded.status, permissions = excluded.permissions, digest = excluded.digest,
		signer = excluded.signer, registry = excluded.registry, dir = excluded.dir, created_at = excluded.created_at`,
		tn, id, v.pkg.Manifest.Version, status, string(perms), v.pkg.Digest, v.signer, regName, dir, s.now().UTC().Format(time.RFC3339Nano))
	return err
}

// ---- operations ----

// Install installs a verified registry package. Like the built-in installer, the extension starts blocked.
func (s *Service) Install(ctx context.Context, id string, req InstallRequest, dry bool) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var out ExtensionVersions
	err = func() error {
		r, err := s.src(ctx, req.Registry)
		if err != nil {
			return err
		}
		if _, exists, err := s.st.GetExt(ctx, id); err != nil {
			return err
		} else if exists {
			return apierr.Conflict("already_installed", id+" is already installed", "Use stageExtensionUpdate to move to a new version.")
		}
		var confirmed []sign.PublicKey
		if req.TrustSigner != "" {
			pk, err := s.centerSignerKey(ctx, r, id, req.TrustSigner)
			if err != nil {
				return err
			}
			confirmed = append(confirmed, pk)
		}
		v, err := s.verify(ctx, p.TenantID, r, id, req.Version, req.AllowUnsigned, confirmed...)
		if err != nil {
			return err
		}
		if bad := missing(req.GrantPermissions, v.pkg.Manifest.Permissions); len(bad) > 0 {
			return apierr.Validation("cannot grant permissions the extension does not request: "+strings.Join(bad, ", "), "Requested: "+strings.Join(v.pkg.Manifest.Permissions, ", ")+".")
		}
		if req.ExpectDigest != "" && v.pkg.Digest != req.ExpectDigest {
			return apierr.Conflict("plan_changed", id+" from "+r.Name()+" is not the content the plan pinned", "Plan again and confirm the new plan.")
		}
		if err := s.runChecks(ctx, v.pkg.Manifest); err != nil {
			return err
		}
		deps, err := s.checkInstall(ctx, v, r, req)
		if err != nil {
			return err
		}
		te := store.TenantExt{ID: id, Version: v.pkg.Manifest.Version, Policy: "blocked", Granted: union(nil, req.GrantPermissions), InstalledAt: s.now().UTC()}
		if dry {
			out = ExtensionVersions{ID: id, Active: &VersionInfo{Version: te.Version, Status: "active", Permissions: nzs(v.pkg.Manifest.Permissions), NewPermissions: nzs(missing(v.pkg.Manifest.Permissions, te.Granted)), Signed: v.signer != "", Signer: v.signer, Registry: r.Name(), Digest: v.pkg.Digest, Security: v.scan}}
			return nil
		}
		if s.hold != nil {
			release, herr := s.hold(ctx, v.pkg.Manifest)
			if herr != nil {
				return herr
			}
			defer release()
		}
		if err := s.installDependencies(ctx, deps, req); err != nil {
			return err
		}
		dir, err := s.materialize(ctx, v)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := s.insertVersion(ctx, tx, p.TenantID, id, "active", v, dir, r.Name()); err != nil {
			return err
		}
		if err := s.recordFirstPin(ctx, tx, p.TenantID, id, v.pkg.Manifest.Version, v.signer); err != nil {
			return err
		}
		for _, pk := range confirmed { // R92-05: the confirmed key joins the trusted set in the same transaction as the version
			if err := s.addTrustedKeyTx(ctx, tx, p.TenantID, p.UserID, pk, "center "+r.Name(), s.centerNamespaces(ctx, r, id, pk)); err != nil {
				return err
			}
		}
		if err := s.st.PutExt(ctx, te); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.st.DeleteExt(ctx, id)
			return err
		}
		for _, pk := range confirmed {
			_ = s.record(ctx, "store.trust.add", pk.ID.String(), nil, map[string]any{"label": "center " + r.Name()})
		}
		s.recordScan(ctx, v)
		if err := s.publish(p.TenantID, id, dir); err != nil {
			return err
		}
		out, err = s.view(ctx, p.TenantID, id)
		return err
	}()
	if dry {
		return out, err
	}
	return out, s.record(ctx, "extension.install", id+"@"+req.Version, err, map[string]any{"registry": req.Registry, "allowUnsigned": req.AllowUnsigned, "grant": req.GrantPermissions})
}

// StageUpdate fetches and verifies a newer version and parks it as pending. Nothing the user runs changes
// until ApproveUpdate.
func (s *Service) StageUpdate(ctx context.Context, id string, req UpdateRequest, dry bool) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var out ExtensionVersions
	var signerVia string
	err = func() error {
		te, ok, err := s.st.GetExt(ctx, id)
		if err != nil {
			return err
		}
		rs, err := s.rows(ctx, s.db, p.TenantID, id)
		if err != nil {
			return err
		}
		act := find(rs, "active")
		if !ok || act == nil {
			return apierr.NotFound(id+" is not installed from a registry", "Install it with installRegistryExtension first.")
		}
		regName := req.Registry
		if regName == "" {
			regName = act.registry
		}
		r, err := s.src(ctx, regName)
		if err != nil {
			return err
		}
		if te.PinVersion != "" && req.Version != te.PinVersion {
			return apierr.Conflict("version_pinned", id+" is pinned to "+te.PinVersion, "Unpin it with updateExtensionPolicy first.")
		}
		if req.Version == "" { // default to the registry's latest
			_, latest, err := r.Get(ctx, id, "")
			if errors.Is(err, extsrc.ErrNotFound) {
				return apierr.NotFound(id+" has no installable version in "+r.Name(), "")
			} else if err != nil {
				return apierr.Conflict("registry_error", err.Error(), "")
			}
			req.Version = latest.Version
		}
		if c := registry.CompareVersions(req.Version, act.version); c <= 0 {
			code := "already_current"
			if c < 0 {
				code = "downgrade_refused"
			}
			return apierr.Conflict(code, fmt.Sprintf("%s@%s is not newer than the installed %s", id, req.Version, act.version), "To go back to an older release use rollbackExtension.")
		}
		var confirmed []sign.PublicKey
		if req.TrustSigner != "" {
			pk, err := s.centerSignerKey(ctx, r, id, req.TrustSigner)
			if err != nil {
				return err
			}
			confirmed = append(confirmed, pk)
		}
		v, err := s.verify(ctx, p.TenantID, r, id, req.Version, req.AllowUnsigned, confirmed...)
		if err != nil {
			return err
		}
		if act.signer != "" && v.signer == "" {
			return apierr.Forbidden("signature_downgrade", "the installed version is signed but "+req.Version+" is not", "A signed extension cannot update to an unsigned release.")
		}
		via, err := s.checkSigner(ctx, p.TenantID, id, v.signer, v.rots, req.AcceptSigner)
		if err != nil {
			return err
		}
		if err := s.runChecks(ctx, v.pkg.Manifest); err != nil {
			return err
		}
		if !dry {
			release, herr := s.holdSurfaces(ctx, v.pkg.Manifest)
			if herr != nil {
				return herr
			}
			defer release()
		}
		if err := s.checkUpdate(ctx, id, v.pkg.Manifest); err != nil {
			return err
		}
		info := &VersionInfo{Version: v.pkg.Manifest.Version, Status: "pending", Permissions: nzs(v.pkg.Manifest.Permissions), NewPermissions: nzs(missing(v.pkg.Manifest.Permissions, te.Granted)),
			Digest: v.pkg.Digest, Signer: v.signer, Signed: v.signer != "", Registry: r.Name(), Security: v.scan, SignerVia: via}
		if dry {
			cur, _ := s.view(ctx, p.TenantID, id)
			cur.Pending = info
			out = cur
			return nil
		}
		dir, err := s.materialize(ctx, v)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'retired', pending_key = '' WHERE tenant = ? AND ext_id = ? AND status = 'pending'`, p.TenantID, id); err != nil {
			return err
		}
		if err := s.insertVersion(ctx, tx, p.TenantID, id, "pending", v, dir, r.Name()); err != nil {
			return err
		}
		pendingKey := "" // R92-05: a confirmed key is kept with the pending version and trusted only when the administrator approves it
		if len(confirmed) > 0 {
			pendingKey = confirmed[0].File()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET pending_key = ? WHERE tenant = ? AND ext_id = ? AND version = ?`, pendingKey, p.TenantID, id, v.pkg.Manifest.Version); err != nil {
			return err
		}
		if err := s.stagePin(ctx, tx, p.TenantID, id, v.pkg.Manifest.Version, v.signer, via); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		s.recordScan(ctx, v)
		signerVia = via
		out, err = s.view(ctx, p.TenantID, id)
		return err
	}()
	if dry {
		return out, err
	}
	return out, s.record(ctx, "extension.update.stage", id+"@"+req.Version, err, map[string]any{"registry": req.Registry, "signerVia": signerVia})
}

// ApproveUpdate activates the pending version. The admin must grant every permission the new version adds,
// and must name the exact pending version they reviewed.
func (s *Service) ApproveUpdate(ctx context.Context, id string, req ApproveRequest, dry bool) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var out ExtensionVersions
	var approvedKey string
	err = func() error {
		te, ok, err := s.st.GetExt(ctx, id)
		if err != nil {
			return err
		}
		rs, err := s.rows(ctx, s.db, p.TenantID, id)
		if err != nil {
			return err
		}
		pend := find(rs, "pending")
		if !ok || pend == nil {
			return apierr.NotFound("no update is pending for "+id, "Stage one with stageExtensionUpdate.")
		}
		if req.Version != pend.version {
			return apierr.Conflict("version_mismatch", fmt.Sprintf("pending version is %s, not %q", pend.version, req.Version), "Review the pending version and approve that one.")
		}
		if rv, why := s.revokedSigner(id, pend.version, pend.signer); rv {
			return apierr.Forbidden("revoked", id+"@"+pend.version+" is revoked: "+why, "Stage a different version.")
		}
		if why, rv := s.tenantRevokedCtx(ctx, id, pend.version); rv {
			return apierr.Forbidden("revoked", id+"@"+pend.version+" is revoked by one of your sources: "+why, "Stage a different version.")
		}
		if bad := missing(req.GrantPermissions, pend.perms); len(bad) > 0 {
			return apierr.Validation("cannot grant permissions the version does not request: "+strings.Join(bad, ", "), "")
		}
		granted := union(te.Granted, req.GrantPermissions)
		if still := missing(pend.perms, granted); len(still) > 0 {
			return apierr.Validation("the update needs new permissions that were not granted: "+strings.Join(still, ", "), "List them in grantPermissions to approve.")
		}
		// R172-01: the checks fail closed. A manifest that cannot be read is a refusal, never a reason to skip the checks.
		// R173-04: approval is a new install decision, so a staged version is held to today's rules (strict); only restore and rollback read leniently
		eerr := s.ensureAs(ctx, id, pend.version, pend.digest, pend.dir, true) // the run cache may have been cleared: the stored package is the source
		var pm *manifest.Manifest
		var merr error = eerr
		if eerr == nil {
			pm, merr = manifest.Load(pend.dir)
		}
		if merr != nil {
			s.logf("update approval refused: the staged version cannot be loaded", "tenant", p.TenantID, "id", id, "version", pend.version, "err", merr.Error())
			return apierr.Conflict("version_unavailable", id+"@"+pend.version+" cannot be read from the package store or no longer passes the checks, so it cannot be approved", "Stage a fixed version.")
		}
		// Another pack may have taken a type id since the update was staged.
		if err := s.runChecks(ctx, pm); err != nil {
			return err
		}
		// The graph may have changed since the update was staged (a dependency was updated or removed).
		if err := s.checkUpdate(ctx, id, pm); err != nil {
			return err
		}
		if !dry {
			release, herr := s.holdSurfaces(ctx, pm)
			if herr != nil {
				return herr
			}
			defer release()
		}
		if dry {
			out, err = s.view(ctx, p.TenantID, id)
			if err == nil && out.Pending != nil {
				a := *out.Pending
				a.Status = "active"
				out.Previous, out.Active, out.Pending = out.Active, &a, nil
			}
			return err
		}
		old := te
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		for _, q := range []string{
			`UPDATE versions SET status = 'retired' WHERE tenant = ? AND ext_id = ? AND status = 'previous'`,
			`UPDATE versions SET status = 'previous' WHERE tenant = ? AND ext_id = ? AND status = 'active'`,
		} {
			if _, err := tx.ExecContext(ctx, q, p.TenantID, id); err != nil {
				return err
			}
		}
		var pendingKey string
		if err := tx.QueryRowContext(ctx, `SELECT pending_key FROM versions WHERE tenant = ? AND ext_id = ? AND version = ?`, p.TenantID, id, pend.version).Scan(&pendingKey); err != nil {
			return err
		}
		if pendingKey != "" {
			pk, perr := sign.ParsePublicKey(pendingKey)
			if perr != nil {
				return perr
			}
			var ns []string
			if cs, serr := s.src(ctx, pend.registry); serr == nil {
				ns = s.centerNamespaces(ctx, cs, id, pk)
			} else {
				ns = []string{id}
			}
			if err := s.addTrustedKeyTx(ctx, tx, p.TenantID, p.UserID, pk, "center "+pend.registry, ns); err != nil {
				return err
			}
			approvedKey = pk.ID.String()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'active', pending_key = '' WHERE tenant = ? AND ext_id = ? AND version = ?`, p.TenantID, id, pend.version); err != nil {
			return err
		}
		if err := s.approvePin(ctx, tx, p.TenantID, id, pend.version); err != nil {
			return err
		}
		if pn, err := s.activePin(ctx, tx, p.TenantID, id); err != nil {
			return err
		} else if pn == nil && pend.signer != "" { // the first signed version of an install that was unsigned so far pins its signer
			if _, err := tx.ExecContext(ctx, `INSERT INTO signer_pins (tenant, ext_id, version, key_id, state, via, from_key, at) VALUES (?,?,?,?, 'active', ?, '', ?)`,
				p.TenantID, id, pend.version, pend.signer, viaFirst, s.now().UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		te.Version, te.Granted = pend.version, granted
		if err := s.st.PutExt(ctx, te); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.st.PutExt(ctx, old)
			return err
		}
		if approvedKey != "" {
			_ = s.record(ctx, "store.trust.add", approvedKey, nil, map[string]any{"label": "center " + pend.registry, "scope": "all sources", "via": "update approval"})
		}
		if err := s.activate(ctx, p.TenantID, id, pend.version, pend.digest, pend.dir); err != nil {
			return err
		}
		out, err = s.view(ctx, p.TenantID, id)
		return err
	}()
	if dry {
		return out, err
	}
	return out, s.record(ctx, "extension.update.approve", id+"@"+req.Version, err, map[string]any{"grant": req.GrantPermissions})
}

// Rollback re-activates the previous version. Granted permissions are kept (never silently widened or narrowed).
func (s *Service) Rollback(ctx context.Context, id string, dry bool) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var out ExtensionVersions
	target := id
	err = func() error {
		te, ok, err := s.st.GetExt(ctx, id)
		if err != nil {
			return err
		}
		rs, err := s.rows(ctx, s.db, p.TenantID, id)
		if err != nil {
			return err
		}
		prev, act := find(rs, "previous"), find(rs, "active")
		if !ok || act == nil || prev == nil {
			return apierr.Conflict("no_previous_version", "there is no previous version of "+id+" to roll back to", "")
		}
		target = id + "@" + prev.version
		if rv, why := s.revokedSigner(id, prev.version, prev.signer); rv {
			return apierr.Forbidden("revoked", target+" is revoked: "+why, "")
		}
		if why, rv := s.tenantRevokedCtx(ctx, id, prev.version); rv {
			return apierr.Forbidden("revoked", target+" is revoked by one of your sources: "+why, "")
		}
		eerr := s.ensure(ctx, id, prev.version, prev.digest, prev.dir)
		var pm *manifest.Manifest
		var merr error = eerr
		if eerr == nil {
			pm, merr = manifest.LoadLenient(prev.dir) // R172-01: fail closed, as at approval
		}
		if merr != nil {
			s.logf("rollback refused: the previous version cannot be loaded", "tenant", p.TenantID, "id", id, "version", prev.version, "err", merr.Error())
			return apierr.Conflict("version_unavailable", target+" cannot be read from the package store or no longer passes the checks, so it cannot be restored", "Stage a fixed version.")
		}
		if err := s.runChecks(ctx, pm); err != nil {
			return err
		}
		if err := s.checkUpdate(ctx, id, pm); err != nil { // going back changes the graph like any update
			return err
		}
		if !dry {
			release, herr := s.holdSurfaces(ctx, pm)
			if herr != nil {
				return herr
			}
			defer release()
		}
		if dry {
			out, err = s.view(ctx, p.TenantID, id)
			if err == nil && out.Previous != nil {
				a := *out.Previous
				a.Status = "active"
				out.Active, out.Previous = &a, nil
			}
			return err
		}
		old := te
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'retired' WHERE tenant = ? AND ext_id = ? AND version = ?`, p.TenantID, id, act.version); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'active' WHERE tenant = ? AND ext_id = ? AND version = ?`, p.TenantID, id, prev.version); err != nil {
			return err
		}
		te.Version = prev.version
		if err := s.st.PutExt(ctx, te); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.st.PutExt(ctx, old)
			return err
		}
		if err := s.activate(ctx, p.TenantID, id, prev.version, prev.digest, prev.dir); err != nil {
			return err
		}
		out, err = s.view(ctx, p.TenantID, id)
		return err
	}()
	if dry {
		return out, err
	}
	return out, s.record(ctx, "extension.rollback", target, err, nil)
}

// ---- dependencies ----

// depSources lists the sources the calling tenant can install from, for the dependency resolver: operator
// configured (platform) sources are more trusted than anything a tenant adds or uploads.
func (s *Service) depSources(ctx context.Context) []extdeps.Source {
	infos, err := s.mgr.Names(ctx)
	if err != nil {
		return nil
	}
	var out []extdeps.Source
	for _, in := range infos {
		src, err := s.mgr.Resolve(ctx, in.Name)
		if err != nil || src == nil {
			continue
		}
		trust := extdeps.TrustTenant
		if in.Scope == extsrc.ScopePlatform {
			trust = extdeps.TrustOperator
		}
		_, isCenter := src.(*extsrc.CenterSource)
		out = append(out, extdeps.Source{Name: in.Name, Trust: trust, Center: isCenter, Offers: s.registryOffers(src)})
	}
	return out
}

// FirstParty implements extensions.FirstPartyCheck for content installed through the store: the version the calling tenant runs
// was signed by the compiled-in first-party key, or came from an operator configured source (the operator vouches for what it
// curates; tenant registries and uploads never count). The caller adds the manifest checks (nebula. id, coreExtension).
func (s *Service) FirstParty(ctx context.Context, id, version string) bool {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return false
	}
	rs, err := s.rows(ctx, s.db, p.TenantID, id)
	if err != nil {
		return false
	}
	for _, r := range rs {
		if r.version != version {
			continue
		}
		if kid, err := sign.ParseKeyID(r.signer); err == nil && r.signer != "" && s.firstPartyKeyring().Has(kid) {
			return true
		}
		return r.registry != "" && s.sourceTrust(ctx, r.registry) == extdeps.TrustOperator
	}
	return false
}

// sourceTrust is the trust level of a named source for the calling tenant.
func (s *Service) sourceTrust(ctx context.Context, name string) extdeps.Trust {
	if infos, err := s.mgr.Names(ctx); err == nil {
		for _, in := range infos {
			if in.Name == name && in.Scope == extsrc.ScopePlatform {
				return extdeps.TrustOperator
			}
		}
	}
	return extdeps.TrustTenant
}

// registryOffers is the Source of one registry: the newest stable version, fully verified (signature, trust
// keys, tenant unsigned policy, revocation) exactly like an install would, so a plan never offers what the real
// install would refuse. Only the manifest, digest and signer leave this function.
func (s *Service) registryOffers(r extsrc.Source) extdeps.OfferFunc {
	return func(ctx context.Context, id string) []extdeps.Offer {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return nil
		}
		v, err := s.verify(ctx, p.TenantID, r, id, "", true)
		if err != nil {
			return nil
		}
		return []extdeps.Offer{{Manifest: v.pkg.Manifest, Digest: v.pkg.Digest, Signed: v.signer != "", Signer: v.signer}}
	}
}

// checkInstall plans the install of the verified package v from r. It returns the steps to run first.
func (s *Service) checkInstall(ctx context.Context, v *verified, r extsrc.Source, req InstallRequest) ([]extdeps.Step, error) {
	if s.cfg.Deps == nil {
		return nil, nil
	}
	m := v.pkg.Manifest
	root := func(ctx context.Context, id string) []extdeps.Offer {
		if id == m.ID { // exactly what was verified, not a second lookup that could answer differently
			_, isCenter := r.(*extsrc.CenterSource)
			return []extdeps.Offer{{Manifest: m, Source: r.Name(), Trust: s.sourceTrust(ctx, r.Name()), Center: isCenter, Digest: v.pkg.Digest, Signed: v.signer != "", Signer: v.signer}}
		}
		return s.cfg.Deps.Offers(ctx, id)
	}
	u, err := s.cfg.Deps.Universe(ctx, root, req.Sources)
	if err != nil {
		return nil, err
	}
	plan := extdeps.PlanInstall(u, m.ID, false)
	if perr := plan.Err(); perr != nil {
		return nil, s.cfg.Deps.Record(ctx, "extension.install", m.ID, perr, map[string]any{"problems": plan.Problems})
	}
	if cerr := extdeps.CheckInstallConfirmation(plan, req.WithDependencies, req.Confirm); cerr != nil {
		return nil, s.cfg.Deps.Record(ctx, "extension.install", m.ID, cerr, map[string]any{"plan": plan.Steps})
	}
	return plan.Steps[:len(plan.Steps)-1], nil
}

// installDependencies installs the planned dependencies, dependencies first, each blocked and without grants,
// each exactly the source and digest the plan pinned (anything else fails: the registry changed after the plan).
func (s *Service) installDependencies(ctx context.Context, steps []extdeps.Step, req InstallRequest) error {
	for _, st := range steps {
		if st.Source == "local" {
			offers := s.cfg.Deps.LocalOffers(ctx, st.ID)
			if len(offers) != 1 || offers[0].Digest != st.Digest {
				return apierr.Conflict("plan_changed", "the local copy of "+st.ID+" changed since the plan was made", "Plan again and confirm the new plan.")
			}
			if _, exists, err := s.st.GetExt(ctx, st.ID); err != nil || exists {
				if err != nil {
					return err
				}
				continue
			}
			if rv, why := s.revokedSigner(st.ID, offers[0].Manifest.Version, offers[0].Signer); rv { // a dependency is an install like any other (S-009)
				return apierr.Forbidden("revoked", st.ID+"@"+offers[0].Manifest.Version+" is revoked: "+why, "Choose another version.")
			}
			if err := s.runChecks(ctx, offers[0].Manifest); err != nil {
				return err
			}
			release, herr := s.holdSurfaces(ctx, offers[0].Manifest) // R187-04: the dependency's own surfaces are held until it is written
			if herr != nil {
				return herr
			}
			defer release()
			if err := s.st.PutExt(ctx, store.TenantExt{ID: st.ID, Version: offers[0].Manifest.Version, Policy: "blocked", InstalledAt: s.now().UTC()}); err != nil {
				return err
			}
			continue
		}
		if _, err := s.Install(ctx, st.ID, InstallRequest{Registry: st.Source, AllowUnsigned: req.AllowUnsigned, ExpectDigest: st.Digest}, false); err != nil {
			return fmt.Errorf("installing dependency %s: %w", st.ID, err)
		}
	}
	return nil
}

// checkUpdate re-checks the dependency graph for replacing id by next (stage, approve). An update that needs
// new dependencies to be installed is refused: install them first.
func (s *Service) checkUpdate(ctx context.Context, id string, next *manifest.Manifest) error {
	if s.cfg.Deps == nil {
		return nil
	}
	u, err := s.cfg.Deps.Universe(ctx, s.cfg.Deps.Offers, nil)
	if err != nil {
		return err
	}
	plan := extdeps.PlanUpdate(u, id, next)
	if perr := plan.Err(); perr != nil {
		return s.cfg.Deps.Record(ctx, "extension.update.check", id+"@"+next.Version, perr, map[string]any{"problems": plan.Problems})
	}
	if len(plan.Steps) > 1 {
		e := apierr.Conflict("dependencies_required", id+"@"+next.Version+" needs other extensions installed first", "Install them (planExtensionChange action install), then retry.")
		for _, st := range plan.Steps[:len(plan.Steps)-1] {
			e.Details = append(e.Details, apierr.Detail{Path: st.ID, Issue: st.Action + " " + st.Version})
		}
		return e
	}
	return nil
}

// keyScope turns the stored namespaces of a trusted key into the list and a sentence for the administrator.
func keyScope(ns string) ([]string, string) {
	list := []string{}
	for _, n := range strings.Split(ns, ",") {
		if n != "" && n != noIDs {
			list = append(list, n)
		}
	}
	switch {
	case ns == "":
		return list, "Every extension (you trusted this key yourself)"
	case len(list) == 0:
		return list, "No extension yet: it came from a center and has signed nothing here. Install from the center again to trust it for that publisher's namespace"
	}
	parts := make([]string, len(list))
	for i, n := range list {
		if strings.HasSuffix(n, ".") {
			parts[i] = n + "* (every extension starting with " + n + ")"
		} else {
			parts[i] = n
		}
	}
	return list, "Only " + strings.Join(parts, ", ")
}
