package report

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// One SQLite file for the module (store.OpenModuleDB). Every row is keyed by the tenant and no query takes the tenant from request input.
var migrations = []string{
	`CREATE TABLE rp_report (
		tenant TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL, state TEXT NOT NULL, version INTEGER NOT NULL,
		doc TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE TABLE rp_artifact (
		tenant TEXT NOT NULL, id TEXT NOT NULL, report_id TEXT NOT NULL, run_id TEXT NOT NULL, run_key TEXT NOT NULL,
		doc TEXT NOT NULL, sealed BLOB NOT NULL, created_at TEXT NOT NULL, expires_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id),
		UNIQUE (tenant, run_key))`,
	`CREATE INDEX rp_artifact_by_report ON rp_artifact (tenant, report_id, created_at DESC)`,
	`CREATE INDEX rp_artifact_expiry ON rp_artifact (expires_at)`,
	// X35.6b: approvals of external recipients, the effect records of delivery (one row per run key and recipient hash) and first opens
	`CREATE TABLE rp_approval (
		tenant TEXT NOT NULL, id TEXT NOT NULL, report_id TEXT NOT NULL, address TEXT NOT NULL, approved_by TEXT NOT NULL,
		created_at TEXT NOT NULL, until TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE INDEX rp_approval_by_report ON rp_approval (tenant, report_id, address)`,
	`CREATE TABLE rp_delivery (
		tenant TEXT NOT NULL, run_key TEXT NOT NULL, rhash TEXT NOT NULL, report_id TEXT NOT NULL, run_id TEXT NOT NULL,
		kind TEXT NOT NULL, value TEXT NOT NULL, status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', notify_id TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
		PRIMARY KEY (tenant, run_key, rhash))`,
	`CREATE INDEX rp_delivery_by_run ON rp_delivery (tenant, run_id)`,
	`CREATE TABLE rp_open (
		tenant TEXT NOT NULL, run_id TEXT NOT NULL, uhash TEXT NOT NULL, first_at TEXT NOT NULL,
		PRIMARY KEY (tenant, run_id, uhash))`,
}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "reports", migrations)
	if err != nil {
		return nil, err
	}
	return &db{d}, nil
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func (d *db) insertReport(ctx context.Context, r *Report) error {
	doc, _ := json.Marshal(r)
	_, err := d.ExecContext(ctx, `INSERT INTO rp_report (tenant,id,owner,state,version,doc,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		r.Tenant, r.ID, r.Owner, r.State, r.Version, string(doc), ts(r.CreatedAt), ts(r.UpdatedAt))
	return err
}

// updateReport writes r when the stored version is old (optimistic); the version in r is the new one.
func (d *db) updateReport(ctx context.Context, r *Report, old int64) error {
	doc, _ := json.Marshal(r)
	res, err := d.ExecContext(ctx, `UPDATE rp_report SET state=?, version=?, doc=?, updated_at=? WHERE tenant=? AND id=? AND version=?`,
		r.State, r.Version, string(doc), ts(r.UpdatedAt), r.Tenant, r.ID, old)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, gerr := d.getReport(ctx, r.Tenant, r.ID); gerr != nil {
			return gerr
		}
		return ErrVersionConflict
	}
	return nil
}

func (d *db) getReport(ctx context.Context, tenantID, id string) (*Report, error) {
	var doc string
	err := d.QueryRowContext(ctx, `SELECT doc FROM rp_report WHERE tenant=? AND id=?`, tenantID, id).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var r Report
	if err := json.Unmarshal([]byte(doc), &r); err != nil {
		return nil, err
	}
	r.Tenant = tenantID
	return &r, nil
}

func (d *db) listReports(ctx context.Context, tenantID string) ([]*Report, error) {
	rows, err := d.QueryContext(ctx, `SELECT doc FROM rp_report WHERE tenant=? ORDER BY created_at DESC, id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Report
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var r Report
		if json.Unmarshal([]byte(doc), &r) == nil {
			r.Tenant = tenantID
			out = append(out, &r)
		}
	}
	return out, rows.Err()
}

