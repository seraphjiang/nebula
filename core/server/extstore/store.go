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
`}

type Config struct {
	DBDir string // directory for the module SQLite files; empty means in-memory
	Dir   string // where verified packages are extracted (shared, content addressed). Required.
	// DefaultAllowUnsigned is the tenant policy before an admin sets one (dev mode only).
	DefaultAllowUnsigned bool
	Registries           []*registry.Client // the first one is the default
	Limits               pkg.Limits
	// Catalog, when set, is hot-loaded: installs, approvals and rollbacks appear in boot and asset serving at
	// once, and the active versions found in the database are loaded at startup.
	Catalog *manifest.Catalog
	// Deps, when set, enforces extension dependencies on install, update and rollback and offers this
	// store's registries as a source of dependencies to the planner.
	Deps *extdeps.Service
}

type Service struct {
	cfg   Config
	db    *sql.DB
	st    store.Store
	audit *audit.Log
	regs  map[string]*registry.Client
	now   func() time.Time

	mu      sync.RWMutex
	revoked map[string]string // "id@version" or "id@*" -> reason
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
	db, err := store.OpenModuleDB(cfg.DBDir, "extstore", migrations)
	if err != nil {
		return nil, err
	}
	if cfg.Registries, err = build(DBState{DB: db}); err != nil {
		db.Close()
		return nil, err
	}
	s := &Service{cfg: cfg, db: db, st: st, audit: al, regs: map[string]*registry.Client{}, now: time.Now}
	for _, r := range cfg.Registries {
		s.regs[r.Name()] = r
	}
	if cfg.Deps != nil {
		for _, r := range cfg.Registries { // operator configured registries: more trusted than anything a tenant adds
			cfg.Deps.AddSource(extdeps.Source{Name: r.Name(), Trust: extdeps.TrustOperator, Offers: s.registryOffers(r)})
		}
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
	m, err := manifest.Load(dir)
	if err != nil {
		return fmt.Errorf("catalog: %s: %w", dir, err)
	}
	if m.ID != id {
		return fmt.Errorf("catalog: %s holds %s, expected %s", dir, m.ID, id)
	}
	if err := s.cfg.Catalog.Put(&manifest.Entry{Manifest: m, Dir: dir, Rev: filepath.Base(dir)}); err != nil {
		return err
	}
	s.cfg.Catalog.Assign(tn, id, filepath.Base(dir))
	return nil
}

// loadCatalog restores every tenant's active version into the catalog after a restart. A version whose files
// are gone is skipped with the tenant left without content (it will not boot) rather than failing startup.
func (s *Service) loadCatalog(ctx context.Context) error {
	if s.cfg.Catalog == nil {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, ext_id, dir FROM versions WHERE status = 'active'`)
	if err != nil {
		return err
	}
	type ent struct{ tn, id, dir string }
	var all []ent
	for rows.Next() {
		var e ent
		if err := rows.Scan(&e.tn, &e.id, &e.dir); err != nil {
			rows.Close()
			return err
		}
		all = append(all, e)
	}
	rows.Close()
	for _, e := range all {
		_ = s.publish(e.tn, e.id, e.dir)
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
}

type UpdateRequest struct {
	Version       string `json:"version"`
	Registry      string `json:"registry"`
	AllowUnsigned bool   `json:"allowUnsigned"`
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
}

