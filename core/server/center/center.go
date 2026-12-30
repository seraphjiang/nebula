// Package center is the core of the Extension Center (X45.2a, docs/EXTENSION-CENTER.md, ADR 0011): publishers who joined by invite, the
// namespaces they claimed, immutable submissions, approval records, and the writer of the signed static tree that subscribers read as a
// registry. The index key lives only in the signer (signer.go): it signs an attestation or an index only for digests that have an
// approval record, and it is never returned.
package center

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/extscan"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys (docs/CONFIG.md).
const (
	KeyEnabled      = "center.enabled"
	KeyIndexKeyFile = "center.index_key_file"
	KeyMaxPackage   = "center.limits.max_package_bytes"
	KeyMaxOpen      = "center.limits.open_submissions"
	KeyMaxPerDay    = "center.limits.submissions_per_day"
	KeyMaxExts      = "center.limits.extensions"
	KeyPublic       = "center.public"
	KeyPublicTenant = "center.public_tenant"
)

// Limits bound what one publisher can make the center hold (EC11).
type Limits struct {
	MaxPackage        int64
	OpenSubmissions   int
	SubmissionsA      int // per rolling 24 hours
	Extensions        int
	InviteMaxValidity time.Duration
}

// DefaultLimits are used when the options leave a field zero.
func DefaultLimits() Limits {
	return Limits{MaxPackage: 32 << 20, OpenSubmissions: 10, SubmissionsA: 20, Extensions: 50, InviteMaxValidity: 30 * 24 * time.Hour}
}

// Scanner is the static scan of a package (extscan.Service.Scan).
type Scanner interface {
	Scan(in extscan.Input) extscan.Summary
}

// Auditor records the audit rows of the center. The center refuses a state change when the row cannot be written.
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Options configure Open.
type Options struct {
	// Dir is the data directory (database and tree). Empty keeps the database in memory and needs TreeDir.
	Dir     string
	TreeDir string // where the signed trees live; default <Dir>/center
	Audit   Auditor
	Log     *slog.Logger
	// IndexKey signs attestations and the index. Nil means the center is not configured: it answers center_unconfigured.
	IndexKey *sign.SecretKey
	Limits   Limits
	// Enabled follows the configuration (hot). Nil means enabled.
	Enabled func(ctx context.Context) bool
	Now     func() time.Time
	// Scanner scans every submission (extscan.Service); nil opens a private enforcing scanner. A scanner that skips the scan (mode off) makes
	// every submission fail: the center never publishes what it could not scan.
	Scanner Scanner
	// Public and PublicTenant say whether the signed tree is served read only at /center/v1/ and for which tenant (config center.public,
	// center.public_tenant). Nil Public means not served.
	Public       func(ctx context.Context) bool
	PublicTenant func() string
	// LookupTXT and HTTP are the two ways a domain claim is checked (DNS TXT, well-known file). HTTP must be a guarded client (netguard);
	// the defaults are the system resolver and netguard.NewClient.
	LookupTXT func(ctx context.Context, name string) ([]string, error)
	HTTP      *http.Client
	// Notifier receives the notices of center events (submission waiting, approved, rejected, yanked, revoked, key revoked). Nil: none are sent.
	Notifier Notifier
}

// Service is the center.
type Service struct {
	db   *sql.DB
	o    Options
	log  *slog.Logger
	sgn  *signer
	lims Limits
	// swapMu serializes tree swaps (R92-01): reading what `current` points at and replacing it is one step.
	swapMu sync.Mutex
}

