// Package extkv is the per-user / per-tenant key-value storage behind ctx.storage in the SDK.
// Values are JSON documents. Rows are keyed by (tenant, extension, owner, key): the tenant and the owner (the
// calling user, or "" for tenant-wide data) always come from the authenticated principal, never from the request.
package extkv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// Configuration keys.
const (
	KeyMaxValueBytes = "extstorage.max_value_bytes"
	KeyMaxKeys       = "extstorage.max_keys"
)

func init() { Register(config.Default) }

// Register declares the storage limits as configuration keys.
func Register(r *config.Registry) {
	min1 := int64(1)
	r.Register(
		config.Key{Name: KeySnapshotRetention, Type: config.Duration, Default: 30 * 24 * time.Hour, Env: "NEBULA_EXTENSIONS_MIGRATION_SNAPSHOT_RETENTION",
			Description: "How long the copy of extension documents made before the move to the access model (table ext_kv_snapshot, personal dashboard content) is kept; older copies are deleted at server start and by `nebula access snapshot purge`. 0 keeps them until purged by hand."},
		config.Key{Name: KeyMaxValueBytes, Type: config.Int, Default: 262144, Min: &min1, Hot: true, Env: "NEBULA_EXTSTORAGE_MAX_VALUE_BYTES",
			Description: "Largest JSON value one extension storage key may hold, in bytes."},
		config.Key{Name: KeyMaxKeys, Type: config.Int, Default: 2000, Min: &min1, Hot: true, Env: "NEBULA_EXTSTORAGE_MAX_KEYS",
			Description: "Most keys one extension may keep per owner (per user, or per tenant for the shared scope)."},
	)
}

var migrations = []string{
	`CREATE TABLE ext_kv (
		tenant     TEXT NOT NULL,
		ext        TEXT NOT NULL,
		owner      TEXT NOT NULL,
		key        TEXT NOT NULL,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, ext, owner, key)
	)`,
	// S-003: a key is private to its extension unless the owner marks it shared. Rows written before this column existed
	// stay private, except the documents the first-party search extension has always indexed (transitional.go).
	`ALTER TABLE ext_kv ADD COLUMN shared INTEGER NOT NULL DEFAULT 0`,
	transitionalMigration(),
	// R50-03: what the move to the access model (managed.go MigrateManaged) did. ext_kv_snapshot keeps the rows exactly as they were before
	// the first change of a run (never deleted by the server, so an operator can restore them); ext_kv_migrations keeps the report of
	// each run and marks the move as done so a start does not scan again.
	`CREATE TABLE ext_kv_snapshot (run TEXT NOT NULL, tenant TEXT NOT NULL, ext TEXT NOT NULL, owner TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, updated_at TEXT NOT NULL, shared INTEGER NOT NULL)`,
	`CREATE TABLE ext_kv_migrations (run TEXT PRIMARY KEY, at TEXT NOT NULL, report TEXT NOT NULL)`,
	// R51-03: a managed id that was already used by someone else is stored under another key; the person who asked keeps using the id they chose
	// (owner, key) -> the stored key (managed.go aliasFor).
	`CREATE TABLE ext_kv_alias (tenant TEXT NOT NULL, ext TEXT NOT NULL, owner TEXT NOT NULL, key TEXT NOT NULL, internal TEXT NOT NULL, PRIMARY KEY (tenant, ext, owner, key))`,
	// G7.2: a managed document written by a provisioning request (tenant.Provisioning) is marked; an ordinary request cannot change or delete it.
	`ALTER TABLE ext_kv ADD COLUMN provisioned INTEGER NOT NULL DEFAULT 0`,
	// G10.1: the version of the object kind the document was written under (0 for anything that is not a typed object).
	`ALTER TABLE ext_kv ADD COLUMN kind_version INTEGER NOT NULL DEFAULT 0`,
}

// Guard tells the storage API which extensions the calling tenant runs and what they were granted. It is how a
// cross-extension read is checked against kv:read:<id> on the server (S-003) instead of only in the SDK.
type Guard interface {
	// CallerGrants reports the permissions granted to extension id in the calling tenant and whether it is installed,
	// approved and loading for the calling user. ctx carries the principal.
	CallerGrants(ctx context.Context, id string) (granted []string, loaded bool)
}

