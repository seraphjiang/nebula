package extkv

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// Managed keys (X36.5a): documents of a first-party extension whose access is decided by the authorization engine instead of by
// the storage scope alone. The first adopter is the dashboards extension. The SDK and the extension keep using scopes `user` and
// `tenant`; for a managed key they now mean what a person expects of "mine" and "shared with me":
//
//	scope user    the documents I own (private until I share them)
//	scope tenant  the documents I can reach that I do not own (workspace documents, and documents others shared with me)
//
// The row lives under the owner marker managedOwner whatever the scope; who may read, change, delete or share it is the engine's
// answer for the resource (type, key). A new key in scope user is created owned by the caller with an empty ACL; a new key in
// scope tenant is a workspace document (admin only, as before) that everyone may read. This is the only place core names the
// extension id, like transitional.go (tests/vanilla/guard.test.mjs).
const managedOwner = "r:"

// ManagedKey ties a key prefix of an extension to a resource type.
type ManagedKey struct {
	Ext, Prefix, Type string
	// Kind is set for a typed object kind an extension declares (G10.1, contributes.objects): every write is checked against its schema and
	// its limits. Such a key is Generic: it shares the resource type ObjectType, and the dashboard specific rewriting of a document's "id"
	// field does not apply to it.
	Kind *manifest.ObjectKind
}

// Generic reports a key of a declared object kind (not a first party table entry).
func (m ManagedKey) Generic() bool { return m.Kind != nil }

// ObjectType is the resource type of every object of a declared kind (G10.1). The key "<kind id>:<id>" is the resource id; the kind id starts with
// the extension id, so ids of two extensions never meet.
const ObjectType = "nebula.ext.object"

var managedKeys = []ManagedKey{{Ext: "nebula.dashboards", Prefix: "dashboards:", Type: "nebula.dashboards.dashboard"}}

// ManagedExtFor names the extension that owns the managed documents whose keys start with prefix (for example "dashboards:"). Callers outside
// this package (the provisioning client) look the extension up here instead of naming it, so this table stays the only place core knows it.
func ManagedExtFor(prefix string) (string, bool) {
	for _, m := range managedKeys {
		if m.Prefix == prefix {
			return m.Ext, true
		}
	}
	return "", false
}

// ManagedTypes are the resource types the managed keys need registered in the engine.
func ManagedTypes() []authz.TypeDef {
	var out []authz.TypeDef
	def := func(name, title string) authz.TypeDef {
		return authz.TypeDef{
			Name: name, Title: title,
			RolePerms: []authz.RolePerm{
				// today: anyone who may write can keep personal documents; admins govern workspace documents and nothing private
				{Scope: "write", Applies: authz.AppliesAll, Actions: []string{authz.Create}},
				{Scope: "admin", Applies: authz.AppliesUnowned, Actions: []string{"*"}},
				{Scope: "admin", Applies: authz.AppliesAll, Actions: []string{authz.Create, authz.CreateShared}},
			},
			Sharing: authz.Sharing{Everyone: "write", Groups: true, Users: true},
		}
	}
	for _, m := range managedKeys {
		out = append(out, def(m.Type, "Dashboard"))
	}
	// G10.1: the one type of every declared object kind, with the same rules as a dashboard: private to its owner until shared, workspace objects
	// written by admins and read by everyone, sharing to users and groups by whoever holds the share right.
	return append(out, def(ObjectType, "Extension object"))
}

// SetAccess turns on resource authorization for the managed keys. Without it a managed key is refused (fail closed).
func (s *Service) SetAccess(e *authz.Engine) { s.acl = e }

func managedFor(ext, key string) (ManagedKey, bool) {
	for _, m := range managedKeys {
		if m.Ext == ext && strings.HasPrefix(key, m.Prefix) {
			return m, true
		}
	}
	return ManagedKey{}, false
}

// KindSource tells the storage which object kinds an extension declares for the calling tenant (G10.1). It answers from the extension installed in
// the tenant (enabled or not), so an object key can never be written as a plain document while its kind exists. ctx carries the principal.
type KindSource interface {
	ObjectKindsFor(ctx context.Context, extID string) []*manifest.ObjectKind
	// AllObjectKinds lists the kinds of every extension installed for the tenant that the caller may see.
	AllObjectKinds(ctx context.Context) []*manifest.ObjectKind
}

// SetKinds turns on typed objects (contributes.objects). Without it no key is a typed object.
func (s *Service) SetKinds(k KindSource) { s.kinds = k }

// managedForCtx is managedFor plus the declared object kinds of ext. The key of an object starts with its kind id, which starts with the extension id
// and a dot, so a key that does not has no kind and costs no lookup.
func (s *Service) managedForCtx(ctx context.Context, ext, key string) (ManagedKey, bool) {
	if m, ok := managedFor(ext, key); ok {
		return m, true
	}
	if s.kinds == nil {
		return ManagedKey{}, false
	}
	i := strings.IndexByte(key, ':')
	if i <= 0 || !strings.HasPrefix(key, ext+".") {
		return ManagedKey{}, false
	}
	for _, k := range s.kinds.ObjectKindsFor(ctx, ext) {
		if k.ID == key[:i] && k.Ext == ext {
			return ManagedKey{Ext: ext, Prefix: k.Prefix(), Type: ObjectType, Kind: k}, true
		}
	}
	return ManagedKey{}, false
}

