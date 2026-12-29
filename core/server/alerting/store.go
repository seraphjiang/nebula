package alerting

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// The alerting module database (X34.2d): rule groups and rules (the current text and the last approved text, so an edit that needs a new
// approval does not blind the alarm), alert instances, and the insert only event history with its masked samples. Every row has a tenant and
// every query filters on it.
var migrations = []string{`
CREATE TABLE al_group (
  tenant TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL, approved TEXT NOT NULL DEFAULT '', state TEXT NOT NULL,
  paused_until INTEGER NOT NULL DEFAULT 0, pause_reason TEXT NOT NULL DEFAULT '', version INTEGER NOT NULL DEFAULT 1,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (tenant, id));
CREATE UNIQUE INDEX al_group_name ON al_group (tenant, name);
CREATE TABLE al_rule (
  tenant TEXT NOT NULL, id TEXT NOT NULL, grp TEXT NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL, approved TEXT NOT NULL DEFAULT '', state TEXT NOT NULL,
  version INTEGER NOT NULL DEFAULT 1, created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (tenant, id));
CREATE INDEX al_rule_group ON al_rule (tenant, grp);
CREATE TABLE al_instance (
  tenant TEXT NOT NULL, rule TEXT NOT NULL, fp TEXT NOT NULL, labels TEXT NOT NULL, state TEXT NOT NULL, since INTEGER NOT NULL,
  pending_since INTEGER NOT NULL DEFAULT 0, clear_since INTEGER NOT NULL DEFAULT 0, nodata_rounds INTEGER NOT NULL DEFAULT 0,
  ack_by TEXT NOT NULL DEFAULT '', ack_at INTEGER NOT NULL DEFAULT 0, ack_note TEXT NOT NULL DEFAULT '', last_seen INTEGER NOT NULL,
  PRIMARY KEY (tenant, rule, fp));
CREATE TABLE al_event (
  seq INTEGER PRIMARY KEY AUTOINCREMENT, id TEXT NOT NULL UNIQUE, tenant TEXT NOT NULL, rule TEXT NOT NULL, rule_version INTEGER NOT NULL, fp TEXT NOT NULL,
  from_state TEXT NOT NULL, to_state TEXT NOT NULL, at INTEGER NOT NULL, value_class TEXT NOT NULL, value_hash TEXT NOT NULL, labels_hash TEXT NOT NULL,
  eval_id TEXT NOT NULL, silence_ids TEXT NOT NULL DEFAULT '[]', route_id TEXT NOT NULL DEFAULT '', prev_hash TEXT NOT NULL, hash TEXT NOT NULL);
CREATE INDEX al_event_rule ON al_event (tenant, rule, seq);
CREATE INDEX al_event_at ON al_event (tenant, at);
CREATE TRIGGER al_event_insert_only BEFORE UPDATE ON al_event BEGIN SELECT RAISE(ABORT, 'alert history is insert only'); END;
CREATE TABLE al_sample (event_id TEXT NOT NULL PRIMARY KEY, tenant TEXT NOT NULL, at INTEGER NOT NULL, value REAL NOT NULL, labels TEXT NOT NULL);
CREATE INDEX al_sample_at ON al_sample (tenant, at);
`, `
CREATE TABLE al_silence (
  tenant TEXT NOT NULL, id TEXT NOT NULL, body TEXT NOT NULL, scope TEXT NOT NULL, scope_hash TEXT NOT NULL, starts INTEGER NOT NULL, ends INTEGER NOT NULL,
  expired_at INTEGER NOT NULL DEFAULT 0, system INTEGER NOT NULL DEFAULT 0, broad INTEGER NOT NULL DEFAULT 0, created_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY (tenant, id));
CREATE INDEX al_silence_ends ON al_silence (tenant, ends);
CREATE TABLE al_policy (
  tenant TEXT NOT NULL, version INTEGER NOT NULL, body TEXT NOT NULL, hash TEXT NOT NULL, created_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  PRIMARY KEY (tenant, version));
CREATE TRIGGER al_policy_insert_only BEFORE UPDATE ON al_policy BEGIN SELECT RAISE(ABORT, 'policy versions are kept'); END;
`, `
CREATE TABLE al_outbox (
  tenant TEXT NOT NULL, event_id TEXT NOT NULL, rule TEXT NOT NULL, rule_name TEXT NOT NULL, severity TEXT NOT NULL, state TEXT NOT NULL,
  labels TEXT NOT NULL, value TEXT NOT NULL, created_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, done_at INTEGER NOT NULL DEFAULT 0,
  result TEXT NOT NULL DEFAULT '', PRIMARY KEY (tenant, event_id));
CREATE INDEX al_outbox_pending ON al_outbox (tenant, done_at, created_at);
`, `
CREATE TABLE al_group_job (tenant TEXT NOT NULL, grp TEXT NOT NULL, job_id TEXT NOT NULL, updated_at INTEGER NOT NULL, PRIMARY KEY (tenant, grp));
`}

