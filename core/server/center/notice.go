package center

import (
	"context"
	"time"
)

// Notices of center events (X34.4d). The center tells people through the notification core and nothing else: it holds no channel, address or
// secret. A notice names the extension and version (both checked at submit) and a link to the center page; a reason, a publisher name or a
// contact never enters it. The notice is queued after the change has been committed and audited; a failure to queue never undoes or blocks it.

// Notice is one event for the people who care about it.
type Notice struct {
	Key      string         // the same event is the same message
	Template string         // a template of the closed set of the notification core
	Vars     map[string]any // extension, version, link
	Contact  string         // the publisher's contact: used only if the channel's own allowlist already names it
	Admins   bool           // an event for the administrators (a submission waiting) rather than for one publisher
}

// Notifier receives the notices (notify.Service.Notice behind a small adapter in cmd/nebula).
type Notifier interface {
	Notice(ctx context.Context, tn string, n Notice)
}

// tell queues a notice for a publisher event. pubID may be empty (no contact).
func (s *Service) tell(ctx context.Context, tn, key, template, ext, version, pubID string, admins bool) {
	if s.o.Notifier == nil {
		return
	}
	var contact string
	if pubID != "" {
		_ = s.db.QueryRowContext(ctx, `SELECT contact FROM publishers WHERE tenant=? AND id=?`, tn, pubID).Scan(&contact)
	}
	vars := map[string]any{"link": "/center"}
	if ext != "" {
		vars["extension"], vars["version"] = ext, version
	}
	func() {
		defer func() { _ = recover() }() // a notifier must never take the center down
		nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.o.Notifier.Notice(nctx, tn, Notice{Key: key, Template: template, Vars: vars, Contact: contact, Admins: admins})
	}()
}
