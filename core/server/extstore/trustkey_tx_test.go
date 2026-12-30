package extstore

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/sign"
)

func trustedCount(t *testing.T, h *harness, keyID string) int {
	t.Helper()
	var n int
	if err := h.svc.db.QueryRow(`SELECT COUNT(*) FROM trust_keys WHERE tenant='A' AND key_id=?`, keyID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R92-05: a confirmed signer key joins the trusted set in the transaction of the install or the approval; when that transaction does not
// commit, the key is not trusted.
func TestConfirmedKeyIsTrustedOnlyWhenTheTransactionCommits(t *testing.T) {
	h := newHarness(t)
	_, pk, _ := sign.GenerateKey()
	ctx := context.Background()
	tx, err := h.svc.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center x", nil); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	if n := trustedCount(t, h, pk.ID.String()); n != 0 {
		t.Fatalf("a rolled back install left the key trusted (%d)", n)
	}
	tx, _ = h.svc.db.BeginTx(ctx, nil)
	if err := h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center x", nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := trustedCount(t, h, pk.ID.String()); n != 1 {
		t.Fatalf("committed key not trusted (%d)", n)
	}
}

// R93-09: approving an update whose signer key was confirmed at staging also trusts that key for every source of the workspace. The approval
// view says so before the administrator approves, and the audit row names the scope.
func TestApprovalViewAndAuditSayTheKeyIsTrustedForAllSources(t *testing.T) {
	h := newHarness(t)
	h.pub.release("1.0.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/store/extensions/"+ext+"/install", "adm-a", map[string]any{"version": "1.0.0", "grantPermissions": []string{"kv"}}); r.Status != 201 {
		t.Fatal(r.Raw)
	}
	h.pub.release("1.1.0", []string{"kv"}, &h.key)
	if r := h.do("POST", "/v1/extensions/"+ext+"/update", "adm-a", map[string]any{}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	_, pk, _ := sign.GenerateKey()
	if _, err := h.svc.db.Exec(`UPDATE versions SET pending_key = ? WHERE tenant='A' AND ext_id=? AND status='pending'`, pk.File(), ext); err != nil {
		t.Fatal(err)
	}
	r := h.do("GET", "/v1/extensions/"+ext+"/versions", "adm-a", nil)
	if r.Status != 200 || sub(r.Body, "pending")["trustsKey"] != pk.ID.String() {
		t.Fatalf("the approval view does not name the key it will trust: %s", r.Raw)
	}
	if sub(r.Body, "active")["trustsKey"] != nil {
		t.Fatalf("an active version names a key: %s", r.Raw)
	}
	if r := h.do("POST", "/v1/extensions/"+ext+"/update/approve", "adm-a", map[string]any{"version": "1.1.0"}); r.Status != 200 {
		t.Fatal(r.Raw)
	}
	rows := h.audit("store.trust.add")
	if len(rows) == 0 || !strings.Contains(fmt.Sprint(rows[0].Detail), "all sources") {
		t.Fatalf("the audit row does not name the scope: %+v", rows)
	}
}
