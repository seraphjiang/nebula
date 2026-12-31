package notify

import (
	"context"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/tenant"
)

// The admin notice inbox (p22-5). The four system notices (audit.chain_broken, store.source_unreachable, store.version_blocked,
// notify.channel_no_recipients) used to reach people only through notification channels, and a new workspace has none, so an administrator
// saw nothing in the product. Notice now also writes them here, always, in addition to the channels. The text is the template's with its checked
// variables, exactly what a channel message says: no address, no reason, no person name.

// InboxKinds are the notices that are kept in the inbox.
var InboxKinds = map[string]bool{"audit.chain_broken": true, "audit.row_key_unreadable": true, "audit.checkpoint_late": true, "store.source_unreachable": true, "store.version_blocked": true, "store.extension_not_loaded": true, "store.extension_id_long": true, "notify.channel_no_recipients": true}

const (
	inboxRetention = 90 * 24 * time.Hour // older rows are removed
	inboxMax       = 500                 // newest rows kept per workspace
)

// InboxItem is one notice as the API answers it.
type InboxItem struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Title    string    `json:"title"`
	Text     string    `json:"text"`
	Link     string    `json:"link"`
	Created  time.Time `json:"createdAt"`
	Read     bool      `json:"read"`
	Resolved bool      `json:"resolved"`
}

// InboxPage is the answer of GET /v1/notices.
type InboxPage struct {
	Items  []InboxItem `json:"items"`
	Unread int         `json:"unread"` // all unread notices of the workspace, not only the page
}

// writeInbox keeps a notice in the inbox. It never fails the event: a notice that cannot be written is dropped (the channels still get it).
func (s *Service) writeInbox(ctx context.Context, tn, key, template string, vars map[string]any) {
	tp, ok := Templates[template]
	if !ok || !InboxKinds[template] || CheckVars(template, vars) != nil {
		return
	}
	title, text := Fill(tp, vars)
	link, _ := vars["link"].(string)
	now := s.o.Now().UTC()
	// A repeat of an unread open incident is the same row. A repeat after the notice was resolved is a new incident: the row opens again, unread,
	// with the new time (R157-02). A repeat after the row was read opens it again too (R158-01): the notice was seen, so the repeat is news. Without this a second break of the same kind (the key carries no sequence for a missing or altered checkpoint)
	// was silent.
	_, err := s.db.ExecContext(ctx, `INSERT INTO nt_inbox (tenant,id,kind,title,text,link,key,created_at) VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT(tenant,key) DO UPDATE SET resolved=0, read_at=0, created_at=excluded.created_at, title=excluded.title, text=excluded.text, link=excluded.link
		WHERE nt_inbox.resolved=1 OR nt_inbox.read_at>0`,
		tn, newID("ni_"), template, title, text, link, key, ms(now))
	if err != nil {
		return
	}
	s.trimInbox(ctx, tn, now)
}

// trimInbox keeps the inbox of one workspace to inboxRetention and inboxMax rows without letting a flood of one kind push out a notice of
// another (R157-04: an administrator can make channel_no_recipients notices at will). Beyond inboxMax the rows go in this order: resolved or
// read rows, oldest first, then unread open rows, oldest first. The newest unread open row of each kind is never removed, so a kind that is
// rare stays visible however much of another kind comes.
func (s *Service) trimInbox(ctx context.Context, tn string, now time.Time) {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM nt_inbox WHERE tenant=? AND created_at<?`, tn, ms(now.Add(-inboxRetention)))
	_, _ = s.db.ExecContext(ctx, `DELETE FROM nt_inbox WHERE id IN (
		SELECT id FROM nt_inbox n WHERE tenant=?1
		  AND NOT (n.resolved=0 AND n.read_at=0 AND n.id=(SELECT m.id FROM nt_inbox m WHERE m.tenant=n.tenant AND m.kind=n.kind AND m.resolved=0 AND m.read_at=0 ORDER BY m.created_at DESC, m.id DESC LIMIT 1))
		ORDER BY CASE WHEN n.resolved=1 OR n.read_at>0 THEN 0 ELSE 1 END, n.created_at, n.id
		LIMIT MAX((SELECT COUNT(*) FROM nt_inbox WHERE tenant=?1)-?2, 0))`, tn, inboxMax)
}

// Inbox lists the calling workspace's notices, newest first, and how many are unread. Administrators only.
func (s *Service) Inbox(ctx context.Context, limit int) (InboxPage, error) {
	p, err := inboxAdmin(ctx)
	if err != nil {
		return InboxPage{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,title,text,link,created_at,read_at,resolved FROM nt_inbox WHERE tenant=? ORDER BY created_at DESC, id DESC LIMIT ?`, p.TenantID, limit)
	if err != nil {
		return InboxPage{}, err
	}
	defer rows.Close()
	out := InboxPage{Items: []InboxItem{}}
	for rows.Next() {
		var it InboxItem
		var created, read, res int64
		if err := rows.Scan(&it.ID, &it.Kind, &it.Title, &it.Text, &it.Link, &created, &read, &res); err != nil {
			return InboxPage{}, err
		}
		it.Created, it.Read, it.Resolved = fromMS(created), read > 0, res > 0
		out.Items = append(out.Items, it)
	}
	if err := rows.Err(); err != nil {
		return InboxPage{}, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nt_inbox WHERE tenant=? AND read_at=0`, p.TenantID).Scan(&out.Unread)
	return out, err
}

// MarkNoticeRead marks one notice of the calling workspace read (a notice of another workspace is not found).
func (s *Service) MarkNoticeRead(ctx context.Context, id string) error {
	p, err := inboxAdmin(ctx)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE nt_inbox SET read_at=CASE WHEN read_at=0 THEN ? ELSE read_at END WHERE tenant=? AND id=?`, ms(s.o.Now().UTC()), p.TenantID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return apierr.NotFound("no such notice", "List the notices with GET /v1/notices.")
	}
	return nil
}

// ResolveNotices marks the notices of one kind in a workspace resolved (the condition ended: the audit log checks sound again).
func (s *Service) ResolveNotices(ctx context.Context, tn, kind string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE nt_inbox SET resolved=1 WHERE tenant=? AND kind=? AND resolved=0`, tn, kind)
}

// ResolveNoticeKey marks the notice of one incident (its key, or with prefix every key that starts with it) of a workspace resolved: the incident
// ended (a source answers again, a block is lifted). Idempotent; a key that has no row is nothing.
func (s *Service) ResolveNoticeKey(ctx context.Context, tn, key string, prefix bool) {
	if prefix {
		s.resolveNoticePrefix(ctx, tn, key)
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE nt_inbox SET resolved=1 WHERE tenant=? AND key=? AND resolved=0`, tn, key)
}

// resolveNoticePrefix resolves every notice of a workspace whose key starts with prefix (the channel notices carry the channel version in the key).
func (s *Service) resolveNoticePrefix(ctx context.Context, tn, prefix string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE nt_inbox SET resolved=1 WHERE tenant=? AND substr(key,1,?)=? AND resolved=0`, tn, len(prefix), prefix)
}

func inboxAdmin(ctx context.Context) (tenant.Principal, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return p, apierr.Unauthorized("no authenticated principal")
	}
	if !p.HasScope("admin") {
		return p, apierr.Forbidden("admin_required", "this operation needs the admin scope", "Use a token or role with the admin scope.")
	}
	return p, nil
}