// Auditor receives one entry per cross-extension read (allowed or refused).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Limits are read per request so hot reloads apply.
type Limits func() (maxValueBytes, maxKeys int)

type Service struct {
	db     *sql.DB
	limits Limits
	guard  Guard
	audit  Auditor
	acl    *authz.Engine        // resource authorization of the managed keys (managed.go)
	kinds  KindSource           // declared object kinds (G10.1)
	objMu  sync.Mutex           // guards objLk only
	objLk  map[string]*kindLock // one lock per tenant and kind: the writes of one kind's objects are serialised (quota and write are one step), other kinds and tenants are not held back (R178-08)

	foldMu    sync.Mutex
	folds     map[[32]byte]*foldRow // routine permitted cross reads folded into one audit row an hour (X25.p14-8, bounded by foldCap)
	foldTimer *time.Timer           // drops the quiet entries and writes their closing rows (R101-02); stopped by Close
	now       func() time.Time      // tests set it
}

// foldRow counts the permitted cross reads of one person, caller, target, scope and operation since the last row written for them. It keeps what is
// needed to write the closing row without a request: who it is for and a bounded piece of what was read.
type foldRow struct {
	last                  time.Time
	n                     int
	tenant, actor         string
	target, caller, scope string
	what                  string // cut to foldWhatMax bytes
	whatLen               int
	via                   map[string]any // R167-04: set when the reads were made with an extension token (extension and token id), so the closing row says token or legacy header
}

const (
	// crossFold is how often the permitted cross reads of the same person, caller, target and operation are written as one row with `count`.
	crossFold = time.Hour
	// foldCap bounds the entries: a caller can make any number of distinct keys, so past the cap a read is written at once and not remembered
	// (more audit rows, never fewer, R101-01).
	foldCap = 4096
	// foldWhatMax bounds the text of what was read that a row and an entry keep; the whole text is in the key hash and its length in the row.
	foldWhatMax = 128
	// foldSweepEvery is how often the quiet entries are dropped. The sweep runs on a timer, never per row.
	foldSweepEvery = crossFold / 4
)

// SetGuard turns on server-side caller checks for the HTTP API. Without a guard only the "direct call" rule applies.
func (s *Service) SetGuard(g Guard) { s.guard = g }

// SetAudit records cross-extension reads.
func (s *Service) SetAudit(a Auditor) { s.audit = a }

// Open opens <dir>/extkv.db (in memory for an empty dir). A nil limits means the defaults.
func Open(dir string, limits Limits) (*Service, error) {
	db, err := store.OpenModuleDB(dir, "extkv", migrations)
	if err != nil {
		return nil, err
	}
	if limits == nil {
		limits = func() (int, int) { return 262144, 2000 }
	}
	return &Service{db: db, limits: limits}, nil
}

// Close writes the closing rows of the reads still pending and closes the database.
func (s *Service) Close() error {
	s.foldMu.Lock()
	if s.foldTimer != nil {
		s.foldTimer.Stop()
	}
	s.foldMu.Unlock()
	s.flushFolds()
	return s.db.Close()
}

// PurgeExt deletes everything an extension stored in a tenant (user and tenant scope). The extensions service calls it
// when the extension is uninstalled, so a later install of the same id starts empty.
func (s *Service) PurgeExt(ctx context.Context, tenantID, ext string) error {
	var err error
	if s.acl != nil {
		err = s.purgeObjects(ctx, tenantID, ext) // G10.1: the owners and grants of its typed objects (the rows are read before they are deleted)
	}
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=?`, tenantID, ext)
	if err == nil { // R51-01: the pre-move copies of its documents go too
		_, err = s.db.ExecContext(ctx, `DELETE FROM ext_kv_snapshot WHERE tenant=? AND ext=?`, tenantID, ext)
	}
	if err == nil {
		_, err = s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=? AND ext=?`, tenantID, ext)
	}
	if err == nil && s.acl != nil {
		for _, m := range managedKeys {
			if m.Ext == ext {
				err = s.acl.PurgeType(ctx, tenantID, m.Type) // the documents are gone, so are their owners and grants
			}
		}
	}
	return err
}

