package agent

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// Conversations are personal data that holds prompts, tool results (query rows, schema) and approvals (R143-02, R143-03). They end three ways:
// the owner or an administrator deletes the session (DELETE /v1/agent/sessions/{id}), the retention sweep deletes sessions that have been quiet for
// longer than Config.SessionRetention, and removing the person erases all of theirs (EraseUser). Deleting a session deletes its messages and its
// approvals with it (foreign keys cascade). The audit rows stay: they hold the session id, kinds, digests and counts, never message text, and the
// table is append-only and hash chained.

// deleteSession serves DELETE /v1/agent/sessions/{id}: the owner, or an administrator of the tenant. Anyone else gets 404.
func (s *Service) deleteSession(ctx context.Context, r *httpapi.Request) (any, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, apierr.Unauthorized("missing or invalid credentials")
	}
	id := r.Path["id"]
	var owner string
	err := s.db.sql.QueryRowContext(ctx, `SELECT user_id FROM sessions WHERE id=? AND tenant_id=?`, id, p.TenantID).Scan(&owner)
	if err != nil || owner != p.UserID && !p.HasScope("admin") {
		return nil, notFoundSession()
	}
	if r.DryRun {
		return nil, nil
	}
	s.stopRun(id)
	if _, err := s.db.sql.ExecContext(ctx, `DELETE FROM sessions WHERE id=? AND tenant_id=?`, id, p.TenantID); err != nil {
		return nil, err
	}
	s.db.audit(ctx, s.cfg.Now(), p.TenantID, p.UserID, id, "session_deleted", map[string]any{"owner": owner, "byOwner": owner == p.UserID})
	return nil, nil
}

// stopRun cancels the run of a session that is being deleted, so nothing writes into it afterwards.
func (s *Service) stopRun(id string) {
	s.mu.Lock()
	run := s.running[id]
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
}

// EraseUser deletes the sessions of a removed person with their messages and approvals (the erasure hook, S-029). A run in progress is cancelled
// first. Approval rows a person resolved in someone else's session do not exist (only the session owner resolves), so there is nothing else to find.
func (s *Service) EraseUser(ctx context.Context, tenantID, userID string) error {
	rows, err := s.db.sql.QueryContext(ctx, `SELECT id FROM sessions WHERE tenant_id=? AND user_id=?`, tenantID, userID)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		s.stopRun(id)
	}
	if _, err := s.db.sql.ExecContext(ctx, `DELETE FROM sessions WHERE tenant_id=? AND user_id=?`, tenantID, userID); err != nil {
		return err
	}
	if _, err := s.db.sql.ExecContext(ctx, `DELETE FROM approvals WHERE tenant_id=? AND user_id=?`, tenantID, userID); err != nil {
		return err
	}
	s.db.audit(context.WithoutCancel(ctx), s.cfg.Now(), tenantID, "system", "", "user_erased", map[string]any{"sessions": len(ids)})
	return nil
}

// CountUser is what EraseUser would delete, as a number (R150-01).
func (s *Service) CountUser(ctx context.Context, tenantID, userID string) (map[string]int, error) {
	var n int
	if err := s.db.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE tenant_id=? AND user_id=?`, tenantID, userID).Scan(&n); err != nil {
		return nil, err
	}
	return map[string]int{"agentConversations": n}, nil
}

// SweepRetention deletes the sessions (with messages and approvals) whose last activity, the newest message or the creation, is older than the
// retention (Config.SessionRetention; zero or less keeps them). It returns the number of sessions deleted. A run in progress is never swept.
func (s *Service) SweepRetention(ctx context.Context) (int64, error) {
	if s.cfg.SessionRetention == nil {
		return 0, nil
	}
	ret := s.cfg.SessionRetention()
	if ret <= 0 {
		return 0, nil
	}
	cut := ts(s.cfg.Now().Add(-ret))
	rows, err := s.db.sql.QueryContext(ctx, `SELECT id FROM sessions s WHERE created_at < ? AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.session_id = s.id AND m.created_at >= ?)`, cut, cut)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	var n int64
	for _, id := range ids {
		s.mu.Lock()
		_, busy := s.running[id]
		s.mu.Unlock()
		if busy {
			continue
		}
		res, err := s.db.sql.ExecContext(ctx, `DELETE FROM sessions WHERE id=?`, id)
		if err != nil {
			return n, err
		}
		c, _ := res.RowsAffected()
		n += c
	}
	if n > 0 {
		s.db.audit(context.WithoutCancel(ctx), s.cfg.Now(), "", "system", "", "retention_sweep", map[string]any{"sessions": n, "retentionHours": int(ret / time.Hour)})
	}
	return n, nil
}

// janitor runs SweepRetention every hour until Close.
func (s *Service) janitor(stop <-chan struct{}) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if _, err := s.SweepRetention(context.Background()); err != nil {
				s.log.Warn("agent: retention sweep failed", "err", err)
			}
		}
	}
}