// managedForList decides for a list prefix: managed when the prefix is at least as long as the managed prefix and starts with it. A
// shorter prefix would list managed and unmanaged keys together; that is answered for the unmanaged ones only and never
// includes managed rows (they sit under another owner marker).
func managedForList(ext, prefix string) (ManagedKey, bool) { return managedFor(ext, prefix) }

// managedUnder lists the managed keys of ext whose prefix extends a shorter list prefix.
func managedUnder(ext, prefix string) []ManagedKey {
	var out []ManagedKey
	for _, m := range managedKeys {
		if m.Ext == ext && len(prefix) < len(m.Prefix) && strings.HasPrefix(m.Prefix, prefix) {
			out = append(out, m)
		}
	}
	return out
}

// confusableID reports a person id that could be mistaken for an owner marker of the storage rows ("r:", "t:" or "u:<id>"). The row owner of
// a managed document is the constant managedOwner and the person is kept in the engine, so there is no known collision; refusing such ids
// at the door keeps it that way (R50-09).
func confusableID(id string) bool {
	return id == "" || strings.HasPrefix(id, "r:") || strings.HasPrefix(id, "t:") || strings.HasPrefix(id, "u:")
}

var errBadPerson = apierr.Forbidden("unsupported_user_id", "this account's id cannot own shared documents", "Ask an administrator to give the account a plain id.")

var errNoAccess = apierr.New(503, "access_engine_unavailable", "access control is not available", "Try again in a moment; if it persists ask an administrator.")

func (s *Service) mGet(ctx context.Context, p tenant.Principal, m ManagedKey, scope, key string, sharedOnly bool) (*Item, error) {
	if s.acl == nil {
		return nil, errNoAccess
	}
	if confusableID(p.UserID) {
		return nil, errBadPerson
	}
	ap := authz.FromTenant(p)
	asked := key
	if scope == "user" { // R51-03: the key a person created is theirs even when the stored key had to differ
		if k2 := s.aliasFor(ctx, p, m, key); k2 != "" {
			key = k2
		}
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: key}
	if d := s.acl.Can(ctx, ap, authz.Read, ref); !d.Allow {
		if d.Err != nil {
			return nil, apierr.Internal()
		}
		return nil, nil
	}
	owner, found, err := s.acl.Exists(ctx, ref)
	if err != nil || !found {
		return nil, err
	}
	if !scopeMatches(scope, owner, p.UserID) {
		return nil, nil
	}
	it := Item{Key: key}
	if owner == p.UserID {
		it.Key = asked
	}
	var v string
	var sh, pv int
	err = s.db.QueryRowContext(ctx, `SELECT value, updated_at, shared, provisioned, kind_version FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, m.Ext, managedOwner, key).Scan(&v, &it.UpdatedAt, &sh, &pv, &it.KindVersion)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.Shared = mShared(sh)
	it.Provisioned = pv == 1
	it.Value = json.RawMessage(v)
	if owner != "" && owner != p.UserID && !m.Generic() { // R52-01: a document someone shared names itself by the key it has for me
		it.Value = rewriteValueID(it.Value, "", strings.TrimPrefix(key, m.Prefix))
	}
	return &it, nil
}

// mShared is the Shared flag reported for a managed document. Whether a cross-extension reader (kv:read:<id>, for example the
// Search extension) may see a managed document is the engine's read decision for that reader, the same one a direct read gets
// (R50-02): the transitional table (transitional.go) plays no part here, so a document created private stays private to Search
// as well, and one migrated from today's data is exactly as visible as it was (private personal documents, readable workspace
// ones). sharedOnly therefore needs no extra test on this path.
func mShared(int) bool { return true }

func scopeMatches(scope, owner, me string) bool {
	if scope == "user" {
		return owner != "" && owner == me
	}
	return owner == "" || owner != me
}

func (s *Service) mList(ctx context.Context, p tenant.Principal, m ManagedKey, scope, prefix string, limit int, sharedOnly bool) ([]Item, error) {
	return s.mListAfter(ctx, p, m, scope, prefix, "", limit, sharedOnly)
}

// mListAfter is mList from the key after `after` (empty: from the start), in the same order; the rows before it are not read (G10.3 paging).
func (s *Service) mListAfter(ctx context.Context, p tenant.Principal, m ManagedKey, scope, prefix, after string, limit int, sharedOnly bool) ([]Item, error) {
	if s.acl == nil {
		return nil, errNoAccess
	}
	if confusableID(p.UserID) {
		return nil, errBadPerson
	}
	items, err := s.acl.Filter(ctx, authz.FromTenant(p), authz.Read, m.Type)
	if err != nil {
		return nil, apierr.Internal()
	}
	// R52-01: a person's own documents are listed under the id they chose (their alias), everyone else's under the stored key.
	back := map[string]string{}
	if scope == "user" {
		rows, err := s.db.QueryContext(ctx, `SELECT internal, key FROM ext_kv_alias WHERE tenant=? AND ext=? AND owner=?`, p.TenantID, m.Ext, p.UserID)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var in, k string
			if err := rows.Scan(&in, &k); err != nil {
				rows.Close()
				return nil, err
			}
			back[in] = k
		}
		rows.Close()
	}
	type pair struct{ shown, stored, owner string }
	var ps []pair
	for _, it := range items {
		shown := it.ID
		if it.Owner == p.UserID && back[it.ID] != "" {
			shown = back[it.ID]
		}
		if strings.HasPrefix(shown, prefix) && shown > after && scopeMatches(scope, it.Owner, p.UserID) {
			ps = append(ps, pair{shown, it.ID, it.Owner})
		}
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].shown < ps[j].shown })
	out := []Item{}
	for _, x := range ps {
		if len(out) >= limit {
			break
		}
		it, err := s.mGetRow(ctx, p, m, x.stored, sharedOnly)
		if err != nil {
			return nil, err
		}
		if it != nil {
			it.Key = x.shown
			if x.owner != "" && x.owner != p.UserID && !m.Generic() {
				it.Value = rewriteValueID(it.Value, "", strings.TrimPrefix(x.stored, m.Prefix))
			}
			out = append(out, *it)
		}
	}
	return out, nil
}

// mGetRow reads the data row of a key the engine already allowed.
func (s *Service) mGetRow(ctx context.Context, p tenant.Principal, m ManagedKey, key string, sharedOnly bool) (*Item, error) {
	it := Item{Key: key}
	var v string
	var sh, pv int
	err := s.db.QueryRowContext(ctx, `SELECT value, updated_at, shared, provisioned, kind_version FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, m.Ext, managedOwner, key).Scan(&v, &it.UpdatedAt, &sh, &pv, &it.KindVersion)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	it.Shared = mShared(sh)
	it.Provisioned = pv == 1
	it.Value = json.RawMessage(v)
	return &it, nil
}

