package workflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// One SQLite file per module (store.OpenModuleDB). Every row is keyed by the tenant taken from the credential; no query here takes a
// tenant from request input. The module database has one connection, so a transaction must never be held while another query of the
// same goroutine runs.
var migrations = []string{
	`CREATE TABLE wf_definitions (
		tenant TEXT NOT NULL, id TEXT NOT NULL, version INTEGER NOT NULL, hash TEXT NOT NULL, doc TEXT NOT NULL,
		owner TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL, updated_by TEXT NOT NULL,
		PRIMARY KEY (tenant, id))`,
	`CREATE TABLE wf_versions (
		tenant TEXT NOT NULL, id TEXT NOT NULL, version INTEGER NOT NULL, hash TEXT NOT NULL, doc TEXT NOT NULL, created_at TEXT NOT NULL,
		PRIMARY KEY (tenant, id, version))`,
	`CREATE TABLE wf_runs (
		tenant TEXT NOT NULL, id TEXT NOT NULL, workflow TEXT NOT NULL, version INTEGER NOT NULL, def_hash TEXT NOT NULL,
		state TEXT NOT NULL, error_class TEXT NOT NULL DEFAULT '', error_code TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', error_step TEXT NOT NULL DEFAULT '',
		starter TEXT NOT NULL, identity_kind TEXT NOT NULL, identity_id TEXT NOT NULL DEFAULT '', trigger_type TEXT NOT NULL, mode TEXT NOT NULL,
		params_hash TEXT NOT NULL, params TEXT NOT NULL, correlation TEXT NOT NULL DEFAULT '', delegation TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL, started_at TEXT NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT '',
		output TEXT NOT NULL DEFAULT '', output_truncated INTEGER NOT NULL DEFAULT 0,
		rows_read INTEGER NOT NULL DEFAULT 0, rows_written INTEGER NOT NULL DEFAULT 0, queries INTEGER NOT NULL DEFAULT 0, retries INTEGER NOT NULL DEFAULT 0,
		steps_total INTEGER NOT NULL DEFAULT 0, steps_done INTEGER NOT NULL DEFAULT 0, parent TEXT NOT NULL DEFAULT '', depth INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (tenant, id))`,
	`CREATE INDEX wf_runs_by_workflow ON wf_runs (tenant, workflow, created_at DESC)`,
	`CREATE INDEX wf_runs_by_state ON wf_runs (state)`,
	`CREATE TABLE wf_steps (
		tenant TEXT NOT NULL, run_id TEXT NOT NULL, key TEXT NOT NULL, step_id TEXT NOT NULL, state TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
		started_at TEXT NOT NULL DEFAULT '', finished_at TEXT NOT NULL DEFAULT '',
		error_class TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', rows_written INTEGER NOT NULL DEFAULT 0,
		output TEXT NOT NULL DEFAULT '', output_truncated INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (tenant, run_id, key))`,
	`CREATE TABLE wf_effects (
		tenant TEXT NOT NULL, workflow TEXT NOT NULL, step TEXT NOT NULL, target TEXT NOT NULL, key TEXT NOT NULL,
		payload_hash TEXT NOT NULL, outcome TEXT NOT NULL, rows INTEGER NOT NULL DEFAULT 0, run_id TEXT NOT NULL, created_at TEXT NOT NULL,
		PRIMARY KEY (tenant, workflow, step, target, key))`,
	`CREATE TABLE wf_delegations (
		tenant TEXT NOT NULL, id TEXT NOT NULL, workflow TEXT NOT NULL, creator TEXT NOT NULL, binding_hash TEXT NOT NULL, children TEXT NOT NULL,
		ceiling TEXT NOT NULL, level TEXT NOT NULL, approver TEXT NOT NULL DEFAULT '', approved_at TEXT NOT NULL, expires_at TEXT NOT NULL,
		last_reviewed_at TEXT NOT NULL, revoked_at TEXT NOT NULL DEFAULT '', revoked_reason TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (tenant, workflow, id))`,
	// X41.5: a run started by the scheduler remembers the job, the scheduler run and an idempotency key (the scheduler run key and attempt)
	`ALTER TABLE wf_runs ADD COLUMN sched_job TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE wf_runs ADD COLUMN sched_run TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE wf_runs ADD COLUMN sched_key TEXT NOT NULL DEFAULT ''`,
	`CREATE UNIQUE INDEX wf_runs_by_sched_key ON wf_runs (tenant, sched_key) WHERE sched_key <> ''`,
}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "workflow", migrations)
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