// Item is one stored document.
type Item struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt string          `json:"updatedAt"`
	Shared    bool            `json:"shared,omitempty"` // readable by extensions holding kv:read:<this extension>
	// Provisioned marks a managed document that `nebula provision` wrote (G7.2): an ordinary write or delete is refused with 409 dashboard_provisioned
	// (the error of a managed document names the file to change). A property of the stored record, not a field of the document.
	Provisioned bool `json:"provisioned,omitempty"`
	// KindVersion is the version of the object kind the document was last written under (G10.1); 0 for a document that is not a typed object.
	KindVersion int `json:"kindVersion,omitempty"`
}

var (
	errScope  = errors.New("scope must be user or tenant")
	errTooBig = errors.New("value too large")
	errFull   = errors.New("too many keys")
	errTotal  = errors.New("the extension has stored as much as it may in this workspace")
)

// owner resolves the row owner from the principal. Tenant-wide writes need the admin role or scope.
func owner(p tenant.Principal, scope string, write bool) (string, error) {
	switch scope {
	case "user":
		return "u:" + p.UserID, nil
	case "tenant":
		if write && !p.HasScope("admin") {
			return "", apierr.Forbidden("tenant_storage_admin_only", "only an admin may write tenant-wide extension storage", "Use scope user for personal data.")
		}
		return "t:", nil
	}
	return "", errScope
}

func (s *Service) Get(ctx context.Context, p tenant.Principal, ext, scope, key string) (*Item, error) {
	return s.get(ctx, p, ext, scope, key, false)
}

// GetShared is Get for a reader that is not the owner: only keys the owner shared are visible, the rest do not exist.
func (s *Service) GetShared(ctx context.Context, p tenant.Principal, ext, scope, key string) (*Item, error) {
	return s.get(ctx, p, ext, scope, key, true)
}