type db struct{ *sql.DB }

func openDB(dir string) (*db, error) {
	d, err := store.OpenModuleDB(dir, "alerting", migrations)
	if err != nil {
		return nil, err
	}
	return &db{d}, nil
}

var (
	errNotFound = errors.New("alerting: not found")
	errTaken    = errors.New("alerting: name taken")
	errConflict = errors.New("alerting: version conflict")
)

func ms(t time.Time) int64 {
	if t.IsZero() {
		return 0 // the zero time is "not set", the same value fromMS reads back as the zero time
	}
	return t.UTC().UnixMilli()
}
func fromMS(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}
func isUnique(err error) bool {
	return err != nil && (contains(err.Error(), "UNIQUE constraint") || contains(err.Error(), "constraint failed: UNIQUE"))
}
func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---- groups ----

// GroupBody is what is stored of a group besides its id and state: the part an approval binds (identity and interval) and the name.
type GroupBody struct {
	Name     string   `json:"name"`
	Interval Duration `json:"interval"`
	Identity string   `json:"identity"`
}

// GroupRow is a stored group.
type GroupRow struct {
	ID          string
	Tenant      string
	Body        GroupBody
	Approved    *GroupBody // the last approved identity and interval; nil until a person approved the group
	State       string
	PausedUntil time.Time
	PauseReason string
	Version     int
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// execer is a database or a transaction: the put functions run in either.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (d *db) putGroup(ctx context.Context, g *GroupRow, prev int, insert bool) error {
	return putGroupX(ctx, d, g, prev, insert)
}

