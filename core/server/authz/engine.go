package authz

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
)

// Auditor records grant changes. The engine refuses to change a grant without one (fail closed).
type Auditor interface {
	Record(ctx context.Context, e audit.Entry) error
}

// Directory checks that a principal named in a grant exists in the tenant and returns its canonical id (a user id, a group name).
type Directory interface {
	ResolvePrincipal(ctx context.Context, tenantID string, kind Kind, name string) (id string, ok bool, err error)
}

// Policy is the tenant policy the engine consults.
type Policy interface {
	// EveryoneWrite reports whether an owner may give the whole workspace edit access to objects of the type (sharing.everyone_write).
	EveryoneWrite(ctx context.Context, tenantID, typ string) bool
}

// PolicyFunc adapts a function.
type PolicyFunc func(ctx context.Context, tenantID, typ string) bool

func (f PolicyFunc) EveryoneWrite(ctx context.Context, t, typ string) bool { return f(ctx, t, typ) }

// Config builds an Engine. Dir "" means in memory.
type Config struct {
	Dir       string
	Types     *Registry
	Audit     Auditor
	Directory Directory
	// Policy nil means everyone-can-edit is forbidden (the safe answer); the server wires the config key.
	Policy Policy
}

// Engine is the authorization engine (uncached).
type Engine struct {
	st    *sqlStore
	types *Registry
	aud   Auditor
	dir   Directory
	pol   Policy

	ignored sync.Map     // R131-03: objects and principals already logged as carrying no owner-only access
	lookups *lookupLimit // R50-05: name lookups of the share dialog, per actor
}

// New opens the store and returns the engine.
func New(c Config) (*Engine, error) {
	if c.Types == nil {
		return nil, errors.New("authz: no type registry")
	}
	st, err := openStore(c.Dir)
	if err != nil {
		return nil, err
	}
	return &Engine{st: st, types: c.Types, aud: c.Audit, dir: c.Directory, pol: c.Policy, lookups: newLookupLimit(60, time.Minute)}, nil
}

var _ io.Closer = (*Engine)(nil)

func (e *Engine) Close() error { return e.st.db.Close() }

// Types is the registry the engine decides with.
func (e *Engine) Types() *Registry { return e.types }

// Epoch is the per tenant counter that every policy change increments. Today only tests read it; the cache keys on it later.
func (e *Engine) Epoch(ctx context.Context, tenantID string) (int64, error) {
	return e.st.epoch(ctx, tenantID)
}

