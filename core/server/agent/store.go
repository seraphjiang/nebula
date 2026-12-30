package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

var migrations = []string{`
CREATE TABLE sessions (
  id TEXT PRIMARY KEY,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  created_at TEXT NOT NULL,
  context TEXT NOT NULL DEFAULT '{}',
  tokens_used INTEGER NOT NULL DEFAULT 0,
  allowed_tools TEXT NOT NULL DEFAULT '[]'
);
CREATE INDEX sessions_owner ON sessions(tenant_id, user_id);
CREATE TABLE messages (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  tenant_id TEXT NOT NULL,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX messages_session ON messages(session_id, seq);
CREATE TABLE approvals (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  tool_call_id TEXT NOT NULL,
  tool TEXT NOT NULL,
  input TEXT NOT NULL,
  diff TEXT,
  status TEXT NOT NULL,            -- pending | approved | denied | expired | cancelled
  scope TEXT NOT NULL DEFAULT 'once',
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL,
  resolved_at TEXT,
  resolved_by TEXT
);
CREATE INDEX approvals_session ON approvals(session_id, status);
CREATE TABLE audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  ts TEXT NOT NULL,
  tenant_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  session_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  detail TEXT NOT NULL
);
CREATE INDEX audit_tenant ON audit(tenant_id, id);
CREATE TABLE mcp_servers (
  tenant_id TEXT NOT NULL,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  token_env TEXT NOT NULL DEFAULT '',
  approval TEXT NOT NULL DEFAULT 'always',
  enabled INTEGER NOT NULL DEFAULT 1,
  tool_allowlist TEXT NOT NULL DEFAULT '[]',
  updated_at TEXT NOT NULL,
  PRIMARY KEY (tenant_id, name)
);
`, `
-- R47-04: the audit table is append-only and hash chained (hash = sha256(prev_hash | row fields)).
ALTER TABLE audit ADD COLUMN prev_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE audit ADD COLUMN hash TEXT NOT NULL DEFAULT '';
CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
CREATE TRIGGER audit_no_delete BEFORE DELETE ON audit BEGIN SELECT RAISE(ABORT, 'audit is append-only'); END;
`, `
-- M6.2: tools the permissioned proxy may call, per server. Default empty: deny.
ALTER TABLE mcp_servers ADD COLUMN proxy_tools TEXT NOT NULL DEFAULT '[]';
`, `
-- R110-02: a random key per workspace for the keyed digest of proxy call arguments in audit rows.
CREATE TABLE audit_keys (
  tenant_id TEXT PRIMARY KEY,
  key BLOB NOT NULL
);
`}

// Migrations is exported for tests of the module database.
func Migrations() []string { return migrations }

var errNotFound = errors.New("agent: not found")

type db struct {
	sql *sql.DB
	// mirror, when set, receives the security-relevant rows (see mirroredKinds) after they are stored, so a tenant administrator reads them
	// in the platform audit log (R142-02). Its error fails an auditErr caller (model_egress), never an audit caller that ignores the result.
	mirror func(ctx context.Context, tenantID, userID, sessionID, kind string, detail map[string]any) error
	log    *slog.Logger
}

// mirroredKinds are the agent audit kinds copied to the platform audit log. model_call, tool_call, session_created and run_cancel_requested
// stay in agent.db only: they happen on every step of every run and carry no change of trust.
var mirroredKinds = map[string]bool{"model_egress": true, "provider_key_set": true, "provider_key_deleted": true, "approval_requested": true,
	"approval_resolved": true, "approval_expired": true, "approval_cancelled": true, "session_deleted": true, "mcp_server_put": true, "mcp_server_delete": true, AuditMcpProxy: true}

func newRandID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

type sessionRow struct {
	ID          string
	TenantID    string
	UserID      string
	CreatedAt   time.Time
	Context     json.RawMessage
	TokensUsed  int
	AllowedTool []string
}

func owner(ctx context.Context) (tenantID, userID string, err error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return "", "", tenant.ErrNoTenant
	}
	return p.TenantID, p.UserID, nil
}

func (d *db) createSession(ctx context.Context, id string, now time.Time, sctx json.RawMessage) (*sessionRow, error) {
	t, u, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	if len(sctx) == 0 {
		sctx = json.RawMessage("{}")
	}
	_, err = d.sql.ExecContext(ctx, `INSERT INTO sessions(id,tenant_id,user_id,created_at,context) VALUES(?,?,?,?,?)`, id, t, u, ts(now), string(sctx))
	if err != nil {
		return nil, err
	}
	return &sessionRow{ID: id, TenantID: t, UserID: u, CreatedAt: now, Context: sctx}, nil
}