// ErrNotFound is returned for a missing row (the caller maps it to the same answer as "hidden").
var ErrNotFound = errors.New("workflow: not found")

// ---- definitions ----

// Workflow is a stored definition with its metadata.
type Workflow struct {
	ID         string          `json:"id"`
	Title      string          `json:"title"`
	Version    int             `json:"version"`
	Hash       string          `json:"hash"`
	Owner      string          `json:"owner,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
	UpdatedBy  string          `json:"updatedBy,omitempty"`
	AsKind     string          `json:"runAs,omitempty"`
	Definition json.RawMessage `json:"definition,omitempty"`
}

func (d *db) getDef(ctx context.Context, tenant, id string, version int) (*Workflow, error) {
	var w Workflow
	var created, updated, doc string
	q := `SELECT id, version, hash, doc, owner, created_at, updated_at, updated_by FROM wf_definitions WHERE tenant=? AND id=?`
	args := []any{tenant, id}
	err := d.QueryRowContext(ctx, q, args...).Scan(&w.ID, &w.Version, &w.Hash, &doc, &w.Owner, &created, &updated, &w.UpdatedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if version > 0 && version != w.Version {
		err = d.QueryRowContext(ctx, `SELECT version, hash, doc, created_at FROM wf_versions WHERE tenant=? AND id=? AND version=?`, tenant, id, version).Scan(&w.Version, &w.Hash, &doc, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
	}
	w.CreatedAt, w.UpdatedAt = parseTS(created), parseTS(updated)
	w.Definition = json.RawMessage(doc)
	var t struct{ Title string }
	_ = json.Unmarshal(w.Definition, &t)
	w.Title = t.Title
	return &w, nil
}

func (d *db) listDefs(ctx context.Context, tenant string) ([]Workflow, error) {
	rows, err := d.QueryContext(ctx, `SELECT id, version, hash, doc, owner, created_at, updated_at, updated_by FROM wf_definitions WHERE tenant=? ORDER BY id`, tenant)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workflow
	for rows.Next() {
		var w Workflow
		var created, updated, doc string
		if err := rows.Scan(&w.ID, &w.Version, &w.Hash, &doc, &w.Owner, &created, &updated, &w.UpdatedBy); err != nil {
			return nil, err
		}
		w.CreatedAt, w.UpdatedAt = parseTS(created), parseTS(updated)
		var t struct {
			Title string
			Run   struct{ As struct{ Kind string } }
		}
		_ = json.Unmarshal([]byte(doc), &t)
		w.Title, w.AsKind = t.Title, t.Run.As.Kind
		out = append(out, w)
	}
	return out, rows.Err()
}

// putDef inserts (version 1) or updates (expectVersion must match, 0 skips the check) and keeps the version history.
func (d *db) putDef(ctx context.Context, tenant, id, owner, actor string, doc []byte, hash string, create bool, expectVersion int, now time.Time) (int, error) {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	version := 1
	if create {
		if _, err := tx.ExecContext(ctx, `INSERT INTO wf_definitions(tenant,id,version,hash,doc,owner,created_at,updated_at,updated_by) VALUES(?,?,?,?,?,?,?,?,?)`,
			tenant, id, 1, hash, string(doc), owner, ts(now), ts(now), actor); err != nil {
			return 0, err
		}
	} else {
		var cur int
		if err := tx.QueryRowContext(ctx, `SELECT version FROM wf_definitions WHERE tenant=? AND id=?`, tenant, id).Scan(&cur); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return 0, ErrNotFound
			}
			return 0, err
		}
		if expectVersion > 0 && expectVersion != cur {
			return 0, ErrVersionConflict
		}
		version = cur + 1
		if _, err := tx.ExecContext(ctx, `UPDATE wf_definitions SET version=?, hash=?, doc=?, updated_at=?, updated_by=? WHERE tenant=? AND id=?`,
			version, hash, string(doc), ts(now), actor, tenant, id); err != nil {
			return 0, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO wf_versions(tenant,id,version,hash,doc,created_at) VALUES(?,?,?,?,?,?)`, tenant, id, version, hash, string(doc), ts(now)); err != nil {
		return 0, err
	}
	return version, tx.Commit()
}

