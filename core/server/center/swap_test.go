package center

import (
	"os"
	"sync"
	"testing"
)

// R92-01: a late swap of an older serial must not point `current` back at an older tree (a revocation would disappear from the served index).
func TestSwapNeverGoesBackToAnOlderSerial(t *testing.T) {
	e, _, _ := versionsEnv(t)
	if _, err := e.s.Revoke(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "leaked token in the bundle"}); err != nil {
		t.Fatal(err)
	}
	cur := e.index().Serial
	if cur < 2 {
		t.Fatalf("serial %d", cur)
	}
	if err := e.s.swap("T", cur-1); err != nil {
		t.Fatalf("a stale swap is a no-op, not an error: %v", err)
	}
	if got := e.index(); got.Serial != cur || len(got.Revoked) != 1 {
		t.Fatalf("served serial %d with %d revocations after a stale swap, want %d with 1", got.Serial, len(got.Revoked), cur)
	}
	if err := e.s.swap("T", cur); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.Readlink(e.s.TreeDir("T")); got == "" {
		t.Fatal("current is not a link")
	}
}

// Concurrent swaps of different serials end on the highest one.
func TestConcurrentSwapsEndOnTheHighestSerial(t *testing.T) {
	e, _, _ := versionsEnv(t)
	cur := e.index().Serial
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = e.s.swap("T", cur-int64(i%2)) }()
	}
	wg.Wait()
	if got := e.index().Serial; got != cur {
		t.Fatalf("served serial %d, want %d", got, cur)
	}
}
