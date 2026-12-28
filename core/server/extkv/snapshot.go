package extkv

import (
	"context"
	"time"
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

// EraseUser deletes the snapshot rows that belong to one person (the erasure hook of a removed user, S-029).
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_snapshot WHERE tenant=? AND owner=?`, tenantID, "u:"+userID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM ext_kv_alias WHERE tenant=? AND owner=?`, tenantID, userID)
	return err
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