// mPut creates or replaces a managed document. dry validates only.
func (s *Service) mPut(ctx context.Context, p tenant.Principal, m ManagedKey, scope, key string, value json.RawMessage, shared *bool, dry bool) (*Item, error) {
	return s.mPutMode(ctx, p, m, scope, key, value, shared, dry, false)
}

// mPutMode is mPut for the caller of a batch (G10.2 import): with bulk the caller holds the kind's lock and has counted the person's objects and the
// room once for the whole batch, so this call does not list the person's objects and count the kind again for every item (R180-01). Everything else
// (the schema, the access decision, the provisioning mark, the key) is checked as for any put.
func (s *Service) mPutMode(ctx context.Context, p tenant.Principal, m ManagedKey, scope, key string, value json.RawMessage, shared *bool, dry, bulk bool) (*Item, error) {
	if s.acl == nil {
		return nil, errNoAccess
	}
	if confusableID(p.UserID) {
		return nil, errBadPerson
	}
	if scope != "user" && scope != "tenant" {
		return nil, errScope
	}
	maxBytes, maxKeys := s.limits()
	if len(value) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes, limit %d", errTooBig, len(value), maxBytes)
	}
	if m.Kind != nil { // G10.1: the schema and the limits of the kind, before anything is decided about the key; the problems name fields and rules, never a value
		if len(key) <= len(m.Prefix) {
			return nil, apierr.Validation("the key must be \""+m.Prefix+"\" followed by the object's id", "Name the object after the kind id and a colon.")
		}
		if len(key) > MaxObjectKey { // the storage key is 128 characters at most, as the path of a put says (R180-02): an id that makes it longer is refused here, for a put, its dry run and an import alike
			return nil, apierr.Validation("this id makes the key longer than "+strconv.Itoa(MaxObjectKey)+" characters", "Use a shorter object id; the key is the kind id, a colon and the id.")
		}
		if !bundleID.MatchString(key[len(m.Prefix):]) { // R181-03: an object that is put must be one an export can hand out and an import take back
			return nil, apierr.Validation("the object id must be 1 to 80 letters, digits, dots, dashes, tildes or underscores, starting with a letter or digit", "Use such an id after the kind id and a colon.")
		}
		if probs := m.Kind.Validate(value); len(probs) > 0 {
			return nil, apierr.Validation("the object does not fit the kind "+m.Kind.ID+": "+strings.Join(probs, "; "), "Fix the fields named; GET /v1/ext-objects/kinds shows the schema.")
		}
		if !bulk {
			defer s.lockKind(p.TenantID, m.Kind.ID)() // the count of a kind and the write are one step: two writers cannot both take the last place
		}
	}
	ap := authz.FromTenant(p)
	asked := key // what the caller named; the answer always names it (R51-03)
	aliased := false
	if scope == "user" {
		if k2 := s.aliasFor(ctx, p, m, key); k2 != "" { // an earlier create of this id: the document sits under a server key
			key, aliased = k2, true
		}
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: key}
	owner, found, err := s.acl.Exists(ctx, ref)
	if err != nil {
		return nil, apierr.Internal()
	}
	// R52-01: a new personal document is always stored under a key the server picks (the id plus a random suffix), whether the id is
	// free or not, and the person's id is kept only as their own alias (ext_kv_alias). So the answer, the list and the stored key shape
	// are the same for a taken and a free id, and the work done is the same too. A document that already exists under the asked key and
	// is the person's own (written before aliases, or under a key they were given) keeps being updated in place.
	update := found && (scope != "user" || aliased || owner == p.UserID)
	aliasOf := ""
	created := false
	switch {
	case update:
		if d := s.acl.Can(ctx, ap, authz.Write, ref); !d.Allow {
			if d.Err != nil {
				return nil, apierr.Internal()
			}
			if scope == "tenant" { // R52-02: an admin naming a key that a private document holds is refused as for any document they cannot reach, and the operator sees it
				s.auditDenied(ctx, p, m, asked)
			}
			return nil, authz.APIError(&authz.DenialError{Hidden: d.Hidden, Reason: d.Reason})
		}
		if s.provisionedRow(ctx, p.TenantID, m.Ext, key) && !tenant.Provisioning(ctx) { // after the access decision: someone who may not write it learns nothing; a dry run answers the same
			return nil, errProvisioned(strings.TrimPrefix(key, m.Prefix))
		}
		if owner != "" && owner != p.UserID && !m.Generic() {
			// R53-01: a sharee reads the document under the stored key, so their copy carries that key as its id. Writing it back must
			// not change what the owner reads: restore the id the owner knows (their alias, or the stored key when it never had one).
			value = rewriteValueID(value, "", s.ownerID(ctx, p.TenantID, m, owner, key))
		}
	case scope == "user":
		if !bulk { // a batch counted once, for all of its items (importLimits)
			n, own, err := s.ownCounts(ctx, p, m)
			if err != nil {
				return nil, err
			}
			if n >= maxKeys {
				return nil, fmt.Errorf("%w: limit %d", errFull, maxKeys)
			}
			if err := s.kindRoom(ctx, p, m, len(value), own, true); err != nil {
				return nil, err
			}
		}
		if d := s.acl.Can(ctx, ap, authz.Create, ref); !d.Allow {
			return nil, authz.APIError(&authz.DenialError{Hidden: d.Hidden, Reason: d.Reason, Err: d.Err})
		}
		if !dry {
			for try := 0; ; try++ {
				cand := freshKey(m, asked)
				ref.ID = cand
				err := s.acl.Create(ctx, ap, ref, authz.CreateOpts{})
				if err == nil {
					key, created, aliasOf = cand, true, asked
					break
				}
				if errors.Is(err, authz.ErrExists) && try < 5 { // an astronomically unlikely clash of random keys
					continue
				}
				return nil, authz.APIError(err)
			}
		}
	default: // a new workspace document
		if d := s.acl.Can(ctx, ap, authz.CreateShared, ref); !d.Allow {
			if d.Err != nil {
				return nil, apierr.Internal()
			}
			return nil, apierr.Forbidden("tenant_storage_admin_only", "only an admin may write tenant-wide extension storage", "Use scope user for personal data.")
		}
		if !bulk {
			if err := s.kindRoom(ctx, p, m, len(value), 0, false); err != nil {
				return nil, err
			}
		}
		if !dry {
			if err := s.acl.Create(ctx, ap, ref, authz.CreateOpts{Workspace: true, Grants: []authz.GrantSpec{{Kind: authz.KindEveryone, Level: authz.Read}}}); err != nil {
				return nil, authz.APIError(err)
			}
			created = true
		}
	}
	if dry {
		return &Item{Key: asked, Value: value}, nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	sh, keep := 0, 1
	if shared != nil {
		keep = 0
		if *shared {
			sh = 1
		}
	}
	// G7.2: only a provisioning request writing a workspace document marks it (a provisioning request for a personal document does not); an
	// ordinary write never gets here for a marked one, so the update takes the new value of the mark as it is.
	pv := b2i(scope == "tenant" && tenant.Provisioning(ctx))
	kv := 0
	if m.Kind != nil {
		kv = m.Kind.Version
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO ext_kv(tenant,ext,owner,key,value,updated_at,shared,provisioned,kind_version) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant,ext,owner,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at, shared=CASE WHEN ?=1 THEN ext_kv.shared ELSE excluded.shared END, provisioned=excluded.provisioned, kind_version=excluded.kind_version`,
		p.TenantID, m.Ext, managedOwner, key, string(value), now, sh, pv, kv, keep)
	if err != nil {
		if created {
			ref.ID = key
			_ = s.acl.Remove(ctx, ref) // no data, no resource
		}
		return nil, err
	}
	if update && !dry && scope == "tenant" && tenant.Provisioning(ctx) { // R180-03: a run of provisioning puts the workspace's read access back if it was lost
		if err := s.reassertWorkspaceRead(ctx, ap, authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: key}); err != nil {
			return nil, err
		}
	}
	if aliasOf != "" {
		if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO ext_kv_alias(tenant,ext,owner,key,internal) VALUES(?,?,?,?,?)`, p.TenantID, m.Ext, p.UserID, aliasOf, key); err != nil {
			ref.ID = key
			_, _ = s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, m.Ext, managedOwner, key)
			_ = s.acl.Remove(ctx, ref)
			return nil, err
		}
		s.auditCreate(ctx, p, m, aliasOf, key)
	}
	return &Item{Key: asked, Value: value, UpdatedAt: now, Shared: isShared(m.Ext, asked, sh), Provisioned: pv == 1, KindVersion: kv}, nil
}