func (s *Service) get(ctx context.Context, p tenant.Principal, ext, scope, key string, sharedOnly bool) (*Item, error) {
	if m, ok := s.managedForCtx(ctx, ext, key); ok {
		return s.mGet(ctx, p, m, scope, key, sharedOnly)
	}
	o, err := owner(p, scope, false)
	if err != nil {
		return nil, err
	}
	it := Item{Key: key}
	var v string
	var sh int
	err = s.db.QueryRowContext(ctx, `SELECT value, updated_at, shared FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, ext, o, key).Scan(&v, &it.UpdatedAt, &sh)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.Shared = isShared(ext, key, sh)
	if sharedOnly && !it.Shared {
		return nil, nil
	}
	it.Value = json.RawMessage(v)
	return &it, nil
}

func isShared(ext, key string, flag int) bool {
	if flag != 0 {
		return true
	}
	pre, ok := transitionalShared[ext]
	return ok && strings.HasPrefix(key, pre)
}

func (s *Service) List(ctx context.Context, p tenant.Principal, ext, scope, prefix string, limit int) ([]Item, error) {
	return s.list(ctx, p, ext, scope, prefix, limit, false)
}

// ListShared is List for a reader that is not the owner: only keys the owner shared.
func (s *Service) ListShared(ctx context.Context, p tenant.Principal, ext, scope, prefix string, limit int) ([]Item, error) {
	return s.list(ctx, p, ext, scope, prefix, limit, true)
}

func (s *Service) list(ctx context.Context, p tenant.Principal, ext, scope, prefix string, limit int, sharedOnly bool) ([]Item, error) {
	if m, ok := s.managedForCtx(ctx, ext, prefix); ok {
		return s.mList(ctx, p, m, scope, prefix, limit, sharedOnly)
	}
	if ms := managedUnder(ext, prefix); len(ms) > 0 { // a shorter prefix lists the managed documents too (the Search extension lists with none)
		plain, err := s.listPlain(ctx, p, ext, scope, prefix, limit, sharedOnly)
		if err != nil {
			return nil, err
		}
		for _, m := range ms {
			more, err := s.mList(ctx, p, m, scope, m.Prefix, limit, sharedOnly)
			if err != nil {
				return nil, err
			}
			plain = append(plain, more...)
		}
		sort.Slice(plain, func(i, j int) bool { return plain[i].Key < plain[j].Key })
		if len(plain) > limit {
			plain = plain[:limit]
		}
		return plain, nil
	}
	return s.listPlain(ctx, p, ext, scope, prefix, limit, sharedOnly)
}

func (s *Service) listPlain(ctx context.Context, p tenant.Principal, ext, scope, prefix string, limit int, sharedOnly bool) ([]Item, error) {
	o, err := owner(p, scope, false)
	if err != nil {
		return nil, err
	}
	// Shared is decided in Go (flag or the closed transitional table), so read until limit visible rows are found.
	rows, err := s.db.QueryContext(ctx, `SELECT key, value, updated_at, shared FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND substr(key,1,?)=? ORDER BY key`,
		p.TenantID, ext, o, len(prefix), prefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for len(out) < limit && rows.Next() {
		var it Item
		var v string
		var sh int
		if err := rows.Scan(&it.Key, &v, &it.UpdatedAt, &sh); err != nil {
			return nil, err
		}
		it.Shared = isShared(ext, it.Key, sh)
		if sharedOnly && !it.Shared {
			continue
		}
		it.Value = json.RawMessage(v)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Service) Put(ctx context.Context, p tenant.Principal, ext, scope, key string, value json.RawMessage) (*Item, error) {
	return s.PutShared(ctx, p, ext, scope, key, value, nil)
}

// PutShared stores a document. shared nil keeps the key's current visibility (private for a new key); true or false sets it.
func (s *Service) PutShared(ctx context.Context, p tenant.Principal, ext, scope, key string, value json.RawMessage, shared *bool) (*Item, error) {
	if m, ok := s.managedForCtx(ctx, ext, key); ok {
		return s.mPut(ctx, p, m, scope, key, value, shared, false)
	}
	o, err := owner(p, scope, true)
	if err != nil {
		return nil, err
	}
	maxBytes, maxKeys := s.limits()
	if len(value) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", errTooBig, len(value), maxBytes)
	}
	// R168-03: the counts and the write are one transaction. The database has one connection, so a transaction is also the lock: two writers
	// can never both see room for the last key.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var n int
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(key=?),0) FROM ext_kv WHERE tenant=? AND ext=? AND owner=?`, key, p.TenantID, ext, o).Scan(&n, &exists); err != nil {
		return nil, err
	}
	if exists == 0 && n >= maxKeys {
		return nil, fmt.Errorf("%w: limit %d", errFull, maxKeys)
	}
	// R167-03: the per person limits above do not bound an extension that many people use (a page is opened on purpose and stays open): the
	// extension's whole share of this workspace is bounded too, at ten times the per person key limit and 64 MiB.
	var tn, tbytes, old int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(LENGTH(CAST(value AS BLOB))),0), COALESCE(SUM(CASE WHEN owner=? AND key=? THEN LENGTH(CAST(value AS BLOB)) ELSE 0 END),0) FROM ext_kv WHERE tenant=? AND ext=?`, o, key, p.TenantID, ext).Scan(&tn, &tbytes, &old); err != nil {
		return nil, err
	}
	if (exists == 0 && tn >= maxKeys*ExtTotalKeysFactor) || tbytes-old+len(value) > ExtTotalBytes {
		return nil, fmt.Errorf("%w: at most %d keys and %d MB", errTotal, maxKeys*ExtTotalKeysFactor, ExtTotalBytes>>20)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	sh, keep := 0, 1
	if shared != nil {
		keep = 0
		if *shared {
			sh = 1
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(tenant,ext,owner,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at, shared=CASE WHEN ?=1 THEN ext_kv.shared ELSE excluded.shared END`,
		p.TenantID, ext, o, key, string(value), now, sh, keep); err != nil {
		return nil, err
	}
	err = tx.Commit()
	return &Item{Key: key, Value: value, UpdatedAt: now, Shared: isShared(ext, key, sh)}, err
}