// Open opens the center database.
func Open(o Options) (*Service, error) {
	if o.Dir == "" && o.TreeDir == "" {
		return nil, errors.New("center: a data directory is required")
	}
	if o.TreeDir == "" {
		o.TreeDir = o.Dir + "/center"
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	l := DefaultLimits()
	if o.Limits.MaxPackage > 0 {
		l.MaxPackage = o.Limits.MaxPackage
	}
	if o.Limits.OpenSubmissions > 0 {
		l.OpenSubmissions = o.Limits.OpenSubmissions
	}
	if o.Limits.SubmissionsA > 0 {
		l.SubmissionsA = o.Limits.SubmissionsA
	}
	if o.Limits.Extensions > 0 {
		l.Extensions = o.Limits.Extensions
	}
	db, err := store.OpenModuleDB(o.Dir, "center", migrations)
	if err != nil {
		return nil, err
	}
	if o.Scanner == nil {
		sd := filepath.Join(o.TreeDir, "scan")
		if err := os.MkdirAll(sd, 0o700); err != nil {
			return nil, err
		}
		sc, err := extscan.Open(extscan.Config{DBDir: sd, Mode: extscan.ModeEnforce, Now: o.Now})
		if err != nil {
			return nil, err
		}
		o.Scanner = sc
	}
	if o.LookupTXT == nil {
		o.LookupTXT = net.DefaultResolver.LookupTXT
	}
	if o.HTTP == nil {
		o.HTTP = netguard.NewClient(netguard.Options{Timeout: 10 * time.Second})
	}
	s := &Service{db: db, o: o, log: o.Log, lims: l}
	if o.IndexKey != nil {
		s.sgn = &signer{sk: *o.IndexKey, db: db, now: o.Now}
	}
	return s, nil
}

// Close closes the database.
func (s *Service) Close() error { return s.db.Close() }

// IndexKeyID is the public id of the index key (what a subscriber pins), empty when not configured.
func (s *Service) IndexKeyID() string {
	if s.sgn == nil {
		return ""
	}
	return s.sgn.sk.Public().ID.String()
}

// IndexPublicKey is the public key file text a subscriber pins.
func (s *Service) IndexPublicKey() string {
	if s.sgn == nil {
		return ""
	}
	return s.sgn.sk.Public().File()
}

var migrations = []string{
	`CREATE TABLE invites (
		tenant TEXT NOT NULL, hash TEXT NOT NULL, created_by TEXT NOT NULL, bound_user TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
		used_by TEXT NOT NULL DEFAULT '', used_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (tenant, hash))`,
	`CREATE TABLE publishers (
		tenant TEXT NOT NULL, id TEXT NOT NULL, user_id TEXT NOT NULL, display_name TEXT NOT NULL, contact TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('pending','verified','suspended')), status_reason TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL, PRIMARY KEY (tenant, id), UNIQUE (tenant, user_id))`,
	`CREATE TABLE publisher_keys (
		tenant TEXT NOT NULL, publisher_id TEXT NOT NULL, key_id TEXT NOT NULL, public_key TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('active','retired')), created_at INTEGER NOT NULL,
		PRIMARY KEY (tenant, key_id))`,
	`CREATE TABLE namespaces (
		tenant TEXT NOT NULL, prefix TEXT NOT NULL, publisher_id TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('pending','verified')), method TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '',
		claimed_at INTEGER NOT NULL, verified_by TEXT NOT NULL DEFAULT '', verified_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (tenant, prefix))`,
	`CREATE TABLE submissions (
		tenant TEXT NOT NULL, id TEXT NOT NULL, publisher_id TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL,
		digest TEXT NOT NULL, key_id TEXT NOT NULL, size INTEGER NOT NULL, name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
		permissions TEXT NOT NULL DEFAULT '[]',
		state TEXT NOT NULL CHECK (state IN ('submitted','approved','rejected','published')), reason TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
		PRIMARY KEY (tenant, id), UNIQUE (tenant, ext_id, version))`,
	`CREATE TABLE approvals (
		tenant TEXT NOT NULL, id TEXT NOT NULL, submission_id TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL,
		digest TEXT NOT NULL, reviewer TEXT NOT NULL, policy TEXT NOT NULL, scan_hash TEXT NOT NULL DEFAULT '', at INTEGER NOT NULL,
		PRIMARY KEY (tenant, id), UNIQUE (tenant, submission_id))`,
	`CREATE TABLE published (
		tenant TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL, digest TEXT NOT NULL, approval_id TEXT NOT NULL,
		publisher_id TEXT NOT NULL, attestation TEXT NOT NULL, published_at INTEGER NOT NULL,
		PRIMARY KEY (tenant, ext_id, version))`,
	`CREATE TABLE tree_state (
		tenant TEXT NOT NULL PRIMARY KEY, serial INTEGER NOT NULL, signed_serial INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`,

	// Migrations are append only: statements 1 to 8 were shipped with X45.2a and
	// must never change (a changed shipped statement breaks every database that ran it).
	`ALTER TABLE namespaces ADD COLUMN domain TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE namespaces ADD COLUMN challenge TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE namespaces ADD COLUMN last_check INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE submissions ADD COLUMN scan TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE submissions ADD COLUMN diff TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE submissions ADD COLUMN deps TEXT NOT NULL DEFAULT '[]'`,
	// the state check gains changes_requested: SQLite cannot alter a check, so rebuild the table
	`CREATE TABLE submissions_v2 (
		tenant TEXT NOT NULL, id TEXT NOT NULL, publisher_id TEXT NOT NULL, ext_id TEXT NOT NULL, version TEXT NOT NULL,
		digest TEXT NOT NULL, key_id TEXT NOT NULL, size INTEGER NOT NULL, name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
		permissions TEXT NOT NULL DEFAULT '[]', scan TEXT NOT NULL DEFAULT '', diff TEXT NOT NULL DEFAULT '', deps TEXT NOT NULL DEFAULT '[]',
		state TEXT NOT NULL CHECK (state IN ('submitted','approved','changes_requested','rejected','published')), reason TEXT NOT NULL DEFAULT '',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
		PRIMARY KEY (tenant, id), UNIQUE (tenant, ext_id, version))`,
	`INSERT INTO submissions_v2 (tenant,id,publisher_id,ext_id,version,digest,key_id,size,name,description,permissions,scan,diff,deps,state,reason,created_at,updated_at)
		SELECT tenant,id,publisher_id,ext_id,version,digest,key_id,size,name,description,permissions,scan,diff,deps,state,reason,created_at,updated_at FROM submissions`,
	`DROP TABLE submissions`,
	`ALTER TABLE submissions_v2 RENAME TO submissions`,
	`ALTER TABLE published ADD COLUMN yanked_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE published ADD COLUMN yank_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE published ADD COLUMN yanked_by TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE published ADD COLUMN deprecated TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE published ADD COLUMN revoked_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE published ADD COLUMN revoked_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE published ADD COLUMN revoked_by TEXT NOT NULL DEFAULT ''`,
	`CREATE TABLE comments (
		tenant TEXT NOT NULL, id TEXT NOT NULL, submission_id TEXT NOT NULL, author TEXT NOT NULL, role TEXT NOT NULL,
		kind TEXT NOT NULL, text TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (tenant, id))`,
	// key revoke (X45.5): a revoked key is also retired (state), these columns say when, why and by whom
	`ALTER TABLE publisher_keys ADD COLUMN revoked_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE publisher_keys ADD COLUMN revoked_reason TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE publisher_keys ADD COLUMN revoked_by TEXT NOT NULL DEFAULT ''`,
	// key rotation statements (X45.5): signed by the old key, one per extension, published in the index for subscribers pinned to the old key
	`CREATE TABLE key_rotations (
		tenant TEXT NOT NULL, ext_id TEXT NOT NULL, from_key TEXT NOT NULL, to_key TEXT NOT NULL, publisher_id TEXT NOT NULL,
		expires TEXT NOT NULL, signature TEXT NOT NULL, created_at INTEGER NOT NULL,
		PRIMARY KEY (tenant, ext_id, from_key, to_key))`,
}

// ---- common helpers ----

var (
	reIDpart   = regexp.MustCompile(`^[a-z][a-z0-9]{2,31}$`)
	reNS       = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)*\.$`)
	reExtID    = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
	reSubmitID = regexp.MustCompile(`^cs_[0-9a-f]{16}$`)
)

// Reserved publisher ids and namespaces: the first party prefix belongs to the first-party key and the release pipeline, never to a claim.
func reserved(s string) bool {
	return s == "nebula" || strings.HasPrefix(s, "nebula.") || s == "core" || s == "admin"
}

func (s *Service) now() time.Time { return s.o.Now().UTC() }

func (s *Service) enabled(ctx context.Context) error {
	if s.o.Enabled != nil && !s.o.Enabled(ctx) {
		return apierr.New(404, "center_disabled", "the extension center is not switched on", "An operator sets "+KeyEnabled+" to true.")
	}
	return nil
}

// person returns the signed-in person. Every state changing operation of the center is for a person with a session: API tokens and service
// credentials never act as publishers or reviewers in this release (EC17 follows with publisher tokens).
func (s *Service) person(ctx context.Context) (tenant.Principal, error) {
	if err := s.enabled(ctx); err != nil {
		return tenant.Principal{}, err
	}
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("missing or invalid credentials")
	}
	if p.AuthMethod != tenant.AuthSession {
		return p, apierr.Forbidden("session_required", "the extension center can only be used by a signed-in person", "Sign in and try again.")
	}
	return p, nil
}

// admin is a person who administers the center (the admin scope; `center:admin` as its own role is a later step).
func (s *Service) admin(ctx context.Context) (tenant.Principal, error) {
	p, err := s.person(ctx)
	if err != nil {
		return p, err
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("insufficient_scope", "this needs the admin scope", "Ask an administrator.")
	}
	return p, nil
}

// publisherOf finds the publisher account of the person, or 404.
func (s *Service) publisherOf(ctx context.Context, p tenant.Principal) (*Publisher, error) {
	var pub Publisher
	var created int64
	err := s.db.QueryRowContext(ctx, `SELECT id, user_id, display_name, contact, status, status_reason, created_at FROM publishers WHERE tenant=? AND user_id=?`, p.TenantID, p.UserID).
		Scan(&pub.ID, &pub.UserID, &pub.DisplayName, &pub.Contact, &pub.Status, &pub.StatusReason, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("you have no publisher account", "Join with an invite: POST /v1/center/publishers.")
	}
	if err != nil {
		return nil, err
	}
	pub.CreatedAt = time.Unix(created, 0).UTC()
	return &pub, nil
}

// record writes an audit row; a refused row refuses the change (fail closed), like the rest of the platform's admin writes.
func (s *Service) record(ctx context.Context, action, target string, err error, detail map[string]any) error {
	outcome := "ok"
	if err != nil {
		outcome = "denied"
		if detail == nil {
			detail = map[string]any{}
		}
		var ae *apierr.Error
		if errors.As(err, &ae) {
			detail["reason"] = ae.Code
		}
	}
	if s.o.Audit == nil {
		return err
	}
	if aerr := s.o.Audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: outcome, Detail: detail}); aerr != nil && err == nil {
		return apierr.New(503, "audit_unavailable", "the center cannot change while the audit log is unavailable", "Try again once the audit log is back.")
	}
	return err
}

// EraseUser is the erasure hook of a removed person (S-029, R143-02). Their publisher profile loses the name and the contact (the publisher, its
// keys and what it published stay, because other workspaces verified signatures against them; the profile is marked suspended so nothing new is
// accepted under it), and an invite bound to them is unbound. The other columns that name a person (reviewer, author, created_by, used_by,
// verified_by, revoked_by, yanked_by) keep the opaque id only.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE publishers SET display_name='(removed)', contact='', status='suspended', status_reason='the person was removed' WHERE tenant=? AND user_id=?`, tenantID, userID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE invites SET bound_user='' WHERE tenant=? AND bound_user=?`, tenantID, userID)
	return err
}
