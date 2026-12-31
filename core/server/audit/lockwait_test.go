//go:build !windows

package audit

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// R159-03: a process that holds the checkpoint file lock (a command stopped in the middle of an append) must not block audit writes for ever. The
// append waits lockWait, fails with ErrCheckpointLocked, the row stays, the head is kept and written when the lock is free, and the failure is counted.
func TestAHeldCheckpointLockCostsOneBoundedWaitAndTheHeadIsKept(t *testing.T) {
	old := lockWait
	lockWait = 80 * time.Millisecond
	defer func() { lockWait = old }()
	e := newChain(t, 1) // a checkpoint at every row
	e.fill(2)
	holder, err := os.OpenFile(e.file, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(e.file)
	start := time.Now()
	if err := e.l.Record(context.Background(), Entry{Action: "a.b", Target: "t", Tenant: "A", Actor: "u"}); err != nil {
		t.Fatalf("the row must stay written: %v", err)
	}
	if d := time.Since(start); d < lockWait || d > 3*time.Second {
		t.Fatalf("the wait was %v, want about %v", d, lockWait)
	}
	// the next rows do not wait again while the lock is still held
	start = time.Now()
	for i := 0; i < 5; i++ {
		if err := e.l.Record(context.Background(), Entry{Action: "a.b", Target: "t", Tenant: "A", Actor: "u"}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > lockWait*3 {
		t.Fatalf("five rows waited %v behind a held lock", d)
	}
	after, _ := os.ReadFile(e.file)
	if string(before) != string(after) {
		t.Fatal("a checkpoint was written through a held lock")
	}
	a := e.l.anchor
	if a.Status().Failures < 1 {
		t.Fatalf("the failure was not counted: %+v", a.Status())
	}
	if err := a.Write(1, "h"); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("Write inside the hold: %v", err)
	}
	// the lock is freed: the kept head is written on the next try, after the hold
	_ = syscall.Flock(int(holder.Fd()), syscall.LOCK_UN)
	a.mu.Lock()
	a.heldUntil = time.Time{}
	a.mu.Unlock()
	a.retryPending()
	got, _ := os.ReadFile(e.file)
	if len(got) <= len(before) {
		t.Fatal("the kept head was not written once the lock was free")
	}
	a.mu.Lock()
	still := a.pending
	a.mu.Unlock()
	if still != nil {
		t.Fatal("the head is still pending")
	}
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("check = %+v", r)
	}
}

// The worker writes the kept head by itself once the lock is free, without another audit row.
func TestTheWorkerWritesTheKeptHeadWhenTheLockIsFree(t *testing.T) {
	oldW, oldH, oldT := lockWait, lockHold, workerTick
	lockWait, lockHold, workerTick = 20*time.Millisecond, 0, 20*time.Millisecond
	defer func() { lockWait, lockHold, workerTick = oldW, oldH, oldT }()
	e := newChain(t, 1)
	e.fill(1)
	holder, err := os.OpenFile(e.file, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	_ = syscall.Flock(int(holder.Fd()), syscall.LOCK_EX)
	before, _ := os.ReadFile(e.file)
	e.fill(1)
	_ = syscall.Flock(int(holder.Fd()), syscall.LOCK_UN)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := os.ReadFile(e.file); len(got) > len(before) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the worker did not write the kept head")
}
