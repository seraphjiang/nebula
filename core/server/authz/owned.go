package authz

import (
	"context"

	"nebula.dev/nebula/core/server/audit"
)

// Owned is one object a person owns, with whether anyone else can reach it.
type Owned struct {
	Ref    Ref
	Shared bool // a grant to someone other than the owner exists (a person, a group or everyone)
	// OwnerOnly is true for a type whose access only the owner may lend (a service identity): its ownership is never handed to another person.
	OwnerOnly bool
}

// OwnedBy lists the objects of a tenant a person owns (R143-02: removing a person decides for each one whether it is erased or handed over).
func (e *Engine) OwnedBy(ctx context.Context, tenantID, userID string) ([]Owned, error) {
	if tenantID == "" || userID == "" {
		return nil, ErrBadGrant
	}
	rows, err := e.st.db.QueryContext(ctx, `SELECT r.type, r.id, EXISTS(SELECT 1 FROM authz_grants g WHERE g.tenant=r.tenant AND g.type=r.type AND g.id=r.id AND NOT (g.pkind='user' AND g.pid=r.owner)) FROM authz_resources r WHERE r.tenant=? AND r.owner=? ORDER BY r.type, r.id`, tenantID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Owned
	for rows.Next() {
		o := Owned{Ref: Ref{Tenant: tenantID}}
		var sh int
		if err := rows.Scan(&o.Ref.Type, &o.Ref.ID, &sh); err != nil {
			return nil, err
		}
		o.Shared = sh != 0
		if td, ok := e.types.Get(o.Ref.Type); ok {
			o.OwnerOnly = len(td.OwnerOnly) > 0
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// ReleaseOwned ends the ownership of a removed person. Every object of theirs in erase is deleted with its grants (the caller deleted the data
// first); every other object that is not OwnerOnly is handed to successor; an OwnerOnly object is deleted with its grants too, because lending
// its use is the owner's alone and nobody may inherit that (its data is already disabled by the caller). One audit row carries the counts, never
// a name.
func (e *Engine) ReleaseOwned(ctx context.Context, tenantID, userID, successor string, erase func(Owned) bool) (erased, handed int, err error) {
	if e.aud == nil {
		return 0, 0, ErrNoAudit
	}
	if successor == "" || successor == userID {
		return 0, 0, ErrBadGrant
	}
	owned, err := e.OwnedBy(ctx, tenantID, userID)
	if err != nil || len(owned) == 0 {
		return 0, 0, err
	}
	tx, err := e.st.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	for _, o := range owned {
		if o.OwnerOnly || erase != nil && erase(o) {
			for _, q := range []string{`DELETE FROM authz_grants WHERE tenant=? AND type=? AND id=?`, `DELETE FROM authz_resources WHERE tenant=? AND type=? AND id=?`} {
				if _, err := tx.ExecContext(ctx, q, tenantID, o.Ref.Type, o.Ref.ID); err != nil {
					return 0, 0, err
				}
			}
			erased++
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE authz_resources SET owner=? WHERE tenant=? AND type=? AND id=?`, successor, tenantID, o.Ref.Type, o.Ref.ID); err != nil {
			return 0, 0, err
		}
		// a grant the old owner made keeps what it gave; an owner-only action rides on the owner, so a grant is re-attributed to the new owner
		if _, err := tx.ExecContext(ctx, `UPDATE authz_grants SET granted_by=? WHERE tenant=? AND type=? AND id=? AND granted_by=?`, successor, tenantID, o.Ref.Type, o.Ref.ID, userID); err != nil {
			return 0, 0, err
		}
		handed++
	}
	if err := bumpEpoch(ctx, tx, tenantID); err != nil {
		return 0, 0, err
	}
	if err := e.aud.Record(ctx, audit.Entry{Action: "access.owner_removed", Target: "user/" + userID, Outcome: "ok", Tenant: tenantID, Actor: "system:directory",
		Detail: map[string]any{"erased": erased, "handedOver": handed, "successor": successor}}); err != nil {
		return 0, 0, err
	}
	return erased, handed, tx.Commit()
}
