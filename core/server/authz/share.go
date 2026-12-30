package authz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"nebula.dev/nebula/core/server/audit"
)

// GrantSpec is one ACL entry. For KindEveryone ID is ignored; for users and groups it is what the actor typed (a name) when
// passed to Grant, and the canonical id in storage.
type GrantSpec struct {
	Kind  Kind   `json:"kind"`
	ID    string `json:"id,omitempty"`
	Level string `json:"level"`
}

// Sharing errors (all denials; the HTTP layer gives each a stable code and a human hint).
var (
	ErrUnknownPrincipal = errors.New("authz: no such person or group")
	ErrAboveOwnLevel    = errors.New("authz: a grant cannot exceed the access the granter holds")
	ErrEveryoneLimit    = errors.New("authz: sharing with everyone is limited for this type")
	ErrEveryoneWrite    = errors.New("authz: your administrator does not allow everyone to edit")
	ErrBadGrant         = errors.New("authz: not a valid grant")
	ErrOwnerOnly        = errors.New("authz: only the owner can lend or take back this access")
	ErrOwnerOnlyRole    = errors.New("authz: this access cannot be lent to a role name")
	ErrLookupLimit      = errors.New("authz: too many people lookups")
)

func (e *Engine) auditChange(ctx context.Context, actor Principal, action string, ref Ref, outcome string, detail map[string]any) error {
	if e.aud == nil {
		return ErrNoAudit
	}
	return e.aud.Record(ctx, audit.Entry{Action: action, Target: ref.String(), Outcome: outcome, Detail: detail, Tenant: actor.Tenant, Actor: actor.ID})
}

// AuditDenied records a refused sharing call that never reached the engine (for example a token where a session is required).
func (e *Engine) AuditDenied(ctx context.Context, actor Principal, action string, ref Ref, reason string) {
	_ = e.auditChange(ctx, actor, action, ref, "denied", map[string]any{"reason": reason})
}

