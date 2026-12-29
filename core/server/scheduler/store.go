package scheduler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// One SQLite file per module (store.OpenModuleDB). Every row is keyed by the tenant; no query takes a tenant from request input. The
// one exception is the trigger key table, which is looked up by the globally unique kid: the tenant of a trigger is the tenant of the
// key row (R73-05). The module database has one connection, so a transaction is never held while another query of the goroutine runs.
var migrations = []string{
	`CREATE TABLE sch_jobs (
		tenant TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, state TEXT NOT NULL, owner TEXT NOT NULL,
		version INTEGER NOT NULL, doc TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE INDEX sch_jobs_by_state ON sch_jobs (state)`,
	`CREATE TABLE sch_runs (
		tenant TEXT NOT NULL, id TEXT NOT NULL, job_id TEXT NOT NULL, run_key TEXT NOT NULL, class TEXT NOT NULL,
		source TEXT NOT NULL, started_by TEXT NOT NULL, identity_id TEXT NOT NULL DEFAULT '', state TEXT NOT NULL,
		scheduled_for TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, doc TEXT NOT NULL,
		PRIMARY KEY (tenant, id),
		UNIQUE (tenant, run_key))`,
	`CREATE INDEX sch_runs_by_job ON sch_runs (tenant, job_id, created_at DESC)`,
	`CREATE INDEX sch_runs_man ON sch_runs (tenant, class, started_by, created_at)`,
	`CREATE TABLE sch_trigger_keys (
		kid TEXT PRIMARY KEY, tenant TEXT NOT NULL, provider TEXT NOT NULL, status TEXT NOT NULL,
		created_at TEXT NOT NULL, valid_until TEXT NOT NULL DEFAULT '', revoked_at TEXT NOT NULL DEFAULT '')`,
	`CREATE INDEX sch_trigger_keys_by_tenant ON sch_trigger_keys (tenant, provider)`,
}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "scheduler", migrations)
	if err != nil {
		return nil, err
	}
	return &db{d}, nil
}