// ErrVersionConflict means If-Match did not match the stored version.
var ErrVersionConflict = errors.New("workflow: version conflict")

func (d *db) deleteDef(ctx context.Context, tenant, id string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM wf_definitions WHERE tenant=? AND id=?`, `DELETE FROM wf_versions WHERE tenant=? AND id=?`,
		`DELETE FROM wf_delegations WHERE tenant=? AND workflow=?`} {
		if _, err := tx.ExecContext(ctx, q, tenant, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- runs ----

// RunError is the plain description of a failed run. The message never holds hosts, paths or ids.
type RunError struct {
	Class   string `json:"class"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	StepID  string `json:"stepId,omitempty"`
}

// Progress is derived from step states (WORKFLOWS 6.3).
type Progress struct {
	StepsTotal int      `json:"stepsTotal"`
	StepsDone  int      `json:"stepsDone"`
	Current    []string `json:"current"`
	Percent    *int     `json:"percent,omitempty"`
}

// Run is the run resource.
type Run struct {
	ID              string          `json:"id"`
	Workflow        RunWorkflow     `json:"workflow"`
	State           string          `json:"state"`
	Params          json.RawMessage `json:"params,omitempty"`
	Progress        Progress        `json:"progress"`
	Identity        RunIdentity     `json:"identity"`
	Trigger         RunTrigger      `json:"trigger"`
	CreatedAt       time.Time       `json:"createdAt"`
	StartedAt       *time.Time      `json:"startedAt,omitempty"`
	FinishedAt      *time.Time      `json:"finishedAt,omitempty"`
	Error           *RunError       `json:"error,omitempty"`
	Output          json.RawMessage `json:"output,omitempty"`
	OutputTruncated bool            `json:"outputTruncated,omitempty"`
	RowsRead        int64           `json:"rowsRead"`
	RowsWritten     int64           `json:"rowsWritten"`
	Queries         int64           `json:"queries"`
	Retries         int64           `json:"retries"`
	Correlation     string          `json:"correlationId,omitempty"`
	Parent          string          `json:"parent,omitempty"`
	// Schedule links a run started by the scheduler to its job and its scheduler run (X41.5): the history of the job shows this run and the run shows who asked.
	Schedule *RunSchedule `json:"schedule,omitempty"`
	Steps    []StepRecord `json:"steps,omitempty"` // for a reader of the workflow only, without outputs

	starter string
	depth   int
}

// RunSchedule is the link of a scheduled run.
type RunSchedule struct {
	Job string `json:"job"`
	Run string `json:"run"`
}

type RunWorkflow struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	Hash    string `json:"hash"`
}
type RunIdentity struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
}
type RunTrigger struct {
	Type string `json:"type"`
	By   string `json:"by,omitempty"`
}