// BumpEpoch increments the tenant's policy epoch. The identity module calls it after it changed groups, memberships, roles or bindings
// (they live in its database; the engine's cache keys on the epoch, docs/AUTHORIZATION.md section 7).
func (e *Engine) BumpEpoch(ctx context.Context, tenantID string) error {
	if tenantID == "" {
		return ErrBadGrant
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := bumpEpoch(ctx, tx, tenantID); err != nil {
		return err
	}
	return tx.Commit()
}

// EveryoneWriteAllowed reports the tenant policy for giving everyone edit access to objects of a type: false when the type does not
// allow it at all.
func (e *Engine) EveryoneWriteAllowed(ctx context.Context, tenantID, typ string) bool {
	td, ok := e.types.Get(typ)
	return ok && td.Sharing.Everyone == "write" && e.everyoneWriteOK(ctx, tenantID, typ)
}

func (e *Engine) everyoneWriteOK(ctx context.Context, tenantID, typ string) bool {
	return e.pol != nil && e.pol.EveryoneWrite(ctx, tenantID, typ)
}

// capEveryone limits what an everyone grant contributes: never more than the type's sharing ceiling and never edit when policy forbids it.
func (e *Engine) capEveryone(ctx context.Context, td TypeDef, tenantID string, acts []string) []string {
	switch td.Sharing.Everyone {
	case "none":
		return nil
	case "read":
		return filterActs(acts, Visible, Read)
	}
	if !e.everyoneWriteOK(ctx, tenantID, td.Name) {
		return filterActs(acts, Visible, Read)
	}
	return filterActs(acts, Visible, Read, Write) // everyone never gets delete, share or admin
}

func filterActs(acts []string, keep ...string) []string {
	var out []string
	for _, a := range acts {
		if slices.Contains(keep, a) {
			out = append(out, a)
		}
	}
	return out
}

func rolePermActions(td TypeDef, p Principal, owner string, typeLevel bool) []string {
	var out []string
	for _, rp := range td.RolePerms {
		if !p.HasScope(rp.Scope) {
			continue
		}
		switch {
		case typeLevel:
		case rp.Applies == AppliesUnowned:
			if owner != "" {
				continue
			}
		case rp.Applies == AppliesOwn:
			if owner != p.ID {
				continue
			}
		}
		for _, a := range rp.Actions {
			if a == "*" {
				out = append(out, objectActions...)
			} else {
				out = append(out, a)
			}
		}
	}
	return out
}

// held computes what the principal may do on one object: the union of role permissions, ownership and grants.
func (e *Engine) held(ctx context.Context, td TypeDef, ref Ref, p Principal, owner string, grants []grantRow) (acts []string, via []string) {
	if r := rolePermActions(td, p, owner, false); len(r) > 0 {
		acts, via = append(acts, r...), append(via, "role")
	}
	if owner != "" && owner == p.ID {
		acts, via = append(acts, actionsOf(td)...), append(via, "owner")
	}
	for _, g := range grants {
		la := levelActions[g.Level]
		if len(td.OwnerOnly) > 0 && !carriesOwnerOnly(owner, g) { // an owner-only action counts only when the owner (or the system) gave it, to a person or a real group
			la = without(la, td.OwnerOnly)
			if hasOwnerOnly(td, g.Level) {
				e.noteIgnored(ref, owner, g)
			}
		}
		switch {
		case g.Kind == KindUser && g.ID == p.ID:
			acts, via = append(acts, la...), append(via, "grant:user")
		case g.Kind == KindGroup && slices.Contains(p.Groups, g.ID):
			acts, via = append(acts, la...), append(via, "grant:group:"+g.ID)
		case g.Kind == KindEveryone && p.Kind == KindUser:
			if c := e.capEveryone(ctx, td, p.Tenant, la); len(c) > 0 {
				acts, via = append(acts, c...), append(via, "grant:everyone")
			}
		}
	}
	return union(acts), via
}

// sourcesOf lists, in the labels of held, only the sources that carry the action.
func (e *Engine) sourcesOf(ctx context.Context, td TypeDef, p Principal, owner string, grants []grantRow, action string) (via []string) {
	if hasAction(rolePermActions(td, p, owner, false), action) {
		via = append(via, "role")
	}
	if owner != "" && owner == p.ID {
		via = append(via, "owner")
	}
	for _, g := range grants {
		la := levelActions[g.Level]
		if !carriesOwnerOnly(owner, g) {
			la = without(la, td.OwnerOnly)
		}
		if !slices.Contains(la, action) {
			continue
		}
		switch {
		case g.Kind == KindUser && g.ID == p.ID:
			via = append(via, "grant:user")
		case g.Kind == KindGroup && slices.Contains(p.Groups, g.ID):
			via = append(via, "grant:group:"+g.ID)
		}
	}
	return via
}

// lentByOwner reports whether a grant was made by the object's owner or by the system (adoption). Only such grants carry an owner-only action.
func lentByOwner(owner string, g grantRow) bool {
	return owner != "" && g.GrantedBy == owner || strings.HasPrefix(g.GrantedBy, "system:")
}

// lendableGroup reports whether a group id may carry an owner-only action: a group of Nebula ("local:") or of the identity provider ("idp:"), whose
// members are set by the owner's own additions (gated) or by the provider. Any other group id is a role name (kept for grants made before local groups
// existed), and a role can be bound to a person by an administrator, so it never carries one (R131-01).
func lendableGroup(id string) bool {
	return strings.HasPrefix(id, "local:") || strings.HasPrefix(id, "idp:")
}

// carriesOwnerOnly reports whether a grant may carry the owner-only actions of its level: the owner (or the system) made it, and a group principal is
// a real group, not a role name.
func carriesOwnerOnly(owner string, g grantRow) bool {
	return lentByOwner(owner, g) && (g.Kind != KindGroup || lendableGroup(g.ID))
}

// noteIgnored logs, once per object and principal for the life of the process, that a grant stopped carrying an owner-only action, so an owner whose
// colleague lost use can see why (R131-03). The log holds ids only.
func (e *Engine) noteIgnored(ref Ref, owner string, g grantRow) {
	key := ref.String() + "|" + string(g.Kind) + "|" + g.ID
	if _, seen := e.ignored.LoadOrStore(key, struct{}{}); seen {
		return
	}
	why := "granted by someone other than the owner"
	if lentByOwner(owner, g) {
		why = "the principal is a role name, not a group"
	}
	slog.Warn("authz: a grant does not carry the owner-only access it names", "object", ref.String(), "principal", string(g.Kind)+":"+g.ID, "level", g.Level, "grantedBy", g.GrantedBy, "why", why)
}

func without(actions, drop []string) []string {
	out := make([]string, 0, len(actions))
	for _, a := range actions {
		if !slices.Contains(drop, a) {
			out = append(out, a)
		}
	}
	return out
}

// hasOwnerOnly reports whether a level carries an owner-only action of the type.
func hasOwnerOnly(td TypeDef, level string) bool {
	for _, a := range levelActions[level] {
		if slices.Contains(td.OwnerOnly, a) {
			return true
		}
	}
	return false
}

func deny(hidden bool, reason string, err error) Decision {
	return Decision{Hidden: hidden, Reason: reason, Err: err}
}

// Can decides whether p may do action on ref. For the type level actions (Create, CreateShared) ref.ID is ignored. Every
// failure to decide is a denial with Err set.
func (e *Engine) Can(ctx context.Context, p Principal, action string, ref Ref) (d Decision) {
	defer func() {
		if r := recover(); r != nil {
			d = deny(true, "error", fmt.Errorf("authz: panic: %v", r))
		}
	}()
	if !p.valid() || ref.Tenant != p.Tenant {
		return deny(true, "tenant", nil)
	}
	td, ok := e.types.Get(ref.Type)
	if !ok {
		return deny(true, "no_such_type", nil)
	}
	if !IsTypeAction(action) && !typeHas(td, action) {
		return deny(true, "no_such_action", nil)
	}
	if !p.ceilingOK(td, action) { // the credential ceiling: answered the same whether or not the object exists
		return deny(false, "ceiling", nil)
	}
	if IsTypeAction(action) {
		if hasAction(rolePermActions(td, p, "", true), action) {
			return Decision{Allow: true, Reason: "role", Via: []string{"role"}}
		}
		return deny(false, "no_role", nil)
	}
	if !ValidID(ref.ID) {
		return deny(true, "bad_id", nil)
	}
	res, err := e.st.getResource(ctx, ref)
	if err != nil {
		return deny(true, "error", err)
	}
	if res == nil {
		return deny(true, "not_found", nil)
	}
	gs, err := e.st.grants(ctx, e.st.db, ref)
	if err != nil {
		return deny(true, "error", err)
	}
	acts, via := e.held(ctx, td, res.Ref, p, res.Owner, gs)
	if hasAction(acts, action) {
		if slices.Contains(td.OwnerOnly, action) { // say what carried this action, not what carried the object's other actions (the audit marks use through a group)
			if only := e.sourcesOf(ctx, td, p, res.Owner, gs, action); len(only) > 0 {
				via = only
			}
		}
		return Decision{Allow: true, Reason: via[0], Via: via}
	}
	return deny(!hasAction(acts, Visible), "no_grant", nil)
}

// Item is one object a Filter returns.
type Item struct {
	ID    string
	Owner string   // "" for a workspace object
	Can   []string // what the principal may do with it (object actions)
}

// Filter lists the objects of a type the principal may do action on. It never calls Can per row: one read of the objects and
// one read of the grants that could apply to the principal. It must equal "Can for every object" (authztest property).
func (e *Engine) Filter(ctx context.Context, p Principal, action, typ string) (out []Item, err error) {
	defer func() {
		if r := recover(); r != nil {
			out, err = nil, fmt.Errorf("authz: panic: %v", r)
		}
	}()
	if !p.valid() {
		return nil, nil
	}
	td, ok := e.types.Get(typ)
	if !ok || IsTypeAction(action) || !typeHas(td, action) || !p.ceilingOK(td, action) {
		return nil, nil
	}
	rs, err := e.st.listResources(ctx, p.Tenant, typ)
	if err != nil {
		return nil, err
	}
	gs, err := e.st.grantsByID(ctx, p.Tenant, typ, p.ID, p.Groups)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		acts, _ := e.held(ctx, td, r.Ref, p, r.Owner, gs[r.Ref.ID])
		if hasAction(acts, action) {
			can := acts
			if slices.Contains(acts, Admin) {
				can = actionsOf(td)
			}
			can = slices.DeleteFunc(slices.Clone(can), func(a string) bool { return !typeHas(td, a) }) // R50-08: object actions only
			out = append(out, Item{ID: r.Ref.ID, Owner: r.Owner, Can: slices.Clone(can)})
		}
	}
	return out, nil
}

