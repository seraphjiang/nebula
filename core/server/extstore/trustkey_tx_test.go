package extstore

import (
	"context"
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
	if err := h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center x"); err != nil {
		t.Fatal(err)
	}
	tx.Rollback()
	if n := trustedCount(t, h, pk.ID.String()); n != 0 {
		t.Fatalf("a rolled back install left the key trusted (%d)", n)
	}
	tx, _ = h.svc.db.BeginTx(ctx, nil)
	if err := h.svc.addTrustedKeyTx(ctx, tx, "A", "alice", pk, "center x"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := trustedCount(t, h, pk.ID.String()); n != 1 {
		t.Fatalf("committed key not trusted (%d)", n)
	}
}