func (s *Service) Delete(ctx context.Context, p tenant.Principal, ext, scope, key string) error {
	if m, ok := s.managedForCtx(ctx, ext, key); ok {
		return s.mDelete(ctx, p, m, scope, key, false)
	}
	o, err := owner(p, scope, true)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, ext, o, key)
	return err
}

func hasGrant(granted []string, perm string) bool {
	for _, g := range granted {
		if g == perm {
			return true
		}
	}
	return false
}

// access decides who may touch extension target's storage over HTTP. It returns cross=true for a permitted read of
// another extension's data (shared keys only; the caller audits it). Until extension-bound tokens exist (S-002, X32.2)
// the caller identity is the X-Nebula-Ext claim of code that already holds the session, so this is a guard rail that
// keeps honest and buggy extensions in their namespace and records cross reads; it is not a barrier against hostile
// code in the shell realm.
func (s *Service) access(ctx context.Context, p tenant.Principal, target string, write bool, scope, what string) (cross bool, err error) {
	caller := tenant.ExtCallerFrom(ctx)
	deny := func(code, msg, hint string) (bool, error) {
		if caller != "" && caller != target {
			s.auditCross(ctx, target, caller, scope, what, "denied")
		}
		return false, apierr.Forbidden(code, msg, hint)
	}
	if caller == "" { // a direct session call: the operator's tools, tests, and first-party (core namespace) extensions
		if p.HasScope("admin") || strings.HasPrefix(target, CoreNamespace) {
			return false, nil
		}
		return deny("ext_caller_required", "extension storage of "+target+" must be reached by that extension", "Call it through the SDK (ctx.storage), which names the extension in the X-Nebula-Ext header.")
	}
	granted, loaded := []string(nil), true
	if s.guard != nil {
		granted, loaded = s.guard.CallerGrants(ctx, caller)
	}
	if !loaded {
		return deny("ext_not_active", caller+" is not installed and approved for this tenant", "Install and approve the extension first.")
	}
	if caller == target {
		return false, nil
	}
	if write {
		return deny("ext_storage_foreign_write", caller+" cannot write the storage of "+target, "An extension writes only its own storage.")
	}
	if s.guard == nil || !hasGrant(granted, "kv:read:"+target) {
		return deny("ext_storage_not_granted", caller+" is not granted kv:read:"+target, "Declare the permission kv:read:"+target+" in the manifest and have an admin approve it.")
	}
	return true, nil
}

// ExtTotalKeysFactor and ExtTotalBytes bound one extension's whole storage in one workspace, across all people (R167-03).
const (
	ExtTotalKeysFactor = 10
	ExtTotalBytes      = 64 << 20
)

// CoreNamespace is the id prefix of first-party extensions.
const CoreNamespace = "nebula."

func (s *Service) auditCross(ctx context.Context, target, caller, scope, what, outcome string) {
	if s.audit == nil {
		return
	}
	if outcome != "ok" { // a denial is always its own row, at once, unabridged
		_ = s.audit.Record(ctx, audit.Entry{Action: "extstorage.cross_read", Target: target, Outcome: outcome,
			Detail: map[string]any{"caller": caller, "scope": scope, "what": what}})
		return
	}
	count, write := s.foldCross(ctx, target, caller, scope, what)
	if !write {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{Action: "extstorage.cross_read", Target: target, Outcome: outcome, Detail: foldDetail(caller, scope, what, count, false)})
}

// foldDetail is the detail of a permitted cross read row: what is cut to foldWhatMax bytes, with its full length when it was cut.
func foldDetail(caller, scope, what string, count int, closing bool) map[string]any {
	d := map[string]any{"caller": caller, "scope": scope, "what": what, "count": count}
	if len(what) > foldWhatMax {
		d["what"], d["whatLen"] = cutWhat(what), len(what)
	}
	if closing {
		d["closing"] = true
	}
	return d
}

func cutWhat(w string) string {
	if len(w) <= foldWhatMax {
		return w
	}
	cut := foldWhatMax
	for cut > 0 && !utf8.RuneStart(w[cut]) { // never cut inside a character
		cut--
	}
	return w[:cut] + "…"
}