// MaxObjectKey is the longest storage key of an object ("<kind id>:<object id>"), as the ext-storage path says.
const MaxObjectKey = 128

var (
	errKindFull = errors.New("the kind has as many objects as it may have in this workspace")
)

// kindRoom checks the quotas a new object of a declared kind must fit (G10.1): the kind's own count in the workspace (maxObjects of the kind), and the
// extension's whole share of the workspace (the same keys and bytes limit as its plain storage, R167-03). Objects that are changed need no room. It
// does nothing for a first party table key.
// perPersonObjects is the number of objects of one kind that one person may hold: a quarter of the kind's limit, at least 2 (or the whole limit when
// that is smaller), so one person cannot fill a workspace's room for the kind (R178-06); beyond the first 2 it is also bounded by the use of the room (R179-02). ReservedObjects is the room that ordinary people leave for
// workspace objects (administrators, provisioning): a fifth of the limit, none for a kind of fewer than 5.
func perPersonObjects(k *manifest.ObjectKind) int { return min(k.MaxObjects, max(2, k.MaxObjects/4)) }

// perPersonFloor is the number of objects of a kind that a person can always create while the kind has room (R179-02).
func perPersonFloor(k *manifest.ObjectKind) int { return min(2, perPersonObjects(k)) }

func reservedObjects(k *manifest.ObjectKind) int {
	return k.MaxObjects / 5
}