// getSession returns the session only if it belongs to the caller's tenant AND user.
func (d *db) getSession(ctx context.Context, id string) (*sessionRow, error) {
	t, u, err := owner(ctx)
	if err != nil {
		return nil, err
	}
	var s sessionRow
	var created, c, allow string
	err = d.sql.QueryRowContext(ctx, `SELECT id,tenant_id,user_id,created_at,context,tokens_used,allowed_tools FROM sessions WHERE id=? AND tenant_id=? AND user_id=?`, id, t, u).
		Scan(&s.ID, &s.TenantID, &s.UserID, &created, &c, &s.TokensUsed, &allow)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	s.Context = json.RawMessage(c)
	_ = json.Unmarshal([]byte(allow), &s.AllowedTool)
	return &s, nil
}

func (d *db) addTokens(ctx context.Context, id, tenantID string, n int) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE sessions SET tokens_used = tokens_used + ? WHERE id=? AND tenant_id=?`, n, id, tenantID)
	return err
}

func (d *db) allowTool(ctx context.Context, s *sessionRow, tool string) error {
	for _, t := range s.AllowedTool {
		if t == tool {
			return nil
		}
	}
	s.AllowedTool = append(s.AllowedTool, tool)
	b, _ := json.Marshal(s.AllowedTool)
	_, err := d.sql.ExecContext(ctx, `UPDATE sessions SET allowed_tools=? WHERE id=? AND tenant_id=?`, string(b), s.ID, s.TenantID)
	return err
}

func (d *db) addMessage(ctx context.Context, s *sessionRow, m Msg, now time.Time) error {
	b, _ := json.Marshal(m)
	_, err := d.sql.ExecContext(ctx, `INSERT INTO messages(session_id,tenant_id,body,created_at) VALUES(?,?,?,?)`, s.ID, s.TenantID, string(b), ts(now))
	return err
}

func (d *db) messages(ctx context.Context, s *sessionRow) ([]Msg, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT body FROM messages WHERE session_id=? AND tenant_id=? ORDER BY seq`, s.ID, s.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Msg
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		var m Msg
		if json.Unmarshal([]byte(b), &m) == nil {
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

// audit appends one row to the hash chained, append-only audit table. Callers that gate an action on the row
// (model_egress) must use auditErr and refuse on error; the others ignore the result.
func (d *db) audit(ctx context.Context, now time.Time, tenantID, userID, sessionID, kind string, detail map[string]any) {
	if err := d.auditErr(ctx, now, tenantID, userID, sessionID, kind, detail); err != nil && d.log != nil {
		d.log.Error("agent audit row lost", "kind", kind, "session", sessionID, "tenant", tenantID, "err", err) // R146-02: never silent
	}
}

func (d *db) auditErr(ctx context.Context, now time.Time, tenantID, userID, sessionID, kind string, detail map[string]any) error {
	b, _ := json.Marshal(detail)
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var prev string
	if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit ORDER BY id DESC LIMIT 1`).Scan(&prev); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	t := ts(now)
	sum := sha256.Sum256([]byte(strings.Join([]string{prev, t, tenantID, userID, sessionID, kind, string(b)}, "\x1f")))
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit(ts,tenant_id,user_id,session_id,kind,detail,prev_hash,hash) VALUES(?,?,?,?,?,?,?,?)`,
		t, tenantID, userID, sessionID, kind, string(b), prev, hex.EncodeToString(sum[:])); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if d.mirror != nil && mirroredKinds[kind] {
		return d.mirror(ctx, tenantID, userID, sessionID, kind, detail)
	}
	return nil
}

// AuditEntry is one audit row (exported for tests and the future audit viewer).
type AuditEntry struct {
	TS      time.Time
	User    string
	Session string
	Kind    string
	Detail  map[string]any
}

