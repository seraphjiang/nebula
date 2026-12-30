//go:build !windows

package main

import (
	"errors"
	"testing"

	"nebula.dev/nebula/core/server/audit"
)

// R156-01: servers share the data directory lock; an offline writing command needs it exclusively and is refused while any server holds it; a
// server is not started while such a command runs.
func TestDataDirLockServersShareAndTheOfflineCommandIsExclusive(t *testing.T) {
	dir := t.TempDir()
	a, err := lockDataDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := lockDataDir(dir, false)
	if err != nil {
		t.Fatalf("a second server is refused: %v", err)
	}
	if _, err := lockDataDir(dir, true); !errors.Is(err, errServerRunning) {
		t.Fatalf("exclusive while servers run: %v", err)
	}
	a.Close()
	if _, err := lockDataDir(dir, true); !errors.Is(err, errServerRunning) {
		t.Fatalf("exclusive while one server still runs: %v", err)
	}
	b.Close()
	x, err := lockDataDir(dir, true)
	if err != nil {
		t.Fatalf("exclusive on a free directory: %v", err)
	}
	if _, err := lockDataDir(dir, false); err == nil {
		t.Fatal("a server started while the offline command runs")
	}
	x.Close()
	if c, err := lockDataDir(dir, true); err != nil { // released: nothing stale
		t.Fatal(err)
	} else {
		c.Close()
	}
}

func TestAKeyThatCannotBeReadDegradesHealthWithoutAnyBreak(t *testing.T) {
	l, err := audit.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	old := currentAudit
	currentAudit = l
	defer func() { currentAudit = old }()
	if auditChainBroken() {
		t.Fatal("a fresh log is degraded")
	}
	l.SetRowKeyError(errors.New("vault"))
	if !auditChainBroken() {
		t.Fatal("an unreadable row key does not degrade health")
	}
}