func putGroupX(ctx context.Context, d execer, g *GroupRow, prev int, insert bool) error {
	body, _ := json.Marshal(g.Body)
	appr := ""
	if g.Approved != nil {
		b, _ := json.Marshal(g.Approved)
		appr = string(b)
	}
	if insert {
		_, err := d.ExecContext(ctx, `INSERT INTO al_group (tenant,id,name,body,approved,state,paused_until,pause_reason,version,created_by,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			g.Tenant, g.ID, g.Body.Name, string(body), appr, g.State, ms(g.PausedUntil), g.PauseReason, g.Version, g.CreatedBy, ms(g.CreatedAt), ms(g.UpdatedAt))
		if isUnique(err) {
			return errTaken
		}
		return err
	}
	res, err := d.ExecContext(ctx, `UPDATE al_group SET name=?,body=?,approved=?,state=?,paused_until=?,pause_reason=?,version=?,updated_at=? WHERE tenant=? AND id=? AND version=?`,
		g.Body.Name, string(body), appr, g.State, ms(g.PausedUntil), g.PauseReason, g.Version, ms(g.UpdatedAt), g.Tenant, g.ID, prev)
	if err != nil {
		if isUnique(err) {
			return errTaken
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errConflict
	}
	return nil
}

const gCols = `id,body,approved,state,paused_until,pause_reason,version,created_by,created_at,updated_at`

func scanGroup(tn string, r interface{ Scan(...any) error }) (*GroupRow, error) {
	var g GroupRow
	var body, appr string
	var pu, cr, up int64
	if err := r.Scan(&g.ID, &body, &appr, &g.State, &pu, &g.PauseReason, &g.Version, &g.CreatedBy, &cr, &up); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	g.Tenant, g.PausedUntil, g.CreatedAt, g.UpdatedAt = tn, fromMS(pu), fromMS(cr), fromMS(up)
	_ = json.Unmarshal([]byte(body), &g.Body)
	if appr != "" {
		var a GroupBody
		if json.Unmarshal([]byte(appr), &a) == nil {
			g.Approved = &a
		}
	}
	return &g, nil
}

func (d *db) group(ctx context.Context, tn, id string) (*GroupRow, error) {
	return scanGroup(tn, d.QueryRowContext(ctx, `SELECT `+gCols+` FROM al_group WHERE tenant=? AND id=?`, tn, id))
}

func (d *db) groups(ctx context.Context, tn string) ([]*GroupRow, error) {
	rows, err := d.QueryContext(ctx, `SELECT `+gCols+` FROM al_group WHERE tenant=? ORDER BY name`, tn)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*GroupRow
	for rows.Next() {
		g, err := scanGroup(tn, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// groupJob is the id of the evaluation job made for a group ("" when none was made).
func (d *db) groupJob(ctx context.Context, tn, id string) (string, error) {
	var j string
	err := d.QueryRowContext(ctx, `SELECT job_id FROM al_group_job WHERE tenant=? AND grp=?`, tn, id).Scan(&j)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return j, err
}

func (d *db) putGroupJob(ctx context.Context, tn, id, job string, at time.Time) error {
	_, err := d.ExecContext(ctx, `INSERT INTO al_group_job (tenant, grp, job_id, updated_at) VALUES (?,?,?,?) ON CONFLICT (tenant, grp) DO UPDATE SET job_id=excluded.job_id, updated_at=excluded.updated_at`, tn, id, job, at.Unix())
	return err
}

func (d *db) deleteGroup(ctx context.Context, tn, id string) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{`DELETE FROM al_instance WHERE tenant=? AND rule IN (SELECT id FROM al_rule WHERE tenant=? AND grp=?)`} {
		if _, err := tx.ExecContext(ctx, q, tn, tn, id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM al_group_job WHERE tenant=? AND grp=?`, tn, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM al_rule WHERE tenant=? AND grp=?`, tn, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM al_group WHERE tenant=? AND id=?`, tn, id); err != nil {
		return err
	}
	return tx.Commit()
}

// ---- rules ----

// RuleRow is a stored rule: the current text, and the text of the last approval, which is what the evaluator runs.
type RuleRow struct {
	Tenant    string
	Body      Rule
	Approved  *Rule
	State     string
	CreatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (d *db) putRule(ctx context.Context, r *RuleRow, prev int, insert bool) error {
	return putRuleX(ctx, d, r, prev, insert)
}

func putRuleX(ctx context.Context, d execer, r *RuleRow, prev int, insert bool) error {
	body, _ := json.Marshal(r.Body)
	appr := ""
	if r.Approved != nil {
		b, _ := json.Marshal(r.Approved)
		appr = string(b)
	}
	if insert {
		_, err := d.ExecContext(ctx, `INSERT INTO al_rule (tenant,id,grp,name,body,approved,state,version,created_by,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			r.Tenant, r.Body.ID, r.Body.Group, r.Body.Name, string(body), appr, r.State, r.Body.Version, r.CreatedBy, ms(r.CreatedAt), ms(r.UpdatedAt))
		return err
	}
	res, err := d.ExecContext(ctx, `UPDATE al_rule SET name=?,body=?,approved=?,state=?,version=?,updated_at=? WHERE tenant=? AND id=? AND version=?`,
		r.Body.Name, string(body), appr, r.State, r.Body.Version, ms(r.UpdatedAt), r.Tenant, r.Body.ID, prev)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errConflict
	}
	return nil
}

const rCols = `body,approved,state,created_by,created_at,updated_at`

func scanRule(tn string, r interface{ Scan(...any) error }) (*RuleRow, error) {
	var x RuleRow
	var body, appr string
	var cr, up int64
	if err := r.Scan(&body, &appr, &x.State, &x.CreatedBy, &cr, &up); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errNotFound
		}
		return nil, err
	}
	x.Tenant, x.CreatedAt, x.UpdatedAt = tn, fromMS(cr), fromMS(up)
	_ = json.Unmarshal([]byte(body), &x.Body)
	x.Body.State = x.State
	if appr != "" {
		var a Rule
		if json.Unmarshal([]byte(appr), &a) == nil {
			x.Approved = &a
		}
	}
	return &x, nil
}

func (d *db) rule(ctx context.Context, tn, id string) (*RuleRow, error) {
	return scanRule(tn, d.QueryRowContext(ctx, `SELECT `+rCols+` FROM al_rule WHERE tenant=? AND id=?`, tn, id))
}

func (d *db) rules(ctx context.Context, tn, group string) ([]*RuleRow, error) {
	return rulesQ(ctx, d, tn, group)
}

func txRules(ctx context.Context, tx *sql.Tx, tn, group string) ([]*RuleRow, error) {
	return rulesQ(ctx, tx, tn, group)
}

const (
	qRulesAll     = `SELECT ` + rCols + ` FROM al_rule WHERE tenant=? ORDER BY name,id`
	qRulesInGroup = `SELECT ` + rCols + ` FROM al_rule WHERE tenant=? AND grp=? ORDER BY name,id`
)

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func rulesQ(ctx context.Context, d queryer, tn, group string) ([]*RuleRow, error) {
	// two fixed statements, never built from input: the scanner cannot mistake the group filter for string building (X34.2e-1)
	var rows *sql.Rows
	var err error
	if group != "" {
		rows, err = d.QueryContext(ctx, qRulesInGroup, tn, group)
	} else {
		rows, err = d.QueryContext(ctx, qRulesAll, tn)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*RuleRow
	for rows.Next() {
		x, err := scanRule(tn, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (d *db) countRules(ctx context.Context, tn string) (int, error) {
	var n int
	err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM al_rule WHERE tenant=?`, tn).Scan(&n)
	return n, err
}

func (d *db) deleteRule(ctx context.Context, tn, id string) error {
	if _, err := d.ExecContext(ctx, `DELETE FROM al_instance WHERE tenant=? AND rule=?`, tn, id); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM al_rule WHERE tenant=? AND id=?`, tn, id)
	return err
}

// ---- instances ----

func (d *db) instances(ctx context.Context, tn, rule string) ([]Instance, error) {
	rows, err := d.QueryContext(ctx, `SELECT rule,fp,labels,state,since,pending_since,clear_since,nodata_rounds,ack_by,ack_at,ack_note FROM al_instance WHERE tenant=? AND rule=? ORDER BY fp`, tn, rule)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Instance
	for rows.Next() {
		var x Instance
		var lb, st, by, note string
		var since, ps, cs, at int64
		if err := rows.Scan(&x.Rule, &x.Fingerprint, &lb, &st, &since, &ps, &cs, &x.NoDataRounds, &by, &at, &note); err != nil {
			return nil, err
		}
		x.State, x.Since, x.PendingSince, x.ClearSince = State(st), fromMS(since), fromMS(ps), fromMS(cs)
		_ = json.Unmarshal([]byte(lb), &x.Labels)
		if by != "" {
			x.Ack = &Ack{By: by, At: fromMS(at), Note: note}
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// firingChunk is how many rule ids one query binds: well under the variable limit of every SQLite build (999 in the oldest).
const firingChunk = 500

// firingInstancesOf reads the firing instances of the given rules of a tenant, newest first (by `since`, then rule and fingerprint), at most max rows
// (the caller asks for one more than it shows). The rule ids are bound parameters, sent in chunks; each chunk keeps its newest max rows and the chunks
// are merged, so the cut falls on the newest rows of everything the caller may read (R103-01). No ids, no rows.
// uncheckedRules counts the active rules among `rules` whose last check failed (an instance in the error state). The chunks are disjoint, so the sums add up.
func (d *db) uncheckedRules(ctx context.Context, tn string, rules []string) (int, error) {
	total := 0
	for lo := 0; lo < len(rules); lo += firingChunk {
		hi := min(lo+firingChunk, len(rules))
		args := make([]any, 0, hi-lo+2)
		args = append(args, tn, string(StateError))
		for _, r := range rules[lo:hi] {
			args = append(args, r)
		}
		var n int
		q := `SELECT COUNT(DISTINCT i.rule) FROM al_instance i JOIN al_rule r ON r.tenant=i.tenant AND r.id=i.rule WHERE i.tenant=? AND i.state=? AND r.state='active' AND i.rule IN (?` + strings.Repeat(",?", hi-lo-1) + `)`
		if err := d.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

func (d *db) firingInstancesOf(ctx context.Context, tn string, rules []string, max int) ([]Instance, error) {
	var out []Instance
	for lo := 0; lo < len(rules); lo += firingChunk {
		hi := min(lo+firingChunk, len(rules))
		args := make([]any, 0, hi-lo+3)
		args = append(args, tn, string(StateFiring))
		for _, r := range rules[lo:hi] {
			args = append(args, r)
		}
		args = append(args, max)
		q := `SELECT rule,fp,since FROM al_instance WHERE tenant=? AND state=? AND rule IN (?` + strings.Repeat(",?", hi-lo-1) + `) ORDER BY since DESC,rule,fp LIMIT ?`
		rows, err := d.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var x Instance
			var since int64
			if err := rows.Scan(&x.Rule, &x.Fingerprint, &since); err != nil {
				rows.Close()
				return nil, err
			}
			x.State, x.Since = StateFiring, fromMS(since)
			out = append(out, x)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	if len(rules) > firingChunk { // several chunks: merge them into one newest-first list and cut it
		sort.SliceStable(out, func(i, j int) bool {
			a, b := out[i], out[j]
			if !a.Since.Equal(b.Since) {
				return a.Since.After(b.Since)
			}
			if a.Rule != b.Rule {
				return a.Rule < b.Rule
			}
			return a.Fingerprint < b.Fingerprint
		})
		if len(out) > max {
			out = out[:max]
		}
	}
	return out, nil
}

func putInstance(ctx context.Context, tx *sql.Tx, tn string, x Instance, seen time.Time) error {
	lb, _ := json.Marshal(x.Labels)
	by, at, note := "", int64(0), ""
	if x.Ack != nil && (x.State == StateFiring || x.State == StateResolving) {
		by, at, note = x.Ack.By, ms(x.Ack.At), x.Ack.Note
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO al_instance (tenant,rule,fp,labels,state,since,pending_since,clear_since,nodata_rounds,ack_by,ack_at,ack_note,last_seen) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant,rule,fp) DO UPDATE SET labels=excluded.labels,state=excluded.state,since=excluded.since,pending_since=excluded.pending_since,clear_since=excluded.clear_since,
		nodata_rounds=excluded.nodata_rounds,ack_by=excluded.ack_by,ack_at=excluded.ack_at,ack_note=excluded.ack_note,last_seen=excluded.last_seen`,
		tn, x.Rule, x.Fingerprint, string(lb), string(x.State), ms(x.Since), ms(x.PendingSince), ms(x.ClearSince), x.NoDataRounds, by, at, note, ms(seen))
	return err
}

// ---- history ----

// Event is one row of the history. Values and label values are not in it (they are in the sample, which a reader sees only with `query`).
type Event struct {
	ID          string    `json:"id"`
	Rule        string    `json:"rule"`
	RuleVersion int       `json:"ruleVersion"`
	Fingerprint string    `json:"fingerprint"`
	From        State     `json:"from"`
	To          State     `json:"to"`
	At          time.Time `json:"at"`
	ValueClass  string    `json:"valueClass"`
	EvalID      string    `json:"evalId,omitempty"`
	SilenceIDs  []string  `json:"silenceIds,omitempty"`
	RouteID     string    `json:"routeId,omitempty"`
	Hash        string    `json:"hash"`
	// Sample is filled only for a reader who may query the rule's datasource now; Masked says a value exists that this reader may not see.
	Sample *Sample `json:"sample,omitempty"`
	Masked bool    `json:"masked,omitempty"`
}

// Sample is the value and the labels of one event.
type Sample struct {
	Value  float64           `json:"value"`
	Labels map[string]string `json:"labels"`
}

func hashHex(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:%s|", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// appendEvent adds a row to the chain of the tenant (each row's hash covers the previous one, like the audit chain) and its sample.
func appendEvent(ctx context.Context, tx *sql.Tx, tn string, e Event, value float64, labels map[string]string) (string, error) {
	var prev string
	err := tx.QueryRowContext(ctx, `SELECT hash FROM al_event WHERE tenant=? ORDER BY seq DESC LIMIT 1`, tn).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	lb, _ := json.Marshal(labels)
	vh := hashHex(fmt.Sprintf("%v", value))
	lh := hashHex(string(lb))
	sil, _ := json.Marshal(e.SilenceIDs)
	h := hashHex(prev, e.ID, tn, e.Rule, fmt.Sprint(e.RuleVersion), e.Fingerprint, string(e.From), string(e.To), fmt.Sprint(ms(e.At)), e.ValueClass, vh, lh, e.EvalID, string(sil), e.RouteID)
	if _, err := tx.ExecContext(ctx, `INSERT INTO al_event (id,tenant,rule,rule_version,fp,from_state,to_state,at,value_class,value_hash,labels_hash,eval_id,silence_ids,route_id,prev_hash,hash) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, tn, e.Rule, e.RuleVersion, e.Fingerprint, string(e.From), string(e.To), ms(e.At), e.ValueClass, vh, lh, e.EvalID, string(sil), e.RouteID, prev, h); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO al_sample (event_id,tenant,at,value,labels) VALUES (?,?,?,?,?)`, e.ID, tn, ms(e.At), value, string(lb)); err != nil {
		return "", err
	}
	return h, nil
}

func (d *db) events(ctx context.Context, tn, rule string, limit int, withSamples bool) ([]Event, error) {
	rows, err := d.QueryContext(ctx, `SELECT e.id,e.rule,e.rule_version,e.fp,e.from_state,e.to_state,e.at,e.value_class,e.eval_id,e.silence_ids,e.route_id,e.hash,s.value,s.labels
		FROM al_event e LEFT JOIN al_sample s ON s.event_id=e.id WHERE e.tenant=? AND e.rule=? ORDER BY e.seq DESC LIMIT ?`, tn, rule, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var from, to, sil string
		var at int64
		var val sql.NullFloat64
		var lb sql.NullString
		if err := rows.Scan(&e.ID, &e.Rule, &e.RuleVersion, &e.Fingerprint, &from, &to, &at, &e.ValueClass, &e.EvalID, &sil, &e.RouteID, &e.Hash, &val, &lb); err != nil {
			return nil, err
		}
		e.From, e.To, e.At = State(from), State(to), fromMS(at)
		_ = json.Unmarshal([]byte(sil), &e.SilenceIDs)
		if val.Valid {
			if withSamples {
				s := &Sample{Value: val.Float64, Labels: map[string]string{}}
				_ = json.Unmarshal([]byte(lb.String), &s.Labels)
				e.Sample = s
			} else {
				e.Masked = true
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// verifyChain recomputes the chain of a tenant and returns the first sequence number that does not match (0: intact).
func (d *db) verifyChain(ctx context.Context, tn string) (int64, error) {
	rows, err := d.QueryContext(ctx, `SELECT seq,id,rule,rule_version,fp,from_state,to_state,at,value_class,value_hash,labels_hash,eval_id,silence_ids,route_id,prev_hash,hash FROM al_event WHERE tenant=? ORDER BY seq`, tn)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	prev, first := "", true
	for rows.Next() {
		var seq int64
		var id, rule, fp, from, to, vc, vh, lh, ev, sil, route, ph, h string
		var rv int
		var at int64
		if err := rows.Scan(&seq, &id, &rule, &rv, &fp, &from, &to, &at, &vc, &vh, &lh, &ev, &sil, &route, &ph, &h); err != nil {
			return 0, err
		}
		if !first && ph != prev { // the first remaining row after a retention sweep starts the chain
			return seq, nil
		}
		want := hashHex(ph, id, tn, rule, fmt.Sprint(rv), fp, from, to, fmt.Sprint(at), vc, vh, lh, ev, sil, route)
		if want != h {
			return seq, nil
		}
		prev, first = h, false
	}
	return 0, rows.Err()
}

// sweep removes samples older than the retention first and events second (ALERTING 5), and instances that were absent for a day and are
// back to normal.
func (d *db) sweep(ctx context.Context, tn string, now time.Time, days int) error {
	cut := ms(now.Add(-time.Duration(days) * 24 * time.Hour))
	if _, err := d.ExecContext(ctx, `DELETE FROM al_sample WHERE tenant=? AND at<?`, tn, cut); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM al_event WHERE tenant=? AND at<?`, tn, cut); err != nil {
		return err
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM al_outbox WHERE tenant=? AND done_at>0 AND done_at<?`, tn, ms(now.Add(-7*24*time.Hour))); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `DELETE FROM al_instance WHERE tenant=? AND state IN ('normal','resolved','nodata','error') AND last_seen<?`, tn, ms(now.Add(-24*time.Hour)))
	return err
}