// kindRoom checks the limits of a kind before a create. own is the number of the person's own objects of the kind; personal is true for a create
// in the person's own scope, which is held to the per-person share and leaves the reserve free.
// ownCounts counts the person's own objects of the extension (n) and of the kind (own) with one read of what the engine lets them see.
func (s *Service) ownCounts(ctx context.Context, p tenant.Principal, m ManagedKey) (n, own int, err error) {
	mine, e := s.acl.Filter(ctx, authz.FromTenant(p), authz.Read, m.Type)
	if e != nil {
		return 0, 0, apierr.Internal()
	}
	for _, it := range mine {
		if it.Owner == p.UserID && (m.Kind == nil || strings.HasPrefix(it.ID, m.Prefix)) { // an object kind counts its own, not another extension's
			n++
			if m.Kind != nil && strings.HasPrefix(it.ID, m.Kind.Prefix()) {
				own++
			}
		}
	}
	return n, own, nil
}

func (s *Service) kindRoom(ctx context.Context, p tenant.Principal, m ManagedKey, size, own int, personal bool) error {
	return s.kindRoomFor(ctx, p, m, size, own, personal, 1)
}

// kindRoomFor is kindRoom for n new objects of size bytes together (an import adds many at once).
func (s *Service) kindRoomFor(ctx context.Context, p tenant.Principal, m ManagedKey, size, own int, personal bool, n int) error {
	if m.Kind == nil {
		return nil
	}
	_, maxKeys := s.limits()
	var all, mine, bytes int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(substr(key,1,?)=?),0), COALESCE(SUM(LENGTH(CAST(value AS BLOB))),0) FROM ext_kv WHERE tenant=? AND ext=? AND owner=?`,
		len(m.Prefix), m.Prefix, p.TenantID, m.Ext, managedOwner).Scan(&all, &mine, &bytes)
	if err != nil {
		return err
	}
	if mine+n > m.Kind.MaxObjects {
		return fmt.Errorf("%w: at most %d", errKindFull, m.Kind.MaxObjects)
	}
	if personal {
		if own+n > perPersonObjects(m.Kind) {
			return fmt.Errorf("%w: one person may hold at most %d of this kind", errKindFull, perPersonObjects(m.Kind))
		}
		// R179-02: past the first objects a person may always hold (perPersonFloor), more is allowed only while the objects of the workspace are under
		// half of the room that ordinary people have. A few people can hold up to their full share, and the other half stays open for everybody else's first ones.
		if own+n > perPersonFloor(m.Kind) && mine+n > (m.Kind.MaxObjects-reservedObjects(m.Kind))/2 {
			return fmt.Errorf("%w: the room of this kind is shared; beyond %d objects a person may add more only while the workspace holds few", errKindFull, perPersonFloor(m.Kind))
		}
		if mine+n+reservedObjects(m.Kind) > m.Kind.MaxObjects {
			return fmt.Errorf("%w: the last %d places are kept for workspace objects", errKindFull, reservedObjects(m.Kind))
		}
	}
	if all+n > maxKeys*ExtTotalKeysFactor || bytes+size > ExtTotalBytes {
		return fmt.Errorf("%w: at most %d keys and %d MB", errTotal, maxKeys*ExtTotalKeysFactor, ExtTotalBytes>>20)
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// provisionedRow reports whether the managed document is marked by provisioning.
func (s *Service) provisionedRow(ctx context.Context, tenantID, ext, key string) bool {
	var pv int
	_ = s.db.QueryRowContext(ctx, `SELECT provisioned FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, tenantID, ext, managedOwner, key).Scan(&pv)
	return pv == 1
}

// Provisioned reports whether the managed resource (a dashboard, a typed object) is marked by provisioning; id is the stored key. The access
// operations ask it so that the sharing of a provisioned document is as fixed as its content (R180-03).
func (s *Service) Provisioned(ctx context.Context, tenantID, typ, id string) bool {
	if typ == ObjectType {
		i := strings.IndexByte(id, ':')
		if i <= 0 {
			return false
		}
		j := strings.LastIndexByte(id[:i], '.')
		if j <= 0 {
			return false
		}
		return s.provisionedRow(ctx, tenantID, id[:j], id)
	}
	for _, m := range managedKeys {
		if m.Type == typ && strings.HasPrefix(id, m.Prefix) {
			return s.provisionedRow(ctx, tenantID, m.Ext, id)
		}
	}
	return false
}