func (d *db) auditList(ctx context.Context, tenantID string) ([]AuditEntry, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT ts,user_id,session_id,kind,detail FROM audit WHERE tenant_id=? ORDER BY id`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var t, det string
		if err := rows.Scan(&t, &e.User, &e.Session, &e.Kind, &det); err != nil {
			return nil, err
		}
		e.TS, _ = time.Parse(time.RFC3339Nano, t)
		_ = json.Unmarshal([]byte(det), &e.Detail)
		out = append(out, e)
	}
	return out, rows.Err()
}

type approvalRow struct {
	ID, SessionID, TenantID, UserID, ToolCallID, Tool string
	Input, Diff                                       json.RawMessage
	Status, Scope                                     string
	CreatedAt, ExpiresAt                              time.Time
}

func (d *db) createApproval(ctx context.Context, a *approvalRow) error {
	_, err := d.sql.ExecContext(ctx, `INSERT INTO approvals(id,session_id,tenant_id,user_id,tool_call_id,tool,input,diff,status,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,'pending',?,?)`,
		a.ID, a.SessionID, a.TenantID, a.UserID, a.ToolCallID, a.Tool, string(a.Input), nullStr(a.Diff), ts(a.CreatedAt), ts(a.ExpiresAt))
	return err
}

func nullStr(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return string(b)
}

const approvalCols = `id,session_id,tenant_id,user_id,tool_call_id,tool,input,diff,status,scope,created_at,expires_at`

func scanApproval(sc func(...any) error) (*approvalRow, error) {
	var a approvalRow
	var in string
	var diff sql.NullString
	var c, e string
	if err := sc(&a.ID, &a.SessionID, &a.TenantID, &a.UserID, &a.ToolCallID, &a.Tool, &in, &diff, &a.Status, &a.Scope, &c, &e); err != nil {
		return nil, err
	}
	a.Input = json.RawMessage(in)
	if diff.Valid {
		a.Diff = json.RawMessage(diff.String)
	}
	a.CreatedAt, _ = time.Parse(time.RFC3339Nano, c)
	a.ExpiresAt, _ = time.Parse(time.RFC3339Nano, e)
	return &a, nil
}

// getApproval is scoped by tenant, user and session, so another tenant or user cannot see or resolve it.
func (d *db) getApproval(ctx context.Context, s *sessionRow, id string) (*approvalRow, error) {
	a, err := scanApproval(d.sql.QueryRowContext(ctx, `SELECT `+approvalCols+` FROM approvals WHERE id=? AND session_id=? AND tenant_id=? AND user_id=?`, id, s.ID, s.TenantID, s.UserID).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	return a, err
}

// transitionApproval moves a pending approval to status; it reports whether this call made the change.
func (d *db) transitionApproval(ctx context.Context, id, tenantID, status, scope, by string, now time.Time) (bool, error) {
	r, err := d.sql.ExecContext(ctx, `UPDATE approvals SET status=?, scope=?, resolved_at=?, resolved_by=? WHERE id=? AND tenant_id=? AND status='pending'`,
		status, scope, ts(now), by, id, tenantID)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n == 1, nil
}

func (d *db) pendingApprovals(ctx context.Context, s *sessionRow) ([]*approvalRow, error) {
	rows, err := d.sql.QueryContext(ctx, `SELECT `+approvalCols+` FROM approvals WHERE session_id=? AND tenant_id=? AND status='pending' ORDER BY created_at`, s.ID, s.TenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*approvalRow
	for rows.Next() {
		a, err := scanApproval(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// expireStale marks approvals left pending by a previous process as expired: their runs are gone.
func (d *db) expireStale(ctx context.Context, now time.Time) error {
	_, err := d.sql.ExecContext(ctx, `UPDATE approvals SET status='expired', resolved_at=? WHERE status='pending'`, ts(now))
	return err
}

// auditKey returns the workspace's HMAC key for audit digests, creating it on first use.
func (d *db) auditKey(ctx context.Context, tenantID string) ([]byte, error) {
	var key []byte
	err := d.sql.QueryRowContext(ctx, `SELECT key FROM audit_keys WHERE tenant_id=?`, tenantID).Scan(&key)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	nk := make([]byte, 32)
	if _, err := rand.Read(nk); err != nil {
		return nil, err
	}
	if _, err := d.sql.ExecContext(ctx, `INSERT OR IGNORE INTO audit_keys(tenant_id,key) VALUES(?,?)`, tenantID, nk); err != nil {
		return nil, err
	}
	err = d.sql.QueryRowContext(ctx, `SELECT key FROM audit_keys WHERE tenant_id=?`, tenantID).Scan(&key)
	return key, err
}

// tokenEnvUsedByOther reports whether a server of another tenant names the same token variable (R110-01).
func (d *db) tokenEnvUsedByOther(ctx context.Context, tenantID, name string) (bool, error) {
	var n int
	err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM mcp_servers WHERE token_env=? AND tenant_id<>?`, name, tenantID).Scan(&n)
	return n > 0, err
}