// loadHeld returns the actor's held actions on the object after requiring `need`.
func (e *Engine) loadHeld(ctx context.Context, actor Principal, need string, ref Ref) (TypeDef, *resource, []grantRow, []string, error) {
	if d := e.Can(ctx, actor, need, ref); !d.Allow {
		return TypeDef{}, nil, nil, nil, denialError(d)
	}
	td, _ := e.types.Get(ref.Type)
	res, err := e.st.getResource(ctx, ref)
	if err != nil || res == nil {
		return td, nil, nil, nil, firstErr(err, ErrNotFound)
	}
	gs, err := e.st.grants(ctx, e.st.db, ref)
	if err != nil {
		return td, nil, nil, nil, err
	}
	acts, _ := e.held(ctx, td, ref, actor, res.Owner, gs)
	return td, res, gs, acts, nil
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// subset reports whether every action of level is in held (admin holds all).
func subset(level string, held []string) bool {
	for _, a := range levelActions[level] {
		if !hasAction(held, a) {
			return false
		}
	}
	return true
}

// Grant sets the access of one principal on an object (replacing what that principal had). The actor needs `share`, may not give
// more than they hold, and may only name people and groups that exist in the tenant. Everyone is capped by the type and by the
// tenant policy for edit. The audit row is written (to the audit database, a separate file) before the grant transaction commits: no change without an audit row; if the commit then fails there is an audit row for a change that did not happen (R50-07).
func (e *Engine) Grant(ctx context.Context, actor Principal, ref Ref, g GrantSpec) (GrantSpec, error) {
	return e.grant(ctx, actor, ref, g, false)
}

// CheckGrant runs every rule of Grant without writing (a dry run): it returns the grant as it would be stored.
func (e *Engine) CheckGrant(ctx context.Context, actor Principal, ref Ref, g GrantSpec) (GrantSpec, error) {
	return e.grant(ctx, actor, ref, g, true)
}

func (e *Engine) grant(ctx context.Context, actor Principal, ref Ref, g GrantSpec, dry bool) (GrantSpec, error) {
	td, res, gs, held, err := e.loadHeld(ctx, actor, Share, ref)
	if err != nil {
		if !dry {
			_ = e.auditChange(ctx, actor, "access.grant", ref, "denied", map[string]any{"kind": g.Kind, "level": g.Level})
		}
		return g, err
	}
	deny := func(err error) (GrantSpec, error) {
		if dry {
			return g, err
		}
		_ = e.auditChange(ctx, actor, "access.grant", ref, "denied", map[string]any{"kind": g.Kind, "level": g.Level, "reason": err.Error()})
		return g, err
	}
	if !ValidLevel(g.Level) || levelMissingAction(td, g.Level) {
		return g, fmt.Errorf("%w: unknown level", ErrBadGrant)
	}
	if !subset(g.Level, held) {
		return deny(ErrAboveOwnLevel)
	}
	if hasOwnerOnly(td, g.Level) && (res.Owner == "" || res.Owner != actor.ID) { // lending on is the owner's alone (X25.p27a)
		return deny(ErrOwnerOnly)
	}
	switch g.Kind {
	case KindEveryone:
		g.ID = EveryoneID
		if !slices.Contains([]string{Visible, Read, Write}, g.Level) {
			return deny(fmt.Errorf("%w: everyone may be given view or edit only", ErrEveryoneLimit))
		}
		if td.Sharing.Everyone == "none" || td.Sharing.Everyone == "read" && g.Level == Write {
			return deny(ErrEveryoneLimit)
		}
		if g.Level == Write && !e.everyoneWriteOK(ctx, ref.Tenant, ref.Type) {
			return deny(ErrEveryoneWrite)
		}
	case KindUser, KindGroup:
		if g.Kind == KindUser && !td.Sharing.Users || g.Kind == KindGroup && !td.Sharing.Groups {
			return deny(ErrEveryoneLimit)
		}
		// R50-05: looking people up by name is bounded per actor, and every lookup (a dry run included) leaves an audit row, so the
		// share dialog cannot be used to enumerate the directory unseen. The refusal for a name that does not resolve is one answer.
		if !e.lookups.allow(ref.Tenant + "|" + actor.ID) {
			_ = e.auditChange(ctx, actor, "access.lookup", ref, "denied", map[string]any{"kind": g.Kind, "reason": "rate_limited", "dryRun": dry})
			return g, ErrLookupLimit
		}
		if e.dir == nil {
			return deny(ErrUnknownPrincipal)
		}
		id, ok, err := e.dir.ResolvePrincipal(ctx, ref.Tenant, g.Kind, g.ID)
		if err != nil {
			return g, err
		}
		if dry {
			out := "ok"
			if !ok {
				out = "unknown"
			}
			_ = e.auditChange(ctx, actor, "access.lookup", ref, out, map[string]any{"kind": g.Kind, "dryRun": true})
		}
		if !ok {
			return deny(ErrUnknownPrincipal)
		}
		g.ID = id
		if g.Kind == KindGroup && hasOwnerOnly(td, g.Level) && !lendableGroup(id) { // a role name: an administrator can bind it to herself (R131-01)
			return deny(ErrOwnerOnlyRole)
		}
		if g.Kind == KindUser && id == res.Owner {
			return deny(fmt.Errorf("%w: the owner already has full access", ErrBadGrant))
		}
	default:
		return g, fmt.Errorf("%w: unsupported principal kind", ErrBadGrant)
	}
	before := levelsOf(gs, g.Kind, g.ID)
	if res.Owner == "" || res.Owner != actor.ID { // replacing a grant takes back what it held: the owner's lent use cannot be wiped by someone else (R131-02)
		for _, l := range before {
			if hasOwnerOnly(td, l) {
				return deny(ErrOwnerOnly)
			}
		}
	}
	if dry {
		return g, nil
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return g, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM authz_grants WHERE tenant=? AND type=? AND id=? AND pkind=? AND pid=?`, ref.Tenant, ref.Type, ref.ID, string(g.Kind), g.ID); err != nil {
		return g, err
	}
	if err := putGrantTx(ctx, tx, ref, g, actor.ID); err != nil {
		return g, err
	}
	if err := bumpEpoch(ctx, tx, ref.Tenant); err != nil {
		return g, err
	}
	if err := e.auditChange(ctx, actor, "access.grant", ref, "ok", map[string]any{"kind": g.Kind, "principal": g.ID, "before": before, "after": []string{g.Level}}); err != nil {
		return g, err // no audit row, no change
	}
	return g, tx.Commit()
}

func levelsOf(gs []grantRow, k Kind, id string) []string {
	out := []string{}
	for _, g := range gs {
		if g.Kind == k && g.ID == id {
			out = append(out, g.Level)
		}
	}
	return out
}

// Revoke removes every grant of one principal. The actor needs `share` and may only remove access that does not exceed what they hold
// (so nobody can strip someone with more access than themselves). id is the stored id: for users and groups the canonical one
// (a user that was deleted still has revocable grants).
// RevokeByName is Revoke for a name typed by a person: a user name is resolved to its id when the directory knows it, otherwise
// the text is used as the stored id (so the grants of a deleted person can still be removed).
func (e *Engine) RevokeByName(ctx context.Context, actor Principal, ref Ref, kind Kind, name string) error {
	if (kind == KindUser || kind == KindGroup) && e.dir != nil {
		if id, ok, err := e.dir.ResolvePrincipal(ctx, ref.Tenant, kind, name); err == nil && ok {
			name = id
		}
	}
	return e.Revoke(ctx, actor, ref, kind, name)
}

func (e *Engine) Revoke(ctx context.Context, actor Principal, ref Ref, kind Kind, id string) error {
	td, res, gs, held, err := e.loadHeld(ctx, actor, Share, ref)
	if err != nil {
		_ = e.auditChange(ctx, actor, "access.revoke", ref, "denied", map[string]any{"kind": kind})
		return err
	}
	if kind == KindEveryone {
		id = EveryoneID
	}
	before := levelsOf(gs, kind, id)
	if len(before) == 0 {
		return nil // idempotent
	}
	for _, l := range before {
		if !subset(l, held) {
			_ = e.auditChange(ctx, actor, "access.revoke", ref, "denied", map[string]any{"kind": kind, "principal": id, "reason": ErrAboveOwnLevel.Error()})
			return ErrAboveOwnLevel
		}
		if hasOwnerOnly(td, l) && (res.Owner == "" || res.Owner != actor.ID) {
			_ = e.auditChange(ctx, actor, "access.revoke", ref, "denied", map[string]any{"kind": kind, "principal": id, "reason": ErrOwnerOnly.Error()})
			return ErrOwnerOnly
		}
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM authz_grants WHERE tenant=? AND type=? AND id=? AND pkind=? AND pid=?`, ref.Tenant, ref.Type, ref.ID, string(kind), id); err != nil {
		return err
	}
	if err := bumpEpoch(ctx, tx, ref.Tenant); err != nil {
		return err
	}
	if err := e.auditChange(ctx, actor, "access.revoke", ref, "ok", map[string]any{"kind": kind, "principal": id, "before": before}); err != nil {
		return err
	}
	return tx.Commit()
}

// Access is what the caller may see about an object's access.
type Access struct {
	Owned     bool       `json:"ownedByMe"`
	Workspace bool       `json:"workspace"`           // nobody owns it
	Mine      []string   `json:"mine"`                // object actions the caller holds
	OwnerOnly []string   `json:"ownerOnly,omitempty"` // of those, the ones only the owner may lend on (the caller was lent them): a page does not offer to hand them on
	Grants    []grantRow `json:"grants,omitempty"`    // only for a caller who may share
}

// Describe returns the caller's own access and, when they may share (or administer) the object, its ACL. Needs `visible`.
func (e *Engine) Describe(ctx context.Context, actor Principal, ref Ref) (*Access, error) {
	td, res, gs, held, err := e.loadHeld(ctx, actor, Visible, ref)
	if err != nil {
		return nil, err
	}
	a := &Access{Owned: res.Owner != "" && res.Owner == actor.ID, Workspace: res.Owner == "", Mine: []string{}}
	for _, x := range actionsOf(td) {
		if hasAction(held, x) {
			a.Mine = append(a.Mine, x)
		}
	}
	if !a.Owned {
		for _, x := range td.OwnerOnly {
			if hasAction(held, x) {
				a.OwnerOnly = append(a.OwnerOnly, x)
			}
		}
	}
	if hasAction(held, Share) {
		a.Grants = gs
	}
	return a, nil
}

// AdoptOpts is used by the data migration: it writes a resource and its grants without a permission check, once, for an owner the
// caller names. Only in-process callers (the migration) can reach it.
type AdoptOpts struct {
	Owner  string
	Grants []GrantSpec
	Source string // audit detail, e.g. "migration"
}

// Adopt creates the resource if it does not exist and reports whether it did. When it exists with another owner the existing
// resource wins and Adopt returns (false, existingOwner) so the migration can pick a different id. Idempotent.
func (e *Engine) Adopt(ctx context.Context, ref Ref, o AdoptOpts) (created bool, existingOwner string, err error) {
	if _, ok := e.types.Get(ref.Type); !ok || !ValidID(ref.ID) || ref.Tenant == "" {
		return false, "", fmt.Errorf("%w: cannot adopt %s", ErrDenied, ref)
	}
	if e.aud == nil {
		return false, "", ErrNoAudit
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()
	if ex, owner, err := e.existsTx(ctx, tx, ref); err != nil {
		return false, "", err
	} else if ex {
		return false, owner, nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO authz_resources(tenant,type,id,owner,created_at) VALUES(?,?,?,?,?)`, ref.Tenant, ref.Type, ref.ID, o.Owner, now()); err != nil {
		return false, "", err
	}
	for _, g := range o.Grants {
		if !ValidLevel(g.Level) {
			return false, "", ErrBadGrant
		}
		if err := putGrantTx(ctx, tx, ref, g, "system:"+o.Source); err != nil {
			return false, "", err
		}
	}
	if err := bumpEpoch(ctx, tx, ref.Tenant); err != nil {
		return false, "", err
	}
	b, _ := json.Marshal(o.Grants)
	if err := e.aud.Record(ctx, audit.Entry{Action: "access.adopt", Target: ref.String(), Outcome: "ok", Tenant: ref.Tenant, Actor: "system:" + o.Source,
		Detail: map[string]any{"owner": o.Owner, "grants": json.RawMessage(b)}}); err != nil {
		return false, "", err
	}
	return true, "", tx.Commit()
}

// RemovePrincipalGrants deletes every grant given to a user or group of the tenant, on every object and type (the person or the group
// was deleted: a grant never survives its principal, docs/SHARING.md rule 5). It writes one audit row with the count.
func (e *Engine) RemovePrincipalGrants(ctx context.Context, tenantID string, kind Kind, id string) error {
	if e.aud == nil {
		return ErrNoAudit
	}
	if tenantID == "" || id == "" || kind != KindUser && kind != KindGroup {
		return ErrBadGrant
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `DELETE FROM authz_grants WHERE tenant=? AND pkind=? AND pid=?`, tenantID, string(kind), id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil
	}
	if err := bumpEpoch(ctx, tx, tenantID); err != nil {
		return err
	}
	if err := e.aud.Record(ctx, audit.Entry{Action: "access.principal_removed", Target: string(kind) + "/" + id, Outcome: "ok", Tenant: tenantID, Actor: "system:directory",
		Detail: map[string]any{"grantsRemoved": n}}); err != nil {
		return err
	}
	return tx.Commit()
}

// CheckGroupMember is the escalation check of adding someone to a group (X25.p27a, R129-02): a group may hold owner-only access (the use of a service
// identity), and whoever is put in it holds that access too, so only the owner of every such object may add a member, exactly as only the owner may
// grant it. It returns the objects the group lends owner-only access of (for the audit row of the addition) and ErrOwnerOnly when the actor owns
// none or not all of them. A group that lends nothing of the kind answers nil.
func (e *Engine) CheckGroupMember(ctx context.Context, tenantID, actorID, groupID string) ([]Ref, error) {
	rows, err := e.st.db.QueryContext(ctx, `SELECT type, id, level FROM authz_grants WHERE tenant=? AND pkind='group' AND pid=?`, tenantID, groupID)
	if err != nil {
		return nil, err
	}
	type held struct {
		ref   Ref
		level string
	}
	var hs []held
	for rows.Next() {
		var h held
		h.ref.Tenant = tenantID
		if err := rows.Scan(&h.ref.Type, &h.ref.ID, &h.level); err != nil {
			rows.Close()
			return nil, err
		}
		hs = append(hs, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var lent []Ref
	for _, h := range hs {
		td, ok := e.types.Get(h.ref.Type)
		if !ok || !hasOwnerOnly(td, h.level) {
			continue
		}
		res, err := e.st.getResource(ctx, h.ref)
		if err != nil {
			return nil, err
		}
		if res == nil {
			continue
		}
		if res.Owner == "" || res.Owner != actorID {
			return nil, ErrOwnerOnly
		}
		lent = append(lent, h.ref)
	}
	return lent, nil
}