// Run states (WORKFLOWS 6.1).
const (
	StateQueued        = "queued"
	StateStarting      = "starting"
	StateRunning       = "running"
	StatePaused        = "paused"
	StateSucceeded     = "succeeded"
	StateFailed        = "failed"
	StateCancelled     = "cancelled"
	StateTimedOut      = "timed_out"
	StateLimitExceeded = "limit_exceeded"
)

// Terminal reports a state a run never leaves.
func Terminal(s string) bool {
	switch s {
	case StateSucceeded, StateFailed, StateCancelled, StateTimedOut, StateLimitExceeded:
		return true
	}
	return false
}

// legal is the only set of transitions the control plane performs (property tested).
var legal = map[string][]string{
	StatePaused:   {StateQueued, StateCancelled},
	StateQueued:   {StateStarting, StateCancelled, StateFailed},
	StateStarting: {StateRunning, StateFailed, StateCancelled, StateTimedOut, StateLimitExceeded},
	StateRunning:  {StateSucceeded, StateFailed, StateCancelled, StateTimedOut, StateLimitExceeded},
}

// CanMove reports whether from -> to is a legal transition.
func CanMove(from, to string) bool {
	for _, s := range legal[from] {
		if s == to {
			return true
		}
	}
	return false
}

const runCols = `id, workflow, version, def_hash, state, error_class, error_code, error_message, error_step, starter, identity_kind, identity_id, trigger_type,
	params, correlation, created_at, started_at, finished_at, output, output_truncated, rows_read, rows_written, queries, retries, steps_total, steps_done, parent, depth, sched_job, sched_run`

func scanRun(sc interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	var created, started, finished, params, output string
	var ec, ecode, emsg, estep, sj, sr string
	var trunc int
	err := sc.Scan(&r.ID, &r.Workflow.ID, &r.Workflow.Version, &r.Workflow.Hash, &r.State, &ec, &ecode, &emsg, &estep, &r.starter, &r.Identity.Kind, &r.Identity.ID, &r.Trigger.Type,
		&params, &r.Correlation, &created, &started, &finished, &output, &trunc, &r.RowsRead, &r.RowsWritten, &r.Queries, &r.Retries, &r.Progress.StepsTotal, &r.Progress.StepsDone, &r.Parent, &r.depth, &sj, &sr)
	if err != nil {
		return nil, err
	}
	if sj != "" {
		r.Schedule = &RunSchedule{Job: sj, Run: sr}
	}
	r.Trigger.By = r.starter
	r.CreatedAt = parseTS(created)
	if t := parseTS(started); !t.IsZero() {
		r.StartedAt = &t
	}
	if t := parseTS(finished); !t.IsZero() {
		r.FinishedAt = &t
	}
	if params != "" {
		r.Params = json.RawMessage(params)
	}
	if output != "" {
		r.Output = json.RawMessage(output)
	}
	r.OutputTruncated = trunc != 0
	if ec != "" {
		r.Error = &RunError{Class: ec, Code: ecode, Message: emsg, StepID: estep}
	}
	r.Progress.Current = []string{}
	return &r, nil
}

func (d *db) insertRun(ctx context.Context, tenant string, r *Run, def, paramsHash, delegation string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO wf_runs(tenant,id,workflow,version,def_hash,state,starter,identity_kind,identity_id,trigger_type,mode,params_hash,params,correlation,delegation,created_at,steps_total,parent,depth)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tenant, r.ID, r.Workflow.ID, r.Workflow.Version, r.Workflow.Hash, r.State, r.starter, r.Identity.Kind, r.Identity.ID, r.Trigger.Type, "", paramsHash, string(r.Params), r.Correlation, delegation,
		ts(r.CreatedAt), r.Progress.StepsTotal, r.Parent, r.depth)
	_ = def
	return err
}