// ManagedTypeFor names the resource type of the managed documents whose keys start with prefix.
func ManagedTypeFor(prefix string) (string, bool) {
	for _, m := range managedKeys {
		if m.Prefix == prefix {
			return m.Type, true
		}
	}
	return "", false
}

// reassertWorkspaceRead makes sure a workspace document that provisioning writes is readable by the workspace (the access every new one gets): a
// provisioning file declares no other sharing, so the declared state is "everyone reads". An everyone grant of any level is left as it is.
func (s *Service) reassertWorkspaceRead(ctx context.Context, ap authz.Principal, ref authz.Ref) error {
	a, err := s.acl.Describe(ctx, ap, ref)
	if err != nil {
		return authz.APIError(err)
	}
	for _, g := range a.Grants {
		if g.Kind == authz.KindEveryone {
			return nil
		}
	}
	if _, err := s.acl.Grant(ctx, ap, ref, authz.GrantSpec{Kind: authz.KindEveryone, Level: authz.Read}); err != nil {
		return authz.APIError(err)
	}
	return nil
}

// errProvisioned answers an ordinary change or delete of a managed document that provisioning wrote (G7.2).
func errProvisioned(id string) error {
	return apierr.Conflict("dashboard_provisioned", "the document "+strconv.Quote(id)+" is managed by provisioning and cannot be changed or deleted here",
		"Change it in the provisioning file and run `nebula provision`; a change made here would be undone by the next run.")
}

// auditCreate records every new personal document with the id the person asked for and the key it is stored under
// (extstorage.id_alias, outcome ok), whether the id was free or not, so the collision path costs the same writes as the free path.
// Only the operator sees "taken"; the caller is told nothing (R52-01).
func (s *Service) auditCreate(ctx context.Context, p tenant.Principal, m ManagedKey, asked, stored string) {
	if s.audit == nil {
		return
	}
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ext_kv_alias WHERE tenant=? AND ext=? AND key=? AND owner<>?`, p.TenantID, m.Ext, asked, p.UserID).Scan(&n)
	_, taken, _ := s.acl.Exists(ctx, authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: asked})
	_ = s.audit.Record(ctx, audit.Entry{Action: "extstorage.id_alias", Target: m.Type + "/" + asked, Outcome: "ok", Tenant: p.TenantID, Actor: p.UserID, Detail: map[string]any{"storedAs": stored, "taken": taken || n > 0}})
}

// auditDenied records an admin's workspace create refused because the key is held by a document they cannot write (R52-02).
func (s *Service) auditDenied(ctx context.Context, p tenant.Principal, m ManagedKey, asked string) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{Action: "extstorage.tenant_create_denied", Target: m.Type + "/" + asked, Outcome: "denied", Tenant: p.TenantID, Actor: p.UserID})
}

// aliasFor returns the stored key behind a key this person created while it was taken, or "" when there is none (or it is gone or no longer theirs).
func (s *Service) aliasFor(ctx context.Context, p tenant.Principal, m ManagedKey, key string) string {
	var in string
	if s.db.QueryRowContext(ctx, `SELECT internal FROM ext_kv_alias WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, m.Ext, p.UserID, key).Scan(&in) != nil {
		return ""
	}
	if o, ok, err := s.acl.Exists(ctx, authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: in}); err != nil || !ok || o != p.UserID {
		return ""
	}
	return in
}

// ownerID is the id (without the managed prefix) the owner of a document stored under key sees in its id field: the alias they chose
// when one exists, else the stored key.
func (s *Service) ownerID(ctx context.Context, tenantID string, m ManagedKey, owner, key string) string {
	var alias string
	if s.db.QueryRowContext(ctx, `SELECT key FROM ext_kv_alias WHERE tenant=? AND ext=? AND owner=? AND internal=?`, tenantID, m.Ext, owner, key).Scan(&alias) == nil && alias != "" {
		return strings.TrimPrefix(alias, m.Prefix)
	}
	return strings.TrimPrefix(key, m.Prefix)
}

// ResolveManaged maps the id a person chose for a managed document of resource type typ to the key it is stored under (their alias),
// or returns id unchanged. The access API calls it so the Share dialog works with the id the person knows (R52-01).
func (s *Service) ResolveManaged(ctx context.Context, p tenant.Principal, typ, id string) string {
	if s.acl == nil {
		return id
	}
	for _, m := range managedKeys {
		if m.Type == typ {
			if k := s.aliasFor(ctx, p, m, id); k != "" {
				return k
			}
		}
	}
	if typ == ObjectType { // G10.1: the id of an object is "<kind id>:<id>"; the extension is the kind id minus its last segment
		if i := strings.IndexByte(id, ':'); i > 0 {
			if j := strings.LastIndexByte(id[:i], '.'); j > 0 {
				if k := s.aliasFor(ctx, p, ManagedKey{Ext: id[:j], Prefix: id[:i+1], Type: ObjectType}, id); k != "" {
					return k
				}
			}
		}
	}
	return id
}

