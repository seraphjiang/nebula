package agent

import (
	"context"
	"errors"
	"testing"
)

// R142-02: only the security-relevant kinds are mirrored, and a failing mirror fails the gating write (model_egress) without losing the local row.
func TestAuditMirror(t *testing.T) {
	var got []string
	fail := false
	s, err := New("", Config{AuditMirror: func(_ context.Context, tn, u, sess, kind string, d map[string]any) error {
		got = append(got, kind)
		if fail {
			return errors.New("down")
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := s.cfg.Now()
	for _, k := range []string{"model_call", "tool_call", "session_created", "run_cancel_requested", "model_egress", "provider_key_set", "mcp_proxy", "session_deleted"} {
		if err := s.db.auditErr(ctx, now, "t", "u", "s", k, map[string]any{"a": 1}); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"model_egress", "provider_key_set", "mcp_proxy", "session_deleted"}; len(got) != 4 || got[3] != want[3] {
		t.Fatalf("mirrored kinds %v", got)
	}
	fail = true
	if err := s.db.auditErr(ctx, now, "t", "u", "s", "model_egress", nil); err == nil {
		t.Fatal("a failing mirror did not fail the gating write")
	}
	es, _ := s.Audit(ctx, "t")
	if len(es) != 9 {
		t.Fatalf("local rows %d", len(es))
	}
}