func (d *db) getRun(ctx context.Context, tenant, id string) (*Run, error) {
	r, err := scanRun(d.QueryRowContext(ctx, `SELECT `+runCols+` FROM wf_runs WHERE tenant=? AND id=?`, tenant, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// RunFilter selects runs of one tenant.
type RunFilter struct {
	Workflow string
	State    string
	Starter  string // restrict to one starter (a person with execute only sees their own runs)
	Since    time.Time
	Limit    int
	Cursor   string
}

func (d *db) listRuns(ctx context.Context, tenant string, f RunFilter) ([]*Run, string, error) {
	q := `SELECT ` + runCols + ` FROM wf_runs WHERE tenant=?`
	args := []any{tenant}
	if f.Workflow != "" {
		q += ` AND workflow=?`
		args = append(args, f.Workflow)
	}
	if f.State != "" {
		q += ` AND state=?`
		args = append(args, f.State)
	}
	if f.Starter != "" {
		q += ` AND starter=?`
		args = append(args, f.Starter)
	}
	if !f.Since.IsZero() {
		q += ` AND created_at>=?`
		args = append(args, ts(f.Since))
	}
	if f.Cursor != "" {
		q += ` AND (created_at, id) < (SELECT created_at, id FROM wf_runs WHERE tenant=? AND id=?)`
		args = append(args, tenant, f.Cursor)
	}
	lim := f.Limit
	if lim <= 0 || lim > 200 {
		lim = 50
	}
	q += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, lim+1)
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	next := ""
	if len(out) > lim {
		out = out[:lim]
		next = out[lim-1].ID
	}
	return out, next, nil
}

// markState writes a state; from is the state the row must be in (a lost race changes nothing and returns false).
func (d *db) markState(ctx context.Context, tenant, id string, from []string, to string, e *RunError, now time.Time) (bool, error) {
	set := `state=?`
	args := []any{to}
	if to == StateRunning {
		set += `, started_at=?`
		args = append(args, ts(now))
	}
	if Terminal(to) {
		set += `, finished_at=?`
		args = append(args, ts(now))
	}
	if e != nil {
		set += `, error_class=?, error_code=?, error_message=?, error_step=?`
		args = append(args, e.Class, e.Code, e.Message, e.StepID)
	}
	args = append(args, tenant, id)
	in := ""
	for i, f := range from {
		if i > 0 {
			in += ","
		}
		in += "?"
		args = append(args, f)
	}
	res, err := d.ExecContext(ctx, `UPDATE wf_runs SET `+set+` WHERE tenant=? AND id=? AND state IN (`+in+`)`, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (d *db) setRunOutput(ctx context.Context, tenant, id string, output []byte, truncated bool) error {
	t := 0
	if truncated {
		t = 1
	}
	_, err := d.ExecContext(ctx, `UPDATE wf_runs SET output=?, output_truncated=? WHERE tenant=? AND id=?`, string(output), t, tenant, id)
	return err
}

func (d *db) setCounters(ctx context.Context, tenant, id string, rowsRead, rowsWritten, queries, retries int64, stepsDone int) error {
	_, err := d.ExecContext(ctx, `UPDATE wf_runs SET rows_read=?, rows_written=?, queries=?, retries=?, steps_done=? WHERE tenant=? AND id=?`, rowsRead, rowsWritten, queries, retries, stepsDone, tenant, id)
	return err
}

// ---- steps ----

// StepRecord is the stored record of one step execution (a loop iteration is its own record).
type StepRecord struct {
	Key             string          `json:"key"`
	StepID          string          `json:"stepId"`
	State           string          `json:"state"`
	Attempts        int             `json:"attempts"`
	StartedAt       *time.Time      `json:"startedAt,omitempty"`
	FinishedAt      *time.Time      `json:"finishedAt,omitempty"`
	Error           *RunError       `json:"error,omitempty"`
	RowsWritten     int64           `json:"rowsWritten,omitempty"`
	Output          json.RawMessage `json:"output,omitempty"`
	OutputTruncated bool            `json:"outputTruncated,omitempty"`
}

func (d *db) upsertStep(ctx context.Context, tenant, runID string, s *StepRecord) error {
	var ec, em string
	if s.Error != nil {
		ec, em = s.Error.Class, s.Error.Message
	}
	var st, fin string
	if s.StartedAt != nil {
		st = ts(*s.StartedAt)
	}
	if s.FinishedAt != nil {
		fin = ts(*s.FinishedAt)
	}
	t := 0
	if s.OutputTruncated {
		t = 1
	}
	_, err := d.ExecContext(ctx, `INSERT INTO wf_steps(tenant,run_id,key,step_id,state,attempts,started_at,finished_at,error_class,error_message,rows_written,output,output_truncated)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant,run_id,key) DO UPDATE SET state=excluded.state, attempts=excluded.attempts, finished_at=excluded.finished_at,
		  error_class=excluded.error_class, error_message=excluded.error_message, rows_written=excluded.rows_written, output=excluded.output, output_truncated=excluded.output_truncated`,
		tenant, runID, s.Key, s.StepID, s.State, s.Attempts, st, fin, ec, em, s.RowsWritten, string(s.Output), t)
	return err
}

func (d *db) listSteps(ctx context.Context, tenant, runID string, withOutput bool) ([]StepRecord, error) {
	rows, err := d.QueryContext(ctx, `SELECT key, step_id, state, attempts, started_at, finished_at, error_class, error_message, rows_written, output, output_truncated FROM wf_steps WHERE tenant=? AND run_id=? ORDER BY started_at, key`, tenant, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StepRecord
	for rows.Next() {
		var s StepRecord
		var st, fin, ec, em, output string
		var trunc int
		if err := rows.Scan(&s.Key, &s.StepID, &s.State, &s.Attempts, &st, &fin, &ec, &em, &s.RowsWritten, &output, &trunc); err != nil {
			return nil, err
		}
		if t := parseTS(st); !t.IsZero() {
			s.StartedAt = &t
		}
		if t := parseTS(fin); !t.IsZero() {
			s.FinishedAt = &t
		}
		if ec != "" {
			s.Error = &RunError{Class: ec, Message: em}
		}
		if withOutput && output != "" {
			s.Output = json.RawMessage(output)
		}
		s.OutputTruncated = trunc != 0
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *db) getStep(ctx context.Context, tenant, runID, key string) (*StepRecord, error) {
	all, err := d.listSteps(ctx, tenant, runID, true)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Key == key {
			return &all[i], nil
		}
	}
	return nil, ErrNotFound
}

func (d *db) countSteps(ctx context.Context, tenant, runID string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM wf_steps WHERE tenant=? AND run_id=?`, tenant, runID).Scan(&n)
	return n, err
}

// ---- effects ----

// Effect is the record of a write: the key is (tenant, workflow, step, target, key) (R54-05).
type Effect struct {
	Workflow, Step, Target, Key string
	PayloadHash, Outcome        string
	Rows                        int64
}

const (
	EffectPending = "pending"
	EffectOK      = "ok"
)

func (d *db) getEffect(ctx context.Context, tenant string, e Effect) (*Effect, error) {
	var out Effect
	err := d.QueryRowContext(ctx, `SELECT workflow, step, target, key, payload_hash, outcome, rows FROM wf_effects WHERE tenant=? AND workflow=? AND step=? AND target=? AND key=?`,
		tenant, e.Workflow, e.Step, e.Target, e.Key).Scan(&out.Workflow, &out.Step, &out.Target, &out.Key, &out.PayloadHash, &out.Outcome, &out.Rows)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &out, err
}

// reserveEffect inserts the pending record; false means the key exists already.
func (d *db) reserveEffect(ctx context.Context, tenant, runID string, e Effect, now time.Time) (bool, error) {
	res, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO wf_effects(tenant,workflow,step,target,key,payload_hash,outcome,rows,run_id,created_at) VALUES(?,?,?,?,?,?,?,0,?,?)`,
		tenant, e.Workflow, e.Step, e.Target, e.Key, e.PayloadHash, EffectPending, runID, ts(now))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (d *db) finishEffect(ctx context.Context, tenant string, e Effect, rows int64) error {
	_, err := d.ExecContext(ctx, `UPDATE wf_effects SET outcome=?, rows=? WHERE tenant=? AND workflow=? AND step=? AND target=? AND key=?`, EffectOK, rows, tenant, e.Workflow, e.Step, e.Target, e.Key)
	return err
}

func (d *db) dropEffect(ctx context.Context, tenant string, e Effect) {
	_, _ = d.ExecContext(ctx, `DELETE FROM wf_effects WHERE tenant=? AND workflow=? AND step=? AND target=? AND key=? AND outcome=?`, tenant, e.Workflow, e.Step, e.Target, e.Key, EffectPending)
}

// ---- housekeeping ----

type interrupted struct {
	Tenant string
	Run    *Run
}

// failInterrupted ends every run that was not finished when the server stopped (decision 4 of WORKFLOWS 15): runs that had started
// fail as executor_lost, runs that never started as unavailable (their credential only existed in memory).
func (d *db) failInterrupted(ctx context.Context, now time.Time) ([]interrupted, error) {
	rows, err := d.QueryContext(ctx, `SELECT tenant, `+runCols+` FROM wf_runs WHERE state IN (?,?,?,?)`, StateQueued, StateStarting, StateRunning, StatePaused)
	if err != nil {
		return nil, err
	}
	type tr struct {
		tenant string
		run    *Run
	}
	var list []tr
	for rows.Next() {
		var tn string
		var r Run
		var created, started, finished, params, output string
		var ec, ecode, emsg, estep, sj, sr string
		var trunc int
		if err := rows.Scan(&tn, &r.ID, &r.Workflow.ID, &r.Workflow.Version, &r.Workflow.Hash, &r.State, &ec, &ecode, &emsg, &estep, &r.starter, &r.Identity.Kind, &r.Identity.ID, &r.Trigger.Type,
			&params, &r.Correlation, &created, &started, &finished, &output, &trunc, &r.RowsRead, &r.RowsWritten, &r.Queries, &r.Retries, &r.Progress.StepsTotal, &r.Progress.StepsDone, &r.Parent, &r.depth, &sj, &sr); err != nil {
			rows.Close()
			return nil, err
		}
		if sj != "" {
			r.Schedule = &RunSchedule{Job: sj, Run: sr}
		}
		list = append(list, tr{tn, &r})
	}
	rows.Close()
	var out []interrupted
	for _, x := range list {
		e := &RunError{Class: "executor_lost", Code: "restarted", Message: "The server restarted while this run was in progress. Start it again."}
		if x.run.State == StateQueued || x.run.State == StatePaused {
			e = &RunError{Class: "unavailable", Code: "restarted_before_start", Message: "The server restarted before this run started. Start it again."}
		}
		if _, err := d.ExecContext(ctx, `UPDATE wf_runs SET state=?, finished_at=?, error_class=?, error_code=?, error_message=? WHERE tenant=? AND id=?`,
			StateFailed, ts(now), e.Class, e.Code, e.Message, x.tenant, x.run.ID); err != nil {
			return out, err
		}
		if _, err := d.ExecContext(ctx, `UPDATE wf_steps SET state='failed', error_class='executor_lost', error_message='The run was interrupted.' WHERE tenant=? AND run_id=? AND state IN ('pending','running')`, x.tenant, x.run.ID); err != nil {
			return out, err
		}
		x.run.Error = e
		x.run.State = StateFailed
		out = append(out, interrupted{Tenant: x.tenant, Run: x.run})
	}
	return out, nil
}

// prune removes finished runs (with steps) older than the retention and effect records older than effectDays.
func (d *db) prune(ctx context.Context, before time.Time, effectBefore time.Time) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM wf_steps WHERE (tenant, run_id) IN (SELECT tenant, id FROM wf_runs WHERE finished_at != '' AND finished_at < ?)`, ts(before)); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM wf_runs WHERE finished_at != '' AND finished_at < ?`, ts(before)); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM wf_effects WHERE created_at < ? AND outcome=?`, ts(effectBefore), EffectOK)
	return err
}

func (d *db) countRunsSince(ctx context.Context, tenant string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM wf_runs WHERE tenant=? AND created_at>=? AND sched_key=''`, tenant, ts(since)).Scan(&n)
	return n, err
}

// countScheduledRunsSince counts the runs the scheduler started: they have their own daily budget, so a busy schedule never uses up the
// day of the people who start runs by hand, and the other way round (R83-03).
func (d *db) countScheduledRunsSince(ctx context.Context, tenant string, since time.Time) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM wf_runs WHERE tenant=? AND created_at>=? AND sched_key<>''`, tenant, ts(since)).Scan(&n)
	return n, err
}

// insertScheduledRun writes the run row with its scheduler link and idempotency key in one INSERT: the unique index rejects a second run for
// the same key before anything else happens (R83-02). ErrDuplicateKey says the key was taken.
func (d *db) insertScheduledRun(ctx context.Context, tenant string, r *Run, paramsHash, delegation, job, jobRun, key string) error {
	_, err := d.ExecContext(ctx, `INSERT INTO wf_runs(tenant,id,workflow,version,def_hash,state,starter,identity_kind,identity_id,trigger_type,mode,params_hash,params,correlation,delegation,created_at,steps_total,parent,depth,sched_job,sched_run,sched_key)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tenant, r.ID, r.Workflow.ID, r.Workflow.Version, r.Workflow.Hash, r.State, r.starter, r.Identity.Kind, r.Identity.ID, r.Trigger.Type, "", paramsHash, string(r.Params), r.Correlation, delegation,
		ts(r.CreatedAt), r.Progress.StepsTotal, r.Parent, r.depth, job, jobRun, key)
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return errDuplicateKey
	}
	return err
}

