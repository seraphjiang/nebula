package extkv

import (
	"context"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
)

// R51-01: ext_kv_snapshot keeps user dashboard content, so it follows the same erasure rules as the data itself: an extension purge,
// a removed user and a deleted tenant take their snapshot rows with them, and the rows expire after a retention window.

// KeySnapshotRetention is how long the rows copied before a move to the access model are kept.
const KeySnapshotRetention = "extensions.migration_snapshot_retention"

// snapshotRunLayout is the format of a run id (managed.go); ids sort by time, so "older than" is a string comparison.
const snapshotRunLayout = "20060102T150405.000000000Z"

// PurgeSnapshots deletes the snapshot rows of every run started before the cutoff, and the saved reports of those runs
// (reports name keys and owners). A zero cutoff deletes every run. The "done" marker is never removed. It returns the number of snapshot rows deleted.
func (s *Service) PurgeSnapshots(ctx context.Context, before time.Time) (int64, error) {
	cut := "~" // sorts after every run id
	if !before.IsZero() {
		cut = before.UTC().Format(snapshotRunLayout)
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_snapshot WHERE run < ?`, cut)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_migrations WHERE run <> 'done' AND run < ?`, cut); err != nil {
		return n, err
	}
	return n, nil
}

// ExpireSnapshots applies the retention window: runs older than it are deleted. A retention of zero or less keeps them until PurgeSnapshots.
func (s *Service) ExpireSnapshots(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		return 0, nil
	}
	return s.PurgeSnapshots(ctx, time.Now().Add(-retention))
}

// EraseUser is the erasure hook of a removed person (S-029, R143-02). It deletes everything the person stored in the extension storage under their
// own name (every extension's `user` scope: saved queries, personal settings, personal dashboards of the earlier model), the snapshot rows and the
// aliases that belong to them, and settles the managed documents they own: a document nobody else can reach is deleted, one that is shared with
// anyone is handed to the successor (tenant.SuccessorFrom, the administrator who removed the person), so a dashboard others use never keeps a
// dangling owner. Every other object the person owns in the access engine is handed to the successor as well, except an owner-only one (a
// service identity), which is deleted from the engine because nobody inherits the right to lend it. Without a successor it refuses.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND owner=?`, tenantID, "u:"+userID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_snapshot WHERE tenant=? AND owner=?`, tenantID, "u:"+userID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=? AND owner=?`, tenantID, userID); err != nil {
		return err
	}
	if s.acl == nil {
		return nil
	}
	succ := tenant.SuccessorFrom(ctx)
	if succ == "" || succ == userID {
		return apierr.Validation("no successor for the content the person owned", "Remove people through DELETE /v1/auth/users/{id}.")
	}
	owned, err := s.acl.OwnedBy(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	drop := map[authz.Ref]bool{}
	for _, o := range owned {
		ext, ok := managedExt(o.Ref)
		if !ok || o.Shared || o.OwnerOnly {
			continue
		}
		// a private managed document (a dashboard, or a typed object of any extension, R178-07) nobody else can reach is deleted with its data
		drop[o.Ref] = true
		if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv WHERE tenant=? AND ext=? AND owner=? AND key=?`, tenantID, ext, managedOwner, o.Ref.ID); err != nil {
			return err
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=? AND ext=? AND internal=?`, tenantID, ext, o.Ref.ID); err != nil {
			return err
		}
	}
	_, _, err = s.acl.ReleaseOwned(ctx, tenantID, userID, succ, func(o authz.Owned) bool { return drop[o.Ref] })
	return err
}

// CountUser says what EraseUser would do for the person, as numbers (R150-01): the rows of their personal storage, the managed objects that are
// erased because nobody else can reach them, the shared ones handed to the successor and the other objects handed over. It changes nothing.
func (s *Service) CountUser(ctx context.Context, tenantID, userID string) (map[string]int, error) {
	out := map[string]int{}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ext_kv WHERE tenant=? AND owner=?`, tenantID, "u:"+userID).Scan(&n); err != nil {
		return nil, err
	}
	out["personalStorage"] = n
	if s.acl == nil {
		return out, nil
	}
	owned, err := s.acl.OwnedBy(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	for _, o := range owned {
		if o.OwnerOnly {
			continue // deleted from the engine; its data is counted by the module that owns it (service identities)
		}
		_, managed := managedExt(o.Ref)
		switch {
		case managed && !o.Shared && o.Ref.Type == ObjectType:
			out["privateObjects"]++
		case managed && !o.Shared:
			out["privateDashboards"]++
		case managed:
			out["sharedDashboardsHandedOver"]++
		default:
			out["otherObjectsHandedOver"]++
		}
	}
	return out, nil
}

// PurgeTenant deletes the snapshot rows of a tenant (called when a tenant is deleted).
func (s *Service) PurgeTenant(ctx context.Context, tenantID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_snapshot WHERE tenant=?`, tenantID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=?`, tenantID)
	return err
}

// SeedSnapshotForTest inserts one snapshot row of the given run id (for tests of the command line).
func (s *Service) SeedSnapshotForTest(run string) error {
	_, err := s.db.Exec(`INSERT INTO ext_kv_snapshot(run,tenant,ext,owner,key,value,updated_at,shared) VALUES(?,'A','x','u:a','k','{}','x',0)`, run)
	return err
}

// managedExt names the extension whose storage holds the data of a managed resource: the table entry of a first party type, or, for a typed object
// (ObjectType), the extension that the key's kind id starts with ("<extension id>.<name>:<id>", G10.1). ok is false for any other resource.
func managedExt(ref authz.Ref) (string, bool) {
	for _, m := range managedKeys {
		if ref.Type == m.Type {
			return m.Ext, true
		}
	}
	if ref.Type != ObjectType {
		return "", false
	}
	i := strings.IndexByte(ref.ID, ':')
	if i <= 0 {
		return "", false
	}
	j := strings.LastIndexByte(ref.ID[:i], '.')
	if j <= 0 {
		return "", false
	}
	return ref.ID[:j], true
}