func (d *db) countReports(ctx context.Context, tenantID string) (n int, err error) {
	err = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM rp_report WHERE tenant=?`, tenantID).Scan(&n)
	return
}

// deleteReport removes the report and every artifact of it in one transaction.
func (d *db) deleteReport(ctx context.Context, tenantID, id string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM rp_open WHERE tenant=? AND run_id IN (SELECT run_id FROM rp_artifact WHERE tenant=? AND report_id=?)`,
	} {
		if _, err := tx.ExecContext(ctx, q, tenantID, tenantID, id); err != nil {
			return err
		}
	}
	for _, q := range []string{`DELETE FROM rp_delivery WHERE tenant=? AND report_id=?`, `DELETE FROM rp_approval WHERE tenant=? AND report_id=?`, `DELETE FROM rp_artifact WHERE tenant=? AND report_id=?`} {
		if _, err := tx.ExecContext(ctx, q, tenantID, id); err != nil {
			return err
		}
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM rp_report WHERE tenant=? AND id=?`, tenantID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (d *db) insertArtifact(ctx context.Context, a *Artifact, sealed []byte) error {
	doc, _ := json.Marshal(a)
	_, err := d.ExecContext(ctx, `INSERT INTO rp_artifact (tenant,id,report_id,run_id,run_key,doc,sealed,created_at,expires_at) VALUES (?,?,?,?,?,?,?,?,?)`,
		a.Tenant, a.ID, a.ReportID, a.RunID, a.RunKey, string(doc), sealed, ts(a.CreatedAt), ts(a.ExpiresAt))
	return err
}

func scanArtifact(doc string, tenantID string) (*Artifact, error) {
	var a Artifact
	if err := json.Unmarshal([]byte(doc), &a); err != nil {
		return nil, err
	}
	a.Tenant = tenantID
	return &a, nil
}

func (d *db) artifactByRunKey(ctx context.Context, tenantID, runKey string) (*Artifact, error) {
	var doc string
	err := d.QueryRowContext(ctx, `SELECT doc FROM rp_artifact WHERE tenant=? AND run_key=?`, tenantID, runKey).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return scanArtifact(doc, tenantID)
}

// artifactByRun finds the artifact of a scheduler run id (the link the history shows).
func (d *db) artifactByRun(ctx context.Context, tenantID, runID string) (*Artifact, []byte, error) {
	var doc string
	var sealed []byte
	err := d.QueryRowContext(ctx, `SELECT doc, sealed FROM rp_artifact WHERE tenant=? AND run_id=? ORDER BY created_at DESC LIMIT 1`, tenantID, runID).Scan(&doc, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	a, err := scanArtifact(doc, tenantID)
	return a, sealed, err
}

func (d *db) listArtifacts(ctx context.Context, tenantID, reportID string, limit int) ([]*Artifact, error) {
	rows, err := d.QueryContext(ctx, `SELECT doc FROM rp_artifact WHERE tenant=? AND report_id=? ORDER BY created_at DESC LIMIT ?`, tenantID, reportID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Artifact
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		if a, err := scanArtifact(doc, tenantID); err == nil {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

// purge deletes the artifacts that expired and keeps at most keep per report (the newest).
func (d *db) purge(ctx context.Context, now time.Time, keep int) (int64, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM rp_artifact WHERE expires_at <= ?`, ts(now))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if keep > 0 {
		res2, err := d.ExecContext(ctx, `DELETE FROM rp_artifact WHERE rowid IN (
			SELECT rowid FROM (SELECT rowid, ROW_NUMBER() OVER (PARTITION BY tenant, report_id ORDER BY created_at DESC) AS n FROM rp_artifact) WHERE n > ?)`, keep)
		if err != nil {
			return n, err
		}
		m, _ := res2.RowsAffected()
		n += m
	}
	return n, nil
}