// foldCross decides whether a permitted cross read is written now. The first read of a (tenant, person, caller, target, scope, operation) is written at
// once, and so is the first one after an hour; the reads in between are only counted and the next written row says how many it covers (an entry that no
// read follows writes a closing row from the sweep). A different person, caller, target or key is a different entry, so nothing is merged across them, and
// the tenant is part of the key. The key is a hash of the whole text. The map is bounded: when it is full a new key is written at once and not stored.
// The cost of a read is one hash and one map operation.
func (s *Service) foldCross(ctx context.Context, target, caller, scope, what string) (count int, write bool) {
	tn, who, viaExt := "", "", ""
	var via map[string]any
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		tn, who = p.TenantID, p.UserID
		if p.ExtID != "" {
			viaExt, via = p.ExtID, map[string]any{"extension": p.ExtID, "token": p.TokenID}
		}
	}
	now := s.clock()
	h := sha256.New()
	for _, f := range []string{tn, who, caller, target, scope, what, viaExt} { // a token read and a legacy header read of the same key are different entries
		fmt.Fprintf(h, "%d:%s", len(f), f)
	}
	var k [32]byte
	h.Sum(k[:0])
	s.foldMu.Lock()
	defer s.foldMu.Unlock()
	if s.folds == nil {
		s.folds = map[[32]byte]*foldRow{}
	}
	f := s.folds[k]
	if f == nil {
		if len(s.folds) >= foldCap {
			return 1, true // full: write at once, remember nothing
		}
		f = &foldRow{tenant: tn, actor: who, target: target, caller: caller, scope: scope, what: cutWhat(what), whatLen: len(what), via: via}
		s.folds[k] = f
		s.armFoldTimer()
	}
	f.n++
	if !f.last.IsZero() && now.Sub(f.last) < crossFold {
		return 0, false
	}
	count = f.n
	f.last, f.n = now, 0
	return count, true
}

func (s *Service) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// armFoldTimer starts the sweep timer when there is none (foldMu held). In tests, which drive sweepFolds by hand, now is set and no timer runs.
func (s *Service) armFoldTimer() {
	if s.foldTimer != nil || s.now != nil {
		return
	}
	s.foldTimer = time.AfterFunc(foldSweepEvery, func() {
		s.sweepFolds()
		s.foldMu.Lock()
		s.foldTimer = nil
		if len(s.folds) > 0 {
			s.armFoldTimer()
		}
		s.foldMu.Unlock()
	})
}

// sweepFolds drops the entries that were quiet for a whole window and writes the closing row of each one that still has reads pending (R101-02).
// A read after the drop is a first read again, which is written at once. The rows are written after the lock is released.
func (s *Service) sweepFolds() {
	now := s.clock()
	var closing []foldRow
	s.foldMu.Lock()
	for k, f := range s.folds {
		if now.Sub(f.last) < crossFold {
			continue
		}
		if f.n > 0 {
			closing = append(closing, *f)
		}
		delete(s.folds, k)
	}
	s.foldMu.Unlock()
	s.writeClosing(closing)
}

// flushFolds writes the closing row of every pending entry (shutdown) and keeps the entries.
func (s *Service) flushFolds() {
	var closing []foldRow
	s.foldMu.Lock()
	for _, f := range s.folds {
		if f.n > 0 {
			closing = append(closing, *f)
			f.n = 0
		}
	}
	s.foldMu.Unlock()
	s.writeClosing(closing)
}

func (s *Service) writeClosing(rows []foldRow) {
	if s.audit == nil {
		return
	}
	for _, f := range rows {
		d := foldDetail(f.caller, f.scope, f.what, f.n, true)
		if f.whatLen > foldWhatMax {
			d["whatLen"] = f.whatLen
		}
		if f.via != nil {
			d["via"] = f.via
		}
		_ = s.audit.Record(context.Background(), audit.Entry{Action: "extstorage.cross_read", Target: f.target, Outcome: "ok", Tenant: f.tenant, Actor: f.actor, Detail: d})
	}
}