// Exists reports whether the object has a resource row in the principal's tenant (no permission check: for callers that already
// authorize, such as the storage layer deciding between create and update).
func (e *Engine) Exists(ctx context.Context, ref Ref) (owner string, found bool, err error) {
	r, err := e.st.getResource(ctx, ref)
	if err != nil || r == nil {
		return "", false, err
	}
	return r.Owner, true, nil
}

// CreateOpts describes a new object.
type CreateOpts struct {
	// Workspace makes an object nobody owns (needs CreateShared). Grants given here are written without the share rules because
	// the creator is the authority (an admin provisioning a workspace object), but they obey the same ceilings.
	Workspace bool
	Grants    []GrantSpec
}

var (
	ErrExists = errors.New("authz: resource already exists")
	// ErrNoAudit is returned when the engine has no auditor: grant changes need one.
	ErrNoAudit = errors.New("authz: no auditor configured")
)

// Create registers an object the actor creates: the actor becomes its owner (or nobody, for a workspace object) and the ACL
// starts empty or with opts.Grants. The caller stores the data afterwards and calls Delete if that fails.
func (e *Engine) Create(ctx context.Context, actor Principal, ref Ref, opts CreateOpts) error {
	act := Create
	if opts.Workspace {
		act = CreateShared
	}
	if d := e.Can(ctx, actor, act, Ref{Tenant: ref.Tenant, Type: ref.Type}); !d.Allow {
		return denialError(d)
	}
	if !ValidID(ref.ID) {
		return fmt.Errorf("%w: bad id", ErrDenied)
	}
	td, _ := e.types.Get(ref.Type)
	opts.Grants = slices.Clone(opts.Grants)
	for i, g := range opts.Grants {
		if g.Kind == KindEveryone && len(e.capEveryone(ctx, td, ref.Tenant, levelActions[g.Level])) != len(levelActions[g.Level]) {
			return fmt.Errorf("%w: sharing with everyone is limited to read for this type", ErrDenied)
		}
		if !ValidLevel(g.Level) || levelMissingAction(td, g.Level) || g.Kind != KindEveryone && g.Kind != KindGroup && g.Kind != KindUser {
			return fmt.Errorf("%w: bad grant", ErrDenied)
		}
		if opts.Workspace && levelHasTypeSpecific(g.Level) { // an object nobody owns has nobody who holds execute or use to hand on
			return fmt.Errorf("%w: execute and use cannot be granted on a workspace object", ErrDenied)
		}
		if g.Kind != KindEveryone { // R50-10: a named person or group must exist in the tenant, like in Grant
			if e.dir == nil {
				return ErrUnknownPrincipal
			}
			id, ok, err := e.dir.ResolvePrincipal(ctx, ref.Tenant, g.Kind, g.ID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrUnknownPrincipal
			}
			opts.Grants[i].ID = id
		}
	}
	owner := actor.ID
	if opts.Workspace {
		owner = ""
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO authz_resources(tenant,type,id,owner,created_at) VALUES(?,?,?,?,?)`, ref.Tenant, ref.Type, ref.ID, owner, now()); err != nil {
		if ex, _, _ := e.existsTx(ctx, tx, ref); ex {
			return ErrExists
		}
		return err
	}
	for _, g := range opts.Grants {
		if err := putGrantTx(ctx, tx, ref, g, actor.ID); err != nil {
			return err
		}
	}
	if err := bumpEpoch(ctx, tx, ref.Tenant); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Engine) existsTx(ctx context.Context, tx *sql.Tx, ref Ref) (bool, string, error) {
	var o string
	err := tx.QueryRowContext(ctx, `SELECT owner FROM authz_resources WHERE tenant=? AND type=? AND id=?`, ref.Tenant, ref.Type, ref.ID).Scan(&o)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	return err == nil, o, err
}

func putGrantTx(ctx context.Context, tx *sql.Tx, ref Ref, g GrantSpec, by string) error {
	pid := g.ID
	if g.Kind == KindEveryone {
		pid = EveryoneID
	}
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO authz_grants(tenant,type,id,pkind,pid,level,granted_by,granted_at) VALUES(?,?,?,?,?,?,?,?)`,
		ref.Tenant, ref.Type, ref.ID, string(g.Kind), pid, g.Level, by, now())
	return err
}

