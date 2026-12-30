package agent

import (
	"context"
	"net/http"

	"nebula.dev/nebula/core/server/apierr"
)

// auditStrict writes an audit row that a change must not go without (R146-02): provider key set and delete, MCP server put and delete, the
// resolution of an approval. When the row, or its copy in the platform audit log, cannot be written the caller makes no change and answers 503.
func (s *Service) auditStrict(ctx context.Context, tenantID, userID, sessionID, kind string, detail map[string]any) error {
	if err := s.db.auditErr(ctx, s.cfg.Now(), tenantID, userID, sessionID, kind, detail); err != nil {
		s.log.Error("agent audit write failed; the change was refused", "kind", kind, "tenant", tenantID, "err", err)
		return apierr.New(http.StatusServiceUnavailable, "audit_unavailable", "the change was not made because it could not be recorded in the audit log", "Retry shortly; if it persists the audit store needs attention.")
	}
	return nil
}