// freshKey is the requested key plus a random suffix, within the key length limit.
func freshKey(m ManagedKey, asked string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	const al = "0123456789abcdefghijklmnopqrstuvwxyz"
	suf := []byte{'-'}
	for _, c := range b {
		suf = append(suf, al[int(c)%len(al)])
	}
	if len(asked) > 120 {
		asked = asked[:120]
	}
	return asked + string(suf)
}

// rewriteValueID sets the document's own "id" field to newID when it names oldID (the stored key changed, the document follows).
func rewriteValueID(v json.RawMessage, oldID, newID string) json.RawMessage {
	return json.RawMessage(rewriteID(string(v), oldID, newID))
}

func (s *Service) mDelete(ctx context.Context, p tenant.Principal, m ManagedKey, scope, key string, dry bool) error {
	if s.acl == nil {
		return errNoAccess
	}
	if confusableID(p.UserID) {
		return errBadPerson
	}
	ap := authz.FromTenant(p)
	if scope == "user" {
		if k2 := s.aliasFor(ctx, p, m, key); k2 != "" {
			key = k2
		}
	}
	ref := authz.Ref{Tenant: p.TenantID, Type: m.Type, ID: key}
	owner, found, err := s.acl.Exists(ctx, ref)
	if err != nil {
		return apierr.Internal()
	}
	if !found || scope == "user" && owner != p.UserID {
		return nil // idempotent, and nothing to say about someone else's key
	}
	d := s.acl.Can(ctx, ap, authz.Delete, ref)
	if d.Err != nil {
		return apierr.Internal()
	}
	if !d.Allow {
		if d.Hidden {
			return nil
		}
		return authz.APIError(&authz.DenialError{Reason: d.Reason})
	}
	if s.provisionedRow(ctx, p.TenantID, m.Ext, key) && !tenant.Provisioning(ctx) {
		return errProvisioned(strings.TrimPrefix(key, m.Prefix))
	}
	if dry {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, p.TenantID, m.Ext, managedOwner, key); err != nil {
		return err
	}
	if err := s.acl.Delete(ctx, ap, ref); err != nil {
		return authz.APIError(err)
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=? AND ext=? AND internal=?`, p.TenantID, m.Ext, key)
	return nil
}

// ---- migration of the data written before the engine (X36.3d for this type) ----

// MigrationLine is one document of the report.
type MigrationLine struct {
	Tenant  string   `json:"tenant"`
	From    string   `json:"from"` // "user:<id>/<key>" or "tenant/<key>"
	To      string   `json:"to"`   // the managed key
	Owner   string   `json:"owner"`
	Grants  []string `json:"grants"`
	Renamed bool     `json:"renamed,omitempty"`
}

// MigrationReport lists every document that moves (or would move).
type MigrationReport struct {
	DryRun bool            `json:"dryRun"`
	Run    string          `json:"run,omitempty"` // id of the persisted run (ext_kv_migrations, and ext_kv_snapshot holds the rows as they were)
	Lines  []MigrationLine `json:"lines"`
	Failed string          `json:"failed,omitempty"` // set on a report saved after a run stopped on an error
}

// MigrateManaged moves documents of managed keys that still sit under the old owner markers ("u:<user>" and "t:") to the resource
// model, keeping today's behaviour: a personal document is owned by its user with an empty ACL (private); a workspace
// document has no owner and everyone may read it (admins keep writing it by their role). Idempotent; a second run finds nothing. Before the first
// change of a run the affected rows are copied to ext_kv_snapshot and the report is saved to ext_kv_migrations (R50-03).
// A key already used by another document is renamed with a suffix (listed in the report); a document's own "id" field follows. With
// dryRun nothing is written. Needs the access engine (SetAccess).
func (s *Service) MigrateManaged(ctx context.Context, dryRun bool) (*MigrationReport, error) {
	if s.acl == nil {
		return nil, errNoAccess
	}
	rep := &MigrationReport{DryRun: dryRun, Lines: []MigrationLine{}}
	run := ""
	// R51-02: the report is saved whatever happens after the first snapshot, so a failure in the middle of a run still leaves what was moved so far.
	saved := false
	save := func(cause error) error {
		if run == "" || saved || len(rep.Lines) == 0 {
			return nil
		}
		saved = true
		out := *rep
		if cause != nil {
			out.Failed = cause.Error()
		}
		b, _ := json.Marshal(out)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO ext_kv_migrations(run,at,report) VALUES(?,?,?)`, run, time.Now().UTC().Format(time.RFC3339), string(b)); err != nil {
			return fmt.Errorf("saving the migration report: %w", err)
		}
		rep.Run = run
		return nil
	}
	fail := func(err error) (*MigrationReport, error) {
		_ = save(err)
		return nil, err
	}
	for _, m := range managedKeys {
		type row struct{ tenant, owner, key, value string }
		rows, err := s.db.QueryContext(ctx, `SELECT tenant, owner, key, value FROM ext_kv WHERE ext=? AND owner<>? AND substr(key,1,?)=? ORDER BY tenant, owner, key`, m.Ext, managedOwner, len(m.Prefix), m.Prefix)
		if err != nil {
			return fail(err)
		}
		var legacy []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.tenant, &r.owner, &r.key, &r.value); err != nil {
				rows.Close()
				return fail(err)
			}
			legacy = append(legacy, r)
		}
		rows.Close()
		if !dryRun && len(legacy) > 0 { // snapshot the rows of every managed key of the run before the first of them moves (R51-02)
			if run == "" {
				run = time.Now().UTC().Format("20060102T150405.000000000Z")
			}
			if _, err := s.db.ExecContext(ctx, `INSERT INTO ext_kv_snapshot(run,tenant,ext,owner,key,value,updated_at,shared)
				SELECT ?,tenant,ext,owner,key,value,updated_at,shared FROM ext_kv WHERE ext<>'' AND owner<>? AND ext=? AND substr(key,1,?)=?`, run, managedOwner, m.Ext, len(m.Prefix), m.Prefix); err != nil {
				return fail(fmt.Errorf("snapshot before the move: %w", err))
			}
		}
		planned := map[string]bool{} // keys this dry run has already given out
		for _, r := range legacy {
			var owner, from string
			var grants []authz.GrantSpec
			switch {
			case strings.HasPrefix(r.owner, "u:") && len(r.owner) > 2:
				owner, from = r.owner[2:], "user:"+r.owner[2:]+"/"+r.key
			case r.owner == "t:":
				from = "tenant/" + r.key
				grants = []authz.GrantSpec{{Kind: authz.KindEveryone, Level: authz.Read}}
			default:
				continue // an owner marker we do not know: leave it alone
			}
			newKey, renamed := r.key, false
			for n := 0; ; n++ {
				if n > 0 {
					newKey, renamed = fmt.Sprintf("%s-m%d", r.key, n), true
				}
				if !authz.ValidID(newKey) || planned[r.tenant+"|"+newKey] {
					continue
				}
				ref := authz.Ref{Tenant: r.tenant, Type: m.Type, ID: newKey}
				exOwner, ex, err := s.acl.Exists(ctx, ref)
				if err != nil {
					return fail(err)
				}
				if ex && exOwner != owner { // someone else's
					continue
				}
				break // free, or already adopted for this very owner by an interrupted run
			}
			planned[r.tenant+"|"+newKey] = true
			line := MigrationLine{Tenant: r.tenant, From: from, To: newKey, Owner: owner, Renamed: renamed, Grants: []string{}}
			for _, g := range grants {
				line.Grants = append(line.Grants, string(g.Kind)+":"+g.Level)
			}
			rep.Lines = append(rep.Lines, line)
			if dryRun {
				continue
			}
			if renamed { // a different key than the document had: loud, not silent (R50-03)
				s.auditMigration(ctx, r.tenant, "extstorage.migrate_rename", m.Type+"/"+newKey, map[string]any{"from": from, "to": newKey})
			}
			ref := authz.Ref{Tenant: r.tenant, Type: m.Type, ID: newKey}
			if _, _, err := s.acl.Adopt(ctx, ref, authz.AdoptOpts{Owner: owner, Grants: grants, Source: "migration"}); err != nil {
				return fail(err)
			}
			val := r.value
			if renamed {
				val = rewriteID(val, strings.TrimPrefix(r.key, m.Prefix), strings.TrimPrefix(newKey, m.Prefix))
			}
			if _, err := s.db.ExecContext(ctx, `UPDATE ext_kv SET owner=?, key=?, value=? WHERE tenant=? AND ext=? AND owner=? AND key=?`,
				managedOwner, newKey, val, r.tenant, m.Ext, r.owner, r.key); err != nil {
				return fail(err)
			}
		}
	}
	if err := save(nil); err != nil {
		return nil, err
	}
	return rep, nil
}