// Delete removes the object's resource row and its grants. The actor needs delete on it. The caller deletes the data.
func (e *Engine) Delete(ctx context.Context, actor Principal, ref Ref) error {
	if d := e.Can(ctx, actor, Delete, ref); !d.Allow {
		return denialError(d)
	}
	return e.remove(ctx, ref)
}

func (e *Engine) remove(ctx context.Context, ref Ref) error {
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM authz_grants WHERE tenant=? AND type=? AND id=?`, ref.Tenant, ref.Type, ref.ID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM authz_resources WHERE tenant=? AND type=? AND id=?`, ref.Tenant, ref.Type, ref.ID); err != nil {
		return err
	}
	if err := bumpEpoch(ctx, tx, ref.Tenant); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeType deletes every object of a type in a tenant with its grants (the extension that owned the data was uninstalled).
func (e *Engine) PurgeType(ctx context.Context, tenantID, typ string) error {
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM authz_grants WHERE tenant=? AND type=?`, `DELETE FROM authz_resources WHERE tenant=? AND type=?`} {
		if _, err := tx.ExecContext(ctx, q, tenantID, typ); err != nil {
			return err
		}
	}
	if err := bumpEpoch(ctx, tx, tenantID); err != nil {
		return err
	}
	return tx.Commit()
}

// Remove drops the resource row of an object whose data write failed, without a permission check (the creator just made it).
func (e *Engine) Remove(ctx context.Context, ref Ref) error { return e.remove(ctx, ref) }

// DenialError is returned for a denied decision. Hidden means answer as not found.
type DenialError struct {
	Hidden bool
	Reason string
	Err    error // the cause when the decision could not be made
}

func (d *DenialError) Error() string {
	if d.Err != nil {
		return "authz: could not decide: " + d.Err.Error()
	}
	return "authz: denied (" + d.Reason + ")"
}
func (d *DenialError) Unwrap() error {
	if d.Err != nil {
		return d.Err
	}
	return ErrDenied
}

func denialError(d Decision) error {
	return &DenialError{Hidden: d.Hidden, Reason: d.Reason, Err: d.Err}
}
