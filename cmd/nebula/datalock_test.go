//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
)

// X49.1: a server holds the data directory exclusively; a second one waits a bounded time and then refuses; the offline writing command needs the
// same lock and is refused while a server runs; the kernel drops the lock with the process, so nothing is ever stale.
func TestDataDirLockIsExclusiveForServersAndTheOfflineCommand(t *testing.T) {
	dir := t.TempDir()
	a, err := lockServerDir(dir, 0, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, dataLockName)); err != nil || strings.TrimSpace(string(b)) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("the lock file does not carry the process id: %q %v", b, err)
	}
	_, err = lockServerDir(dir, 0, time.Millisecond)
	var busy *dataDirBusy
	if !errors.Is(err, errServerRunning) || !errors.As(err, &busy) || busy.pid != os.Getpid() || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "another server is already running") {
		t.Fatalf("a second server on the directory: %v", err)
	}
	if _, err := lockDataDir(dir, true); !errors.Is(err, errServerRunning) {
		t.Fatalf("the offline command while a server runs: %v", err)
	}
	a.Close()
	x, err := lockDataDir(dir, true)
	if err != nil {
		t.Fatalf("the offline command on a free directory: %v", err)
	}
	if _, err := lockServerDir(dir, 0, time.Millisecond); err == nil {
		t.Fatal("a server started while the offline command runs")
	}
	x.Close()
	// a leftover file with a dead process id never blocks
	_ = os.WriteFile(filepath.Join(dir, dataLockName), []byte("999999\n"), 0o600)
	c, err := lockServerDir(dir, 0, time.Millisecond)
	if err != nil {
		t.Fatalf("a stale lock file blocked: %v", err)
	}
	c.Close()
}

// the wait is bounded and ends as soon as the holder lets go
func TestDataDirLockWaitIsBoundedAndEndsWhenTheHolderLetsGo(t *testing.T) {
	dir := t.TempDir()
	a, err := lockServerDir(dir, 0, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := lockServerDir(dir, 300*time.Millisecond, 10*time.Millisecond); !errors.Is(err, errServerRunning) || time.Since(start) < 300*time.Millisecond {
		t.Fatalf("the bounded wait: %v after %v", err, time.Since(start))
	}
	go func() { time.Sleep(150 * time.Millisecond); a.Close() }()
	start = time.Now()
	b, err := lockServerDir(dir, 5*time.Second, 10*time.Millisecond)
	if err != nil || time.Since(start) > 3*time.Second {
		t.Fatalf("the wait did not end at the release: %v after %v", err, time.Since(start))
	}
	b.Close()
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