func (s *Service) auditMigration(ctx context.Context, tn, action, target string, detail map[string]any) {
	if s.audit == nil {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{Action: action, Target: target, Outcome: "ok", Tenant: tn, Actor: "system:migration", Detail: detail})
}

// MigrationDone reports whether a run of the move was recorded or the start check found nothing to move (see MigrateManagedOnce).
func (s *Service) migrationDone(ctx context.Context) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ext_kv_migrations WHERE run='done'`).Scan(&n)
	return n > 0
}

// MigrateManagedOnce is what a server start calls: the move runs once. After it ran (or found nothing) a marker is stored and later
// starts do not scan the table again. The explicit command (`nebula access migrate`) still runs MigrateManaged at any time.
func (s *Service) MigrateManagedOnce(ctx context.Context) (*MigrationReport, error) {
	if s.acl == nil {
		return nil, errNoAccess
	}
	if s.migrationDone(ctx) {
		return &MigrationReport{Lines: []MigrationLine{}}, nil
	}
	rep, err := s.MigrateManaged(ctx, false)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO ext_kv_migrations(run,at,report) VALUES('done',?,?)`, time.Now().UTC().Format(time.RFC3339), `{}`); err != nil {
		return nil, err
	}
	return rep, nil
}

func rewriteID(val, oldID, newID string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(val), &m) != nil {
		return val
	}
	var cur string
	if json.Unmarshal(m["id"], &cur) != nil || (oldID != "" && cur != oldID) || cur == newID {
		return val
	}
	m["id"], _ = json.Marshal(newID)
	b, err := json.Marshal(m)
	if err != nil {
		return val
	}
	return string(b)
}