var errDuplicateKey = errors.New("workflow: the idempotency key is taken")

// deleteUserRuns erases what a removed person started (S-029): their runs and steps go, definitions they own are left to the access
// system (ownership of the resource is removed by authz).
func (d *db) deleteUserRuns(ctx context.Context, tenant, user string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM wf_steps WHERE tenant=? AND run_id IN (SELECT id FROM wf_runs WHERE tenant=? AND starter=?)`, tenant, tenant, user); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM wf_runs WHERE tenant=? AND starter=?`, tenant, user)
	return err
}

// linkSchedule records which scheduler job and run started a workflow run, under an idempotency key: a second run with the same key is refused
// by the unique index, so one scheduler attempt starts at most one workflow run.
func (d *db) linkSchedule(ctx context.Context, tenantID, runID, job, schedRun, key string) error {
	_, err := d.ExecContext(ctx, `UPDATE wf_runs SET sched_job=?, sched_run=?, sched_key=? WHERE tenant=? AND id=?`, job, schedRun, key, tenantID, runID)
	return err
}

func (d *db) getRunBySchedKey(ctx context.Context, tenantID, key string) (*Run, error) {
	r, err := scanRun(d.QueryRowContext(ctx, `SELECT `+runCols+` FROM wf_runs WHERE tenant=? AND sched_key=?`, tenantID, key))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return r, err
}

// runsOfSchedulerRun lists the workflow runs a scheduler run started (one per attempt that started a run), newest first.
func (d *db) runsOfSchedulerJob(ctx context.Context, tenantID, job string, limit int) ([]*Run, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+runCols+` FROM wf_runs WHERE tenant=? AND sched_job=? ORDER BY created_at DESC LIMIT ?`, tenantID, job, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Run
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
