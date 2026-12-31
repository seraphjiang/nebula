// Package audit is the append-only audit log. It has its own SQLite database (store.OpenModuleDB "audit").
// Rows can only be inserted: triggers abort UPDATE and DELETE, and each row carries a hash chained to the
// previous one so removal or edits by anyone with raw file access are detectable with Verify.
// Tenant comes from the request context; queries only ever return the caller's tenant.
package audit

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"nebula.dev/nebula/core/server/corr"
	"strconv"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

const SystemTenant = "_system"

var migrations = []string{`
CREATE TABLE audit_events (
  seq        INTEGER PRIMARY KEY AUTOINCREMENT,
  ts         TEXT NOT NULL,
  tenant     TEXT NOT NULL,
  actor      TEXT NOT NULL,
  request_id TEXT NOT NULL,
  action     TEXT NOT NULL,
  target     TEXT NOT NULL,
  outcome    TEXT NOT NULL,
  detail     TEXT NOT NULL,
  prev_hash  TEXT NOT NULL,
  hash       TEXT NOT NULL
);
CREATE INDEX audit_tenant_seq ON audit_events (tenant, seq);
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit_events BEGIN SELECT RAISE(ABORT, 'audit log is append-only'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit_events BEGIN SELECT RAISE(ABORT, 'audit log is append-only'); END;
`, `
-- R154-02: from the first row that has one, a row names the last checkpoint written before it ("<line number>:<MAC>") inside its own hash. Rows
-- from before this migration keep ''. The hash of such a row is the same as it always was (hashRow adds the field only when it is not empty).
ALTER TABLE audit_events ADD COLUMN cp_ref TEXT NOT NULL DEFAULT '';
`, `
-- R155-01: hv is the hash scheme of a row (0: the unkeyed SHA-256 every earlier row has, 1: HMAC-SHA-256 with a key held in the vault) and kid names
-- the key that made it, so a rotated key never invalidates an old row. Existing rows keep hv 0 and their hashes; nothing is rewritten.
ALTER TABLE audit_events ADD COLUMN hv INTEGER NOT NULL DEFAULT 0;
ALTER TABLE audit_events ADD COLUMN kid TEXT NOT NULL DEFAULT '';
`}

// Event is one audit record as returned by the API.
type Event struct {
	Seq       int64           `json:"seq"`
	Time      time.Time       `json:"time"`
	Tenant    string          `json:"tenant"`
	Actor     string          `json:"actor"`
	RequestID string          `json:"requestId"`
	Action    string          `json:"action"`
	Target    string          `json:"target"`
	Outcome   string          `json:"outcome"` // ok, denied, failed
	Detail    json.RawMessage `json:"detail"`
}

// Entry is what callers record. Tenant and actor default to the principal in ctx.
type Entry struct {
	Action    string
	Target    string
	Outcome   string
	RequestID string // defaults to the id carried by WithRequestID
	Detail    map[string]any
	// Tenant and Actor override the principal in ctx. Only system code (background revocation sync
	// recording which tenants are affected) should set them.
	Tenant, Actor string
}

type reqKey struct{}

// WithRequestID carries the HTTP request id to code that records audit events.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, reqKey{}, id)
}

type Filter struct {
	Action, Target, Actor string
	Since, Until          time.Time
	Cursor                string
	Limit                 int
}

type Page struct {
	Items      []Event `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

type Log struct {
	db  *sql.DB
	mu  sync.Mutex
	now func() time.Time

	anchor    *Anchor // checkpoints (chain.go); nil when there is none
	rowKeys   *RowKeys
	sealGet   func(ctx context.Context) (*Head, error) // the head sealed in the vault (nil when there is no vault)
	stMu      sync.Mutex
	last      Result                                                 // the last check, for the state word and the notices
	onCheck   func(ctx context.Context, r Result, becameBroken bool) // guarded by stMu
	lateAfter func() time.Duration                                   // guarded by stMu
	rowKeyErr error                                                  // why the row key could not be read at start (guarded by stMu)
}

func Open(dir string) (*Log, error) {
	db, err := store.OpenModuleDB(dir, "audit", migrations)
	if err != nil {
		return nil, err
	}
	return &Log{db: db, now: time.Now}, nil
}

// Close writes a last checkpoint (when the chain is not known to be broken: a broken head is never anchored) and closes the database.
func (l *Log) Close() error {
	if l.anchor != nil {
		if l.State().State != StateBroken {
			l.mu.Lock()
			var seq int64
			var h string
			if l.db.QueryRow(`SELECT seq, hash FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&seq, &h) == nil {
				_ = l.anchor.WriteWait(seq, h, shutdownLockWait)
			}
			l.mu.Unlock()
		}
		l.anchor.Stop()
	}
	return l.db.Close()
}