func mapErr(err error) error {
	var ae *apierr.Error
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, errScope):
		return apierr.Validation(err.Error(), "Use user or tenant.")
	case errors.Is(err, errTooBig):
		return apierr.New(http.StatusRequestEntityTooLarge, "value_too_large", err.Error(), "Store less per key; the limit is the config key "+KeyMaxValueBytes+".")
	case errors.Is(err, errTotal):
		return apierr.Conflict("extension_storage_full", err.Error(), "Delete data this extension no longer needs, or ask the administrator to remove it.")
	case errors.Is(err, errKindFull):
		return apierr.Conflict("too_many_objects", err.Error(), "Delete objects of this kind you no longer need; the kind declares the limit (maxObjects).")
	case errors.Is(err, errFull):
		return apierr.Conflict("too_many_keys", err.Error(), "Delete keys you no longer need; the limit is the config key "+KeyMaxKeys+".")
	case errors.Is(err, context.DeadlineExceeded):
		return apierr.New(http.StatusGatewayTimeout, "storage_timeout", "the storage did not answer in time", "Try again; if it keeps happening, ask for fewer objects or smaller values per call.")
	}
	return apierr.Internal()
}

// Module serves the extStorage* operations.
func (s *Service) Module() httpapi.Module {
	who := func(ctx context.Context) (tenant.Principal, error) {
		p, ok := tenant.PrincipalFrom(ctx)
		if !ok {
			return p, apierr.Unauthorized("missing or invalid credentials")
		}
		return p, nil
	}
	return httpapi.Module{Name: "extkv", Handlers: map[string]httpapi.Handler{
		"extStorageList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			limit := 200
			if v := r.Query.Get("limit"); v != "" {
				fmt.Sscanf(v, "%d", &limit)
				limit = max(1, min(limit, 1000))
			}
			cross, err := s.access(ctx, p, r.Path["extId"], false, r.Path["scope"], "list:"+r.Query.Get("prefix"))
			if err != nil {
				return nil, err
			}
			list := s.List
			if cross {
				list = s.ListShared
				defer s.auditCross(ctx, r.Path["extId"], tenant.ExtCallerFrom(ctx), r.Path["scope"], "list:"+r.Query.Get("prefix"), "ok")
			}
			items, err := list(ctx, p, r.Path["extId"], r.Path["scope"], r.Query.Get("prefix"), limit)
			if err != nil {
				return nil, mapErr(err)
			}
			return map[string]any{"items": items}, nil
		},
		"extObjectKinds": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			return s.objectKinds(ctx, p, r.Query.Get("ext")), nil
		},
		"extObjectList": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			limit := 200
			if v := r.Query.Get("limit"); v != "" {
				fmt.Sscanf(v, "%d", &limit)
				limit = max(1, min(limit, 500))
			}
			return s.objectList(ctx, p, r.Path["kind"], r.Query.Get("scope"), limit)
		},
		"extObjectExport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			limit := 0
			if v := r.Query.Get("limit"); v != "" {
				fmt.Sscanf(v, "%d", &limit)
			}
			return s.objectExport(ctx, p, r.Path["kind"], r.Query.Get("scope"), r.Query.Get("after"), limit)
		},
		"extObjectImport": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			kindID := r.Path["kind"]
			_, ext, err := s.kindOf(ctx, kindID)
			if err != nil {
				return nil, err
			}
			// a write: an extension imports its own kinds only (access refuses a foreign write), the same decision as for a put
			if _, err := s.access(ctx, p, ext, true, "import", "import:"+kindID); err != nil {
				return nil, err
			}
			var req ImportRequest
			dec := json.NewDecoder(bytes.NewReader(r.Body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				return nil, apierr.Validation("the request body must be {\"bundle\": {...}, \"scope\"?, \"replace\"?}", "Send the bundle an export produced under the bundle key.")
			}
			return s.objectImport(ctx, p, kindID, req, r.DryRun)
		},
		"extStorageGet": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			cross, err := s.access(ctx, p, r.Path["extId"], false, r.Path["scope"], "get:"+r.Path["key"])
			if err != nil {
				return nil, err
			}
			get := s.Get
			if cross {
				get = s.GetShared
				defer s.auditCross(ctx, r.Path["extId"], tenant.ExtCallerFrom(ctx), r.Path["scope"], "get:"+r.Path["key"], "ok")
			}
			it, err := get(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"])
			if err != nil {
				return nil, mapErr(err)
			}
			if it == nil {
				return nil, apierr.NotFound("no such key", "GET the list operation to see which keys exist.")
			}
			return it, nil
		},
		"extStoragePut": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			if _, err := s.access(ctx, p, r.Path["extId"], true, r.Path["scope"], "put:"+r.Path["key"]); err != nil {
				return nil, err
			}
			var body struct {
				Value  json.RawMessage `json:"value"`
				Shared *bool           `json:"shared"`
			}
			if err := json.Unmarshal(r.Body, &body); err != nil || len(body.Value) == 0 {
				return nil, apierr.Validation("the request body must be {\"value\": <json>}", "Send the document under the value key.")
			}
			if r.DryRun {
				if m, ok := s.managedForCtx(ctx, r.Path["extId"], r.Path["key"]); ok {
					// G7.1: the rehearsal of a write to a managed document gives the answer the write would, access decision included
					// (a document the caller may not change is refused now, not when it is written), and stores nothing.
					it, err := s.mPut(ctx, p, m, r.Path["scope"], r.Path["key"], body.Value, body.Shared, true)
					if err != nil {
						return nil, mapErr(err)
					}
					return it, nil
				}
				if _, err := owner(p, r.Path["scope"], true); err != nil {
					return nil, mapErr(err)
				}
				return &Item{Key: r.Path["key"], Value: body.Value}, nil
			}
			it, err := s.PutShared(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"], body.Value, body.Shared)
			if err != nil {
				return nil, mapErr(err)
			}
			return it, nil
		},
		"extStorageDelete": func(ctx context.Context, r *httpapi.Request) (any, error) {
			p, err := who(ctx)
			if err != nil {
				return nil, err
			}
			if _, err := s.access(ctx, p, r.Path["extId"], true, r.Path["scope"], "delete:"+r.Path["key"]); err != nil {
				return nil, err
			}
			if r.DryRun {
				if m, ok := s.managedForCtx(ctx, r.Path["extId"], r.Path["key"]); ok { // G7.2: a dry run answers as the delete would (a provisioned document is refused)
					if err := s.mDelete(ctx, p, m, r.Path["scope"], r.Path["key"], true); err != nil {
						return nil, mapErr(err)
					}
				}
				return nil, nil
			}
			if err := s.Delete(ctx, p, r.Path["extId"], r.Path["scope"], r.Path["key"]); err != nil {
				return nil, mapErr(err)
			}
			return nil, nil
		},
	}}
}