func (d *db) countArtifacts(ctx context.Context, tenantID, reportID string) (n int, err error) {
	err = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM rp_artifact WHERE tenant=? AND report_id=?`, tenantID, reportID).Scan(&n)
	return
}

// ---- approvals, delivery effect records, first opens (X35.6b) ----

func (d *db) insertApproval(ctx context.Context, tn string, a *Approval) error {
	_, err := d.ExecContext(ctx, `INSERT INTO rp_approval (tenant,id,report_id,address,approved_by,created_at,until) VALUES (?,?,?,?,?,?,?)`,
		tn, a.ID, a.ReportID, a.Address, a.ApprovedBy, ts(a.CreatedAt), ts(a.Until))
	return err
}

// approved says whether a live approval exists for the address and report.
func (d *db) approved(ctx context.Context, tn, reportID, addr string, now time.Time) (bool, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM rp_approval WHERE tenant=? AND report_id=? AND address=? AND until>?`, tn, reportID, addr, ts(now)).Scan(&n)
	return n > 0, err
}

func (d *db) listApprovals(ctx context.Context, tn, reportID string, now time.Time) ([]*Approval, error) {
	rows, err := d.QueryContext(ctx, `SELECT id,address,approved_by,created_at,until FROM rp_approval WHERE tenant=? AND report_id=? AND until>? ORDER BY created_at DESC`, tn, reportID, ts(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Approval
	for rows.Next() {
		a := &Approval{ReportID: reportID}
		var c, u string
		if err := rows.Scan(&a.ID, &a.Address, &a.ApprovedBy, &c, &u); err != nil {
			return nil, err
		}
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
		a.Until, _ = time.Parse(time.RFC3339Nano, u)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (d *db) deleteApproval(ctx context.Context, tn, reportID, id string) error {
	res, err := d.ExecContext(ctx, `DELETE FROM rp_approval WHERE tenant=? AND report_id=? AND id=?`, tn, reportID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type deliveryRow struct{ Status, Reason string }

// claimDelivery inserts the effect record of (run key, recipient) as pending when there is none, and returns the record that stands.
func (d *db) claimDelivery(ctx context.Context, tn, runKey, rhash, reportID, runID, kind, value string, now time.Time) (deliveryRow, error) {
	if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO rp_delivery (tenant,run_key,rhash,report_id,run_id,kind,value,status,created_at,updated_at) VALUES (?,?,?,?,?,?,?,'pending',?,?)`,
		tn, runKey, rhash, reportID, runID, kind, value, ts(now), ts(now)); err != nil {
		return deliveryRow{}, err
	}
	var r deliveryRow
	err := d.QueryRowContext(ctx, `SELECT status, reason FROM rp_delivery WHERE tenant=? AND run_key=? AND rhash=?`, tn, runKey, rhash).Scan(&r.Status, &r.Reason)
	return r, err
}

func (d *db) finishDelivery(ctx context.Context, tn, runKey, rhash, status, reason, notifyID string, now time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE rp_delivery SET status=?, reason=?, notify_id=?, updated_at=? WHERE tenant=? AND run_key=? AND rhash=? AND status='pending'`,
		status, reason, notifyID, ts(now), tn, runKey, rhash)
	return err
}

func (d *db) recordOpen(ctx context.Context, tn, runID, uhash string, now time.Time) error {
	_, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO rp_open (tenant,run_id,uhash,first_at) VALUES (?,?,?,?)`, tn, runID, uhash, ts(now))
	return err
}

func (d *db) deliveries(ctx context.Context, tn, runID string) ([]*DeliveryState, error) {
	rows, err := d.QueryContext(ctx, `SELECT x.kind, x.value, x.status, x.reason, x.updated_at, x.rhash, (SELECT COUNT(*) FROM rp_open o WHERE o.tenant=x.tenant AND o.run_id=x.run_id AND o.uhash=x.rhash)
		FROM rp_delivery x WHERE x.tenant=? AND x.run_id=? ORDER BY x.created_at, x.rhash`, tn, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeliveryState
	for rows.Next() {
		x := &DeliveryState{}
		var u, h string
		var opened int
		if err := rows.Scan(&x.Kind, &x.Value, &x.Status, &x.Reason, &u, &h, &opened); err != nil {
			return nil, err
		}
		x.UpdatedAt, _ = time.Parse(time.RFC3339Nano, u)
		x.Opened = opened > 0 && x.Kind == RecipientUser
		out = append(out, x)
	}
	return out, rows.Err()
}