// Detach closes the database without a last checkpoint. A command that is not the server (`nebula auth unlock`) uses it: the running server owns
// the checkpoint file, and a line written from this process's start-up view of the file is what forked the chain (p69a).
func (l *Log) Detach() error {
	if l.anchor != nil {
		l.anchor.Stop()
	}
	return l.db.Close()
}

func hashRow(prev string, e Event, detail string) string { return hashRowRef(prev, e, detail, "") }

// hashRowRef is hashRow with the checkpoint reference of the row (R154-02). An empty reference hashes exactly as before the reference existed.
func hashRowRef(prev string, e Event, detail, ref string) string {
	h := sha256.New()
	fields := []string{prev, strconv.FormatInt(e.Seq, 10), e.Time.UTC().Format(time.RFC3339Nano), e.Tenant, e.Actor, e.RequestID, e.Action, e.Target, e.Outcome, detail}
	if ref != "" {
		fields = append(fields, ref)
	}
	for _, f := range fields {
		fmt.Fprintf(h, "%d:%s|", len(f), f)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Record appends an event. The tenant is taken from ctx (SystemTenant when there is no principal, for
// background work such as revocation sync). Audit failures are returned: callers decide whether the
// guarded action may proceed without a record (admin actions should not).
func (l *Log) Record(ctx context.Context, en Entry) error {
	tn, actor := SystemTenant, "system"
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		tn, actor = p.TenantID, p.UserID
		if p.ExtID != "" { // X32.2c: the call was made by a sandboxed extension with its own token, not by the person's session
			d := make(map[string]any, len(en.Detail)+1)
			for k, v := range en.Detail {
				d[k] = v
			}
			d["via"] = map[string]any{"extension": p.ExtID, "token": p.TokenID}
			en.Detail = d
		}
	}
	if en.Tenant != "" {
		tn = en.Tenant
	}
	if en.Actor != "" {
		actor = en.Actor
	}
	ci := corr.From(ctx)
	if en.RequestID == "" {
		en.RequestID, _ = ctx.Value(reqKey{}).(string)
	}
	if en.RequestID == "" {
		en.RequestID = ci.RequestID
	}
	if ci.Correlation != "" { // X43.2: the id of the user action that caused the event, inside the hashed detail
		if _, has := en.Detail["correlationId"]; !has {
			d := make(map[string]any, len(en.Detail)+1)
			for k, v := range en.Detail {
				d[k] = v
			}
			d["correlationId"] = ci.Correlation
			en.Detail = d
		}
	}
	if en.Outcome == "" {
		en.Outcome = "ok"
	}
	detail := []byte("{}")
	if len(en.Detail) > 0 {
		var err error
		if detail, err = json.Marshal(en.Detail); err != nil {
			return err
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// BEGIN IMMEDIATE takes the write lock before the last row is read, so a second process writing the same database (the command line next to
	// a running server) waits its turn (busy timeout) instead of reading the same last row and failing at the insert.
	tx, err := l.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer tx.Close()
	if _, err := tx.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = tx.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()
	var prev string
	var seq, lastHV int64
	err = tx.QueryRowContext(ctx, `SELECT seq, hash, hv FROM audit_events ORDER BY seq DESC LIMIT 1`).Scan(&seq, &prev, &lastHV)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hv, kid := int64(0), ""
	if k := l.rowKeys; k != nil && k.Current != "" {
		hv, kid = 1, k.Current
	} else if lastHV > 0 {
		// The log is keyed and its key cannot be read now: an unkeyed row after a keyed one would read as a downgrade, and anyone could
		// forge it. Refuse rather than weaken the log (R155-01).
		return errors.New("the audit row key is not available: the audit log is keyed and will not take an unkeyed row")
	}
	ev := Event{Seq: seq + 1, Time: l.now().UTC(), Tenant: tn, Actor: actor, RequestID: en.RequestID, Action: en.Action, Target: en.Target, Outcome: en.Outcome}
	ref := ""
	if l.anchor != nil {
		ref = l.anchor.Ref() // the last checkpoint written before this row, inside its hash (R154-02)
	}
	rowHash, err := l.rowHash(hv, kid, prev, ev, string(detail), ref)
	if err != nil {
		return err
	}
	// AUTOINCREMENT never reuses numbers, but deleting is impossible anyway, so seq+1 is the next rowid.
	_, err = tx.ExecContext(ctx, `INSERT INTO audit_events (seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash, cp_ref, hv, kid) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ev.Seq, ev.Time.Format(time.RFC3339Nano), tn, actor, ev.RequestID, ev.Action, ev.Target, ev.Outcome, string(detail), prev, rowHash, ref, hv, kid)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true
	if a := l.anchor; a != nil && a.Every > 0 && ev.Seq%a.Every == 0 && l.State().State != StateBroken {
		if err := a.Write(ev.Seq, rowHash); err != nil { // the row is written; a checkpoint that failed is reported, never undone
			a.Log.Error("audit checkpoint not written", "err", err)
		}
	}
	return nil
}

// Query returns the calling tenant's events, newest first. Cursor is the seq of the last item seen.
func (l *Log) Query(ctx context.Context, f Filter) (Page, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return Page{}, apierr.Unauthorized("no authenticated principal")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	q := `SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail FROM audit_events WHERE tenant = ?`
	args := []any{tn}
	add := func(cond string, v any) { q += " AND " + cond; args = append(args, v) }
	if f.Action != "" {
		add("action = ?", f.Action)
	}
	if f.Target != "" {
		add("target = ?", f.Target)
	}
	if f.Actor != "" {
		add("actor = ?", f.Actor)
	}
	if !f.Since.IsZero() {
		add("ts >= ?", f.Since.UTC().Format(time.RFC3339Nano))
	}
	if !f.Until.IsZero() {
		add("ts < ?", f.Until.UTC().Format(time.RFC3339Nano))
	}
	if f.Cursor != "" {
		c, err := strconv.ParseInt(f.Cursor, 10, 64)
		if err != nil || c <= 0 {
			return Page{}, apierr.Validation("cursor is not valid", "Use the nextCursor value from the previous page.")
		}
		add("seq < ?", c)
	}
	q += ` ORDER BY seq DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := l.db.QueryContext(ctx, q, args...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	page := Page{Items: []Event{}}
	for rows.Next() {
		var e Event
		var ts, detail string
		if err := rows.Scan(&e.Seq, &ts, &e.Tenant, &e.Actor, &e.RequestID, &e.Action, &e.Target, &e.Outcome, &detail); err != nil {
			return Page{}, err
		}
		e.Time, _ = time.Parse(time.RFC3339Nano, ts)
		e.Detail = json.RawMessage(detail)
		if len(page.Items) == limit {
			next := strconv.FormatInt(page.Items[len(page.Items)-1].Seq, 10)
			page.NextCursor = &next
			break
		}
		page.Items = append(page.Items, e)
	}
	return page, rows.Err()
}

// Verify walks the whole chain and returns the first inconsistency (operators and tests; not exposed over HTTP).
func (l *Log) Verify(ctx context.Context) error {
	rows, err := l.db.QueryContext(ctx, `SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash, cp_ref, hv, kid FROM audit_events ORDER BY seq`)
	if err != nil {
		return err
	}
	defer rows.Close()
	prev, expect := "", int64(1)
	for rows.Next() {
		var e Event
		var ts, detail, ph, h, ref, kid string
		var hv int64
		if err := rows.Scan(&e.Seq, &ts, &e.Tenant, &e.Actor, &e.RequestID, &e.Action, &e.Target, &e.Outcome, &detail, &ph, &h, &ref, &hv, &kid); err != nil {
			return err
		}
		e.Time, _ = time.Parse(time.RFC3339Nano, ts)
		if want, herr := l.rowHash(hv, kid, prev, e, detail, ref); herr != nil || e.Seq != expect || ph != prev || want != h {
			return fmt.Errorf("audit chain broken at seq %d", e.Seq)
		}
		prev, expect = h, expect+1
	}
	return rows.Err()
}

// rowHash is the hash of a row under its scheme: 0 the unkeyed SHA-256 of every row before R155-01, 1 an HMAC with the key named kid.
func (l *Log) rowHash(hv int64, kid, prev string, e Event, detail, ref string) (string, error) {
	return rowHashWith(l.rowKeys, hv, kid, prev, e, detail, ref)
}

func rowHashWith(k *RowKeys, hv int64, kid, prev string, e Event, detail, ref string) (string, error) {
	switch hv {
	case 0:
		return hashRowRef(prev, e, detail, ref), nil
	case 1:
		key, ok := k.Key(kid)
		if !ok {
			return "", errNoRowKey
		}
		return hashRowKeyed(key, kid, prev, e, detail, ref), nil
	}
	return "", fmt.Errorf("unknown hash scheme %d", hv)
}