func ts(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseTS(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// Errors of the stores.
var (
	ErrNotFound        = errors.New("scheduler: not found")
	ErrVersionConflict = errors.New("scheduler: the job was changed by someone else")
	ErrDuplicateRun    = errors.New("scheduler: a run with that key exists")
)

// ---- jobs ----

func (d *db) insertJob(ctx context.Context, j *Job) error {
	if err := faultAt("db.write"); err != nil {
		return err
	}
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `INSERT INTO sch_jobs (tenant, id, kind, state, owner, version, doc, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		j.Tenant, j.ID, j.Kind, j.State, j.Owner, j.Version, string(b), ts(j.CreatedAt), ts(j.UpdatedAt))
	return err
}

// updateJob replaces the job when the stored version equals expect, and stores j with version expect+1.
func (d *db) updateJob(ctx context.Context, j *Job, expect int64) error {
	if err := faultAt("db.write"); err != nil {
		return err
	}
	j.Version = expect + 1
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	res, err := d.ExecContext(ctx, `UPDATE sch_jobs SET state=?, owner=?, version=?, doc=?, updated_at=? WHERE tenant=? AND id=? AND version=?`,
		j.State, j.Owner, j.Version, string(b), ts(j.UpdatedAt), j.Tenant, j.ID, expect)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrVersionConflict
	}
	return nil
}

func scanJob(tenantID string, doc string) (*Job, error) {
	var j Job
	if err := json.Unmarshal([]byte(doc), &j); err != nil {
		return nil, err
	}
	j.Tenant = tenantID
	return &j, nil
}

func (d *db) getJob(ctx context.Context, tenantID, id string) (*Job, error) {
	var doc string
	err := d.QueryRowContext(ctx, `SELECT doc FROM sch_jobs WHERE tenant=? AND id=?`, tenantID, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return scanJob(tenantID, doc)
}

func (d *db) listJobs(ctx context.Context, tenantID string) ([]*Job, error) {
	rows, err := d.QueryContext(ctx, `SELECT doc FROM sch_jobs WHERE tenant=? ORDER BY created_at, id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		j, err := scanJob(tenantID, doc)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (d *db) countJobs(ctx context.Context, tenantID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sch_jobs WHERE tenant=? AND state<>?`, tenantID, StateDisabled).Scan(&n) // an ended job (EndJob) is terminal and holds no slot (R97-01)
	return n, err
}

// ---- runs ----

func (d *db) insertRun(ctx context.Context, r *Run) error {
	if err := faultAt("db.write"); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `INSERT INTO sch_runs (tenant, id, job_id, run_key, class, source, started_by, identity_id, state, scheduled_for, created_at, doc) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.Tenant, r.ID, r.JobID, r.RunKey, r.Class, r.TriggerSource, r.StartedBy, r.IdentityID, r.State, ts(r.ScheduledFor), ts(r.CreatedAt), string(b))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrDuplicateRun
	}
	return err
}

func (d *db) updateRun(ctx context.Context, r *Run) error {
	if err := faultAt("db.write"); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE sch_runs SET state=?, doc=? WHERE tenant=? AND id=?`, r.State, string(b), r.Tenant, r.ID)
	return err
}

func scanRun(tenantID, doc string) (*Run, error) {
	var r Run
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		return nil, err
	}
	r.Tenant = tenantID
	return &r, nil
}

func (d *db) getRun(ctx context.Context, tenantID, id string) (*Run, error) {
	var doc string
	err := d.QueryRowContext(ctx, `SELECT doc FROM sch_runs WHERE tenant=? AND id=?`, tenantID, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return scanRun(tenantID, doc)
}

func (d *db) getRunByKey(ctx context.Context, tenantID, key string) (*Run, error) {
	var doc string
	err := d.QueryRowContext(ctx, `SELECT doc FROM sch_runs WHERE tenant=? AND run_key=?`, tenantID, key).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return scanRun(tenantID, doc)
}

func (d *db) listRuns(ctx context.Context, tenantID, jobID string, limit int) ([]*Run, error) {
	rows, err := d.QueryContext(ctx, `SELECT doc FROM sch_runs WHERE tenant=? AND job_id=? ORDER BY created_at DESC, id LIMIT ?`, tenantID, jobID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		r, err := scanRun(tenantID, doc)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// countManual counts manual and API runs created since the time: by job, by person or by identity (the field that is not empty).
func (d *db) countManual(ctx context.Context, tenantID, jobID, person, identity string, since time.Time) (int, error) {
	q := `SELECT COUNT(*) FROM sch_runs WHERE tenant=? AND class=? AND created_at>=?`
	args := []any{tenantID, ClassMan, ts(since)}
	if jobID != "" {
		q += ` AND job_id=?`
		args = append(args, jobID)
	}
	if person != "" {
		q += ` AND started_by=?`
		args = append(args, person)
	}
	if identity != "" {
		q += ` AND identity_id=?`
		args = append(args, identity)
	}
	var n int
	err := d.QueryRowContext(ctx, q, args...).Scan(&n)
	return n, err
}

// ---- trigger keys ----

// Key statuses.
const (
	KeyActive  = "active"
	KeyPrev    = "previous" // rotated out: valid until validUntil
	KeyRevoked = "revoked"
)

// TriggerKey is the row of a trigger key. The secret is in the vault, never here.
type TriggerKey struct {
	Kid        string    `json:"kid"`
	Tenant     string    `json:"-"`
	Provider   string    `json:"provider"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"createdAt"`
	ValidUntil time.Time `json:"validUntil,omitempty"`
}

func (d *db) insertKey(ctx context.Context, k *TriggerKey) error {
	_, err := d.ExecContext(ctx, `INSERT INTO sch_trigger_keys (kid, tenant, provider, status, created_at, valid_until) VALUES (?,?,?,?,?,?)`,
		k.Kid, k.Tenant, k.Provider, k.Status, ts(k.CreatedAt), ts(k.ValidUntil))
	return err
}

func (d *db) getKey(ctx context.Context, kid string) (*TriggerKey, error) {
	var k TriggerKey
	var c, v string
	err := d.QueryRowContext(ctx, `SELECT kid, tenant, provider, status, created_at, valid_until FROM sch_trigger_keys WHERE kid=?`, kid).Scan(&k.Kid, &k.Tenant, &k.Provider, &k.Status, &c, &v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	k.CreatedAt, k.ValidUntil = parseTS(c), parseTS(v)
	return &k, nil
}

func (d *db) listKeys(ctx context.Context, tenantID, provider string) ([]*TriggerKey, error) {
	rows, err := d.QueryContext(ctx, `SELECT kid, tenant, provider, status, created_at, valid_until FROM sch_trigger_keys WHERE tenant=? AND provider=? AND status<>? ORDER BY created_at`, tenantID, provider, KeyRevoked)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TriggerKey
	for rows.Next() {
		var k TriggerKey
		var c, v string
		if err := rows.Scan(&k.Kid, &k.Tenant, &k.Provider, &k.Status, &c, &v); err != nil {
			return nil, err
		}
		k.CreatedAt, k.ValidUntil = parseTS(c), parseTS(v)
		out = append(out, &k)
	}
	return out, rows.Err()
}

func (d *db) setKeyStatus(ctx context.Context, kid, status string, validUntil time.Time, now time.Time) error {
	revoked := ""
	if status == KeyRevoked {
		revoked = ts(now)
	}
	_, err := d.ExecContext(ctx, `UPDATE sch_trigger_keys SET status=?, valid_until=?, revoked_at=? WHERE kid=?`, status, ts(validUntil), revoked, kid)
	return err
}

// ---- run policy queries (X35.2c) ----

// runsInStates lists the runs of every tenant in the given states (recovery after a restart and the orphan check of the sweeper).
func (d *db) runsInStates(ctx context.Context, states ...string) ([]*Run, error) {
	q := `SELECT tenant, doc FROM sch_runs WHERE state IN (` + strings.TrimSuffix(strings.Repeat("?,", len(states)), ",") + `) ORDER BY created_at, id`
	args := make([]any, len(states))
	for i, s := range states {
		args[i] = s
	}
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		var tn, doc string
		if err := rows.Scan(&tn, &doc); err != nil {
			return nil, err
		}
		r, err := scanRun(tn, doc)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// allJobs lists the jobs of every tenant that the sweeper looks at.
func (d *db) allJobs(ctx context.Context) ([]*Job, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant, doc FROM sch_jobs WHERE state IN (?,?,?) ORDER BY tenant, id`, StateActive, StatePaused, StatePendingReview)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		var tn, doc string
		if err := rows.Scan(&tn, &doc); err != nil {
			return nil, err
		}
		j, err := scanJob(tn, doc)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// runsPage is a page of the history of one job, newest first. The cursor is "<created_at>|<id>" of the last row of the previous page.
func (d *db) runsPage(ctx context.Context, tenantID, jobID, cursor string, limit int) ([]*Run, string, error) {
	q := `SELECT doc, created_at, id FROM sch_runs WHERE tenant=? AND job_id=?`
	args := []any{tenantID, jobID}
	if cursor != "" {
		parts := strings.SplitN(cursor, "|", 2)
		if len(parts) != 2 {
			return nil, "", ErrNotFound
		}
		q += ` AND (created_at < ? OR (created_at = ? AND id > ?))`
		args = append(args, parts[0], parts[0], parts[1])
	}
	q += ` ORDER BY created_at DESC, id ASC LIMIT ?`
	args = append(args, limit+1)
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []*Run
	var lastC, lastID []string
	for rows.Next() {
		var doc, c, id string
		if err := rows.Scan(&doc, &c, &id); err != nil {
			return nil, "", err
		}
		r, err := scanRun(tenantID, doc)
		if err != nil {
			return nil, "", err
		}
		out = append(out, r)
		lastC, lastID = append(lastC, c), append(lastID, id)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > limit {
		out = out[:limit]
		next = lastC[limit-1] + "|" + lastID[limit-1]
	}
	return out, next, nil
}

// countIdentityRuns counts the runs of an identity since the time that used its budget (every class, not skipped or missed).
func (d *db) countIdentityRuns(ctx context.Context, tenantID, identityID string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM sch_runs WHERE tenant=? AND identity_id=? AND created_at>=? AND state NOT IN (?,?)`,
		tenantID, identityID, ts(since), RunSkipped, RunMissed).Scan(&n)
	return n, err
}

// pruneRuns never deletes a run newer than keepSince (the run key of an occurrence inside the catch-up window must stay, or a second provider's
// envelope for it would start a second run, R81-02). It deletes finished runs older than the cutoff and, per job, finished runs beyond the newest max. Runs that are not finished are
// never deleted. It returns the number of rows removed.
func (d *db) pruneRuns(ctx context.Context, tenantID string, cutoff, keepSince time.Time, max int) (int64, error) {
	fin := `('succeeded','failed','denied','skipped','timed_out','cancelled','missed')`
	res, err := d.ExecContext(ctx, `DELETE FROM sch_runs WHERE tenant=? AND state IN `+fin+` AND created_at < ? AND created_at < ?`, tenantID, ts(cutoff), ts(keepSince))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	res, err = d.ExecContext(ctx, `DELETE FROM sch_runs WHERE tenant=? AND state IN `+fin+` AND created_at < ? AND rowid IN (
		SELECT rowid FROM (SELECT rowid, ROW_NUMBER() OVER (PARTITION BY job_id ORDER BY created_at DESC, id) AS n FROM sch_runs WHERE tenant=?) WHERE n > ?)`, tenantID, ts(keepSince), tenantID, max)
	if err != nil {
		return n, err
	}
	m, _ := res.RowsAffected()
	return n + m, nil
}

func (d *db) tenants(ctx context.Context) ([]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT tenant FROM sch_jobs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// queuedRunsForJob lists the waiting runs of one job of one tenant.
func (d *db) queuedRunsForJob(ctx context.Context, tenantID, jobID string) ([]*Run, error) {
	rows, err := d.QueryContext(ctx, `SELECT doc FROM sch_runs WHERE tenant=? AND job_id=? AND state=?`, tenantID, jobID, RunQueued)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		if r, err := scanRun(tenantID, doc); err == nil {
			out = append(out, r)
		}
	}
	return out, rows.Err()
}
