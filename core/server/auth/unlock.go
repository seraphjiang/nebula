package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// UnlockResult says what an unlock cleared (or, for a dry run, would clear).
type UnlockResult struct {
	DryRun       bool `json:"dryRun"`
	SignInLocked bool `json:"signInLocked"` // a sign-in lock was holding for the person's name
	StepUpLocked bool `json:"stepUpLocked"` // the person's confirmation was locked
}

// UnlockUser clears the sign-in lock and wrong-password count of the person's sign-in name and their confirmation counter (R158-03). Five wrong
// anonymous tries lock a name for the lock time, whoever sends them, so a sole administrator can be kept out; this is the way back in, for an
// administrator session (the caller has already required the session and the step-up). The actor must hold what the person holds (the rule of
// every change to a person, R58-02), a person of another tenant is not found, and the audit row is written before anything is cleared, naming the
// person's opaque id and what was locked. dry runs every check and clears nothing.
func (s *Service) UnlockUser(ctx context.Context, actor tenant.Principal, id string, dry bool) (UnlockResult, error) {
	out := UnlockResult{DryRun: dry}
	u, err := s.userByID(ctx, actor.TenantID, id)
	if err != nil {
		return out, err
	}
	if u == nil {
		return out, apierr.NotFound("no such user", "")
	}
	detail := map[string]any{"user": id}
	err = s.mutate(ctx, actor, "access.user.unlock", "user/"+id, detail, dry, true, func(tx *sql.Tx) error {
		cur, err := scanUser(tx.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE tenant_id=? AND id=?`, actor.TenantID, id), actor.TenantID)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.NotFound("no such user", "")
		}
		if err != nil {
			return err
		}
		if err := s.holdsTargetQ(ctx, tx, actor, cur); err != nil {
			return err
		}
		now := s.unix()
		var until int64
		if err := tx.QueryRowContext(ctx, `SELECT locked_until FROM login_failures WHERE tenant_id=? AND username=?`, actor.TenantID, cur.Username).Scan(&until); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out.SignInLocked = until > now
		until = 0
		if err := tx.QueryRowContext(ctx, `SELECT locked_until FROM stepup_failures WHERE tenant_id=? AND user_id=?`, actor.TenantID, id).Scan(&until); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		out.StepUpLocked = until > now
		detail["signInLocked"], detail["stepUpLocked"] = out.SignInLocked, out.StepUpLocked
		if _, err := tx.ExecContext(ctx, `DELETE FROM login_failures WHERE tenant_id=? AND username=?`, actor.TenantID, cur.Username); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM stepup_failures WHERE tenant_id=? AND user_id=?`, actor.TenantID, id)
		return err
	})
	return out, err
}

// ErrNoSuchUser is UnlockOffline for a name that is not a person of the workspace.
var ErrNoSuchUser = errors.New("no such user in this workspace")

// UnlockOffline is the operator's way back in (`nebula auth unlock <username>`, R158-03): it runs on the server host against the data directory,
// not through the API, so it needs no session. It clears the sign-in lock and count of the name and the confirmation counter of the person, in
// one transaction. record is called first, with the person's opaque id and what was locked, and writes the audit row; when it fails nothing is
// cleared (no audit row, no unlock). The database is never created here: a directory without auth.db is an error.
func UnlockOffline(ctx context.Context, db *sql.DB, tenantID, username string, now time.Time, record func(userID string, signInLocked, stepUpLocked bool) error) (UnlockResult, error) {
	var out UnlockResult
	username = strings.ToLower(strings.TrimSpace(username))
	// BEGIN IMMEDIATE: the write lock is taken at once, so a running server's sign-in cannot make the later delete fail on a stale snapshot
	conn, err := db.Conn(ctx)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return out, err
	}
	done := false
	defer func() {
		if !done {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), `ROLLBACK`)
		}
	}()
	tx := conn
	var id string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM users WHERE tenant_id=? AND username=?`, tenantID, username).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return out, ErrNoSuchUser
	} else if err != nil {
		return out, err
	}
	var until int64
	if err := tx.QueryRowContext(ctx, `SELECT locked_until FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, username).Scan(&until); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.SignInLocked = until > now.Unix()
	until = 0
	if err := tx.QueryRowContext(ctx, `SELECT locked_until FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, id).Scan(&until); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	out.StepUpLocked = until > now.Unix()
	if err := record(id, out.SignInLocked, out.StepUpLocked); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM login_failures WHERE tenant_id=? AND username=?`, tenantID, username); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM stepup_failures WHERE tenant_id=? AND user_id=?`, tenantID, id); err != nil {
		return out, err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return out, err
	}
	done = true
	return out, nil
}

// MarkLocks sets SignInLockedUntil on the users the actor may manage (the same hold rule as the unlock route) whose sign-in lock has not expired.
// The lock row is the one sign-in itself reads; the tenant is the actor's, so another workspace's lock is never looked at.
func (s *Service) MarkLocks(ctx context.Context, actor tenant.Principal, users []*User) error {
	now := s.unix()
	rows, err := s.db.QueryContext(ctx, `SELECT username, locked_until FROM login_failures WHERE tenant_id=? AND locked_until>?`, actor.TenantID, now)
	if err != nil {
		return err
	}
	locked := map[string]int64{}
	for rows.Next() {
		var n string
		var u int64
		if err := rows.Scan(&n, &u); err != nil {
			rows.Close()
			return err
		}
		locked[n] = u
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, u := range users {
		until, ok := locked[u.Username]
		if !ok {
			continue
		}
		if err := s.holdsTargetQ(ctx, s.db, actor, u); err != nil {
			continue // not a person this administrator may manage: the lock is not shown
		}
		u.SignInLockedUntil = time.Unix(until, 0).UTC().Format(time.RFC3339)
	}
	return nil
}
