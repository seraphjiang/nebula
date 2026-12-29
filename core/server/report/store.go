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
	if _, err := tx.ExecContext(ctx, `DELETE FROM rp_artifact WHERE tenant=? AND report_id=?`, tenantID, id); err != nil {
		return err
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