// purgeObjects removes the resources (owner and grants) of the typed objects an extension stored in a tenant. Every object key starts with
// "<extension id>." and holds a colon; the first party documents (dashboards) are purged by type instead.
func (s *Service) purgeObjects(ctx context.Context, tenantID, ext string) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND substr(key,1,?)=?`, tenantID, ext, managedOwner, len(ext)+1, ext+".")
	if err != nil {
		return err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, k := range keys {
		if err := s.acl.Remove(ctx, authz.Ref{Tenant: tenantID, Type: ObjectType, ID: k}); err != nil {
			return err
		}
	}
	return nil
}

// kindLock is the lock of one tenant's kind; users counts the writers holding or waiting, so the entry goes when the last one is done.
type kindLock struct {
	mu    sync.Mutex
	users int
}

// lockKind takes the lock of the tenant's kind and returns the function that releases it.
func (s *Service) lockKind(tenantID, kind string) func() {
	k := tenantID + "\x00" + kind
	s.objMu.Lock()
	if s.objLk == nil {
		s.objLk = map[string]*kindLock{}
	}
	l := s.objLk[k]
	if l == nil {
		l = &kindLock{}
		s.objLk[k] = l
	}
	l.users++
	s.objMu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		s.objMu.Lock()
		if l.users--; l.users == 0 {
			delete(s.objLk, k)
		}
		s.objMu.Unlock()
	}
}