type Policy struct {
	AllowUnsigned bool         `json:"allowUnsigned"`
	TrustedKeys   []TrustedKey `json:"trustedKeys"`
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

func (s *Service) reg(name string) (*registry.Client, error) {
	if name == "local" {
		return nil, apierr.Validation("the 'local' registry is installed with installExtension", "Pass a registry name from your server configuration.")
	}
	if name == "" {
		if len(s.cfg.Registries) == 0 {
			return nil, apierr.NotFound("no remote registry is configured", "Start the server with --registry name=URL.")
		}
		return s.cfg.Registries[0], nil
	}
	r, ok := s.regs[name]
	if !ok {
		return nil, apierr.NotFound("registry "+name+" is not configured", "")
	}
	return r, nil
}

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

func (s *Service) GetPolicy(ctx context.Context) (Policy, error) {
	p, err := admin(ctx)
	if err != nil {
		return Policy{}, err
	}
	pol := Policy{AllowUnsigned: s.allowUnsigned(ctx, p.TenantID), TrustedKeys: []TrustedKey{}}
	rows, err := s.db.QueryContext(ctx, `SELECT key_id, pubkey, label, added_by, added_at FROM trust_keys WHERE tenant = ? ORDER BY key_id`, p.TenantID)
	if err != nil {
		return pol, err
	}
	defer rows.Close()
	for rows.Next() {
		var k TrustedKey
		var at string
		if err := rows.Scan(&k.KeyID, &k.PublicKey, &k.Label, &k.AddedBy, &at); err != nil {
			return pol, err
		}
		k.AddedAt, _ = time.Parse(time.RFC3339Nano, at)
		pol.TrustedKeys = append(pol.TrustedKeys, k)
	}
	return pol, rows.Err()
}

func (s *Service) SetAllowUnsigned(ctx context.Context, allow bool, dry bool) (Policy, error) {
	p, err := admin(ctx)
	if err != nil {
		return Policy{}, err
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
		return TrustedKey{}, apierr.Validation("publicKey is not a minisign public key", "Pass the contents of the publisher's .pub file or its base64 line.")
	}
	k := TrustedKey{KeyID: pk.ID.String(), PublicKey: pk.String(), Label: label, AddedBy: p.UserID, AddedAt: s.now().UTC()}
	if dry {
		return k, nil
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO trust_keys (tenant, key_id, pubkey, label, added_by, added_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(tenant, key_id) DO UPDATE SET label = excluded.label`, p.TenantID, k.KeyID, k.PublicKey, label, p.UserID, k.AddedAt.Format(time.RFC3339Nano)); err != nil {
		return k, err
	}
	return k, s.record(ctx, "store.trust.add", k.KeyID, nil, map[string]any{"label": label})
}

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
	pkg    *pkg.Package
	signer string
	dl     *registry.Download
}

func (s *Service) verify(ctx context.Context, tn string, r *registry.Client, id, version string, allowUnsigned bool) (*verified, error) {
	dl, err := r.Fetch(ctx, id, version)
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return nil, apierr.NotFound(id+" "+version+" is not in registry "+r.Name(), "Use searchStore to see what is available.")
	case err != nil:
		return nil, apierr.Conflict("registry_error", err.Error(), "Check the registry, or retry later.")
	}
	version = dl.Version.Version
	if rv, why := s.isRevoked(id, version); rv {
		return nil, apierr.Forbidden("revoked", id+"@"+version+" is revoked: "+why, "Choose another version.")
	}
	// Signature first: bytes from an unknown or wrong signer are never parsed at all.
	signer := ""
	if dl.Signature != "" {
		ring, err := s.keyring(ctx, tn)
		if err != nil {
			return nil, err
		}
		sg, key, err := ring.Verify(dl.Archive, dl.Signature)
		if err != nil {
			code := "bad_signature"
			if errors.Is(err, sign.ErrUnknownKey) {
				code = "untrusted_publisher"
			}
			return nil, apierr.Forbidden(code, "signature check failed: "+err.Error(), "Trust the publisher's key (addTrustedKey) or choose a properly signed release. A bad signature is never overridden by allowUnsigned.")
		}
		if sg.TrustedComment != pkg.SignedComment(id, version) {
			return nil, apierr.Forbidden("bad_signature", "the signature was made for a different release ("+sg.TrustedComment+")", "Signatures are bound to one id and version.")
		}
		signer = key.ID.String()
	}
	if signer == "" && !(allowUnsigned && s.allowUnsigned(ctx, tn)) {
		hint := "Ask the publisher for a signed release."
		if allowUnsigned {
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
	return &verified{pkg: pk, signer: signer, dl: dl}, nil
}

func (s *Service) materialize(v *verified) (string, error) {
	dir := filepath.Join(s.cfg.Dir, v.pkg.Manifest.ID, v.pkg.Manifest.Version+"-"+v.pkg.Digest[:16])
	if _, err := os.Lstat(dir); err == nil {
		return dir, nil // content addressed: same digest, same bytes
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

func (s *Service) info(r *row, granted []string, id string) *VersionInfo {
	if r == nil {
		return nil
	}
	rv, _ := s.isRevoked(id, r.version)
	return &VersionInfo{Version: r.version, Status: r.status, Permissions: nzs(r.perms), NewPermissions: nzs(missing(r.perms, granted)),
		Digest: r.digest, Signer: r.signer, Signed: r.signer != "", Registry: r.registry, Revoked: rv, CreatedAt: r.created}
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
	out := ExtensionVersions{ID: id, Active: s.info(find(rs, "active"), granted, id), Pending: s.info(find(rs, "pending"), granted, id), Previous: s.info(find(rs, "previous"), granted, id)}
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
	if v.Active == nil && v.Pending == nil && v.Previous == nil {
		return v, apierr.NotFound(id+" was not installed from a registry", "Install it with installRegistryExtension.")
	}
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
		r, err := s.reg(req.Registry)
		if err != nil {
			return err
		}
		if _, exists, err := s.st.GetExt(ctx, id); err != nil {
			return err
		} else if exists {
			return apierr.Conflict("already_installed", id+" is already installed", "Use stageExtensionUpdate to move to a new version.")
		}
		v, err := s.verify(ctx, p.TenantID, r, id, req.Version, req.AllowUnsigned)
		if err != nil {
			return err
		}
		if bad := missing(req.GrantPermissions, v.pkg.Manifest.Permissions); len(bad) > 0 {
			return apierr.Validation("cannot grant permissions the extension does not request: "+strings.Join(bad, ", "), "Requested: "+strings.Join(v.pkg.Manifest.Permissions, ", ")+".")
		}
		if req.ExpectDigest != "" && v.pkg.Digest != req.ExpectDigest {
			return apierr.Conflict("plan_changed", id+" from "+r.Name()+" is not the content the plan pinned", "Plan again and confirm the new plan.")
		}
		deps, err := s.checkInstall(ctx, v, r, req)
		if err != nil {
			return err
		}
		te := store.TenantExt{ID: id, Version: v.pkg.Manifest.Version, Policy: "blocked", Granted: union(nil, req.GrantPermissions), InstalledAt: s.now().UTC()}
		if dry {
			out = ExtensionVersions{ID: id, Active: &VersionInfo{Version: te.Version, Status: "active", Permissions: nzs(v.pkg.Manifest.Permissions), NewPermissions: nzs(missing(v.pkg.Manifest.Permissions, te.Granted)), Signed: v.signer != "", Signer: v.signer, Registry: r.Name(), Digest: v.pkg.Digest}}
			return nil
		}
		if err := s.installDependencies(ctx, deps, req); err != nil {
			return err
		}
		dir, err := s.materialize(v)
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
		if err := s.st.PutExt(ctx, te); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.st.DeleteExt(ctx, id)
			return err
		}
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
		r, err := s.reg(regName)
		if err != nil {
			return err
		}
		if te.PinVersion != "" && req.Version != te.PinVersion {
			return apierr.Conflict("version_pinned", id+" is pinned to "+te.PinVersion, "Unpin it with updateExtensionPolicy first.")
		}
		if req.Version == "" { // default to the registry's latest
			hits, err := r.Search(ctx, id, "")
			if err != nil {
				return apierr.Conflict("registry_error", err.Error(), "")
			}
			for _, h := range hits {
				if h.ID == id {
					req.Version = h.Latest.Version
				}
			}
			if req.Version == "" {
				return apierr.NotFound(id+" has no installable version in "+r.Name(), "")
			}
		}
		if c := registry.CompareVersions(req.Version, act.version); c <= 0 {
			code := "already_current"
			if c < 0 {
				code = "downgrade_refused"
			}
			return apierr.Conflict(code, fmt.Sprintf("%s@%s is not newer than the installed %s", id, req.Version, act.version), "To go back to an older release use rollbackExtension.")
		}
		v, err := s.verify(ctx, p.TenantID, r, id, req.Version, req.AllowUnsigned)
		if err != nil {
			return err
		}
		if act.signer != "" && v.signer == "" {
			return apierr.Forbidden("signature_downgrade", "the installed version is signed but "+req.Version+" is not", "A signed extension cannot update to an unsigned release.")
		}
		if err := s.checkUpdate(ctx, id, v.pkg.Manifest); err != nil {
			return err
		}
		info := &VersionInfo{Version: v.pkg.Manifest.Version, Status: "pending", Permissions: nzs(v.pkg.Manifest.Permissions), NewPermissions: nzs(missing(v.pkg.Manifest.Permissions, te.Granted)),
			Digest: v.pkg.Digest, Signer: v.signer, Signed: v.signer != "", Registry: r.Name()}
		if dry {
			cur, _ := s.view(ctx, p.TenantID, id)
			cur.Pending = info
			out = cur
			return nil
		}
		dir, err := s.materialize(v)
		if err != nil {
			return err
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'retired' WHERE tenant = ? AND ext_id = ? AND status = 'pending'`, p.TenantID, id); err != nil {
			return err
		}
		if err := s.insertVersion(ctx, tx, p.TenantID, id, "pending", v, dir, r.Name()); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		out, err = s.view(ctx, p.TenantID, id)
		return err
	}()
	if dry {
		return out, err
	}
	return out, s.record(ctx, "extension.update.stage", id+"@"+req.Version, err, map[string]any{"registry": req.Registry})
}

// ApproveUpdate activates the pending version. The admin must grant every permission the new version adds,
// and must name the exact pending version they reviewed.
func (s *Service) ApproveUpdate(ctx context.Context, id string, req ApproveRequest, dry bool) (ExtensionVersions, error) {
	p, err := admin(ctx)
	if err != nil {
		return ExtensionVersions{}, err
	}
	var out ExtensionVersions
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
		if rv, why := s.isRevoked(id, pend.version); rv {
			return apierr.Forbidden("revoked", id+"@"+pend.version+" is revoked: "+why, "Stage a different version.")
		}
		if bad := missing(req.GrantPermissions, pend.perms); len(bad) > 0 {
			return apierr.Validation("cannot grant permissions the version does not request: "+strings.Join(bad, ", "), "")
		}
		granted := union(te.Granted, req.GrantPermissions)
		if still := missing(pend.perms, granted); len(still) > 0 {
			return apierr.Validation("the update needs new permissions that were not granted: "+strings.Join(still, ", "), "List them in grantPermissions to approve.")
		}
		if pm, merr := manifest.Load(pend.dir); merr == nil {
			// The graph may have changed since the update was staged (a dependency was updated or removed).
			if err := s.checkUpdate(ctx, id, pm); err != nil {
				return err
			}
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
		if _, err := tx.ExecContext(ctx, `UPDATE versions SET status = 'active' WHERE tenant = ? AND ext_id = ? AND version = ?`, p.TenantID, id, pend.version); err != nil {
			return err
		}
		te.Version, te.Granted = pend.version, granted
		if err := s.st.PutExt(ctx, te); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			_ = s.st.PutExt(ctx, old)
			return err
		}
		if err := s.publish(p.TenantID, id, pend.dir); err != nil {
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
		if rv, why := s.isRevoked(id, prev.version); rv {
			return apierr.Forbidden("revoked", target+" is revoked: "+why, "")
		}
		if pm, merr := manifest.Load(prev.dir); merr == nil {
			if err := s.checkUpdate(ctx, id, pm); err != nil { // going back changes the graph like any update
				return err
			}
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
		if err := s.publish(p.TenantID, id, prev.dir); err != nil {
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

// registryOffers is the Source of one registry: the newest stable version, fully verified (signature, trust
// keys, tenant unsigned policy, revocation) exactly like an install would, so a plan never offers what the real
// install would refuse. Only the manifest, digest and signer leave this function.
func (s *Service) registryOffers(r *registry.Client) extdeps.OfferFunc {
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
func (s *Service) checkInstall(ctx context.Context, v *verified, r *registry.Client, req InstallRequest) ([]extdeps.Step, error) {
	if s.cfg.Deps == nil {
		return nil, nil
	}
	m := v.pkg.Manifest
	root := func(ctx context.Context, id string) []extdeps.Offer {
		if id == m.ID { // exactly what was verified, not a second lookup that could answer differently
			return []extdeps.Offer{{Manifest: m, Source: r.Name(), Trust: extdeps.TrustOperator, Digest: v.pkg.Digest, Signed: v.signer != "", Signer: v.signer}}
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
