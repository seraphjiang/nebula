//go:build !windows

package audit

import (
	"context"
	"errors"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// R159-03 and R160-01: a process that holds the checkpoint file lock (a command stopped in the middle of an append) must not slow audit writes at all.
// The request path takes the lock without waiting; a busy lock keeps the newest head, the row stays, and the head is written by the next write or by
// the delivery worker. How long a head has waited is LateFor; /healthz and a notice use it.

func holdLock(t *testing.T, path string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	rel := func() { once.Do(func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }) }
	t.Cleanup(rel)
	return rel
}

func TestAHeldCheckpointLockNeverMakesARequestWait(t *testing.T) {
	e := newChain(t, 1) // a checkpoint at every row
	e.fill(2)
	release := holdLock(t, e.file)
	before, _ := os.ReadFile(e.file)
	var wg sync.WaitGroup
	slowest := make(chan time.Duration, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var worst time.Duration
			for i := 0; i < 10; i++ {
				start := time.Now()
				if err := e.l.Record(context.Background(), Entry{Action: "a.b", Target: "t", Tenant: "A", Actor: "u"}); err != nil {
					t.Error(err)
				}
				worst = max(worst, time.Since(start))
			}
			slowest <- worst
		}()
	}
	wg.Wait()
	close(slowest)
	for w := range slowest {
		if w > time.Second { // 80 rows behind a held lock: the old bounded wait was 5 s each time it was tried
			t.Fatalf("a request waited %v behind the checkpoint lock", w)
		}
	}
	after, _ := os.ReadFile(e.file)
	if string(before) != string(after) {
		t.Fatal("a checkpoint was written through a held lock")
	}
	if e.l.anchor.Status().Failures != 1 {
		t.Fatalf("the episode must be counted once: %+v", e.l.anchor.Status())
	}
	release()
	e.fill(1) // the next write finds the lock free and writes the newest head
	if got, _ := os.ReadFile(e.file); len(got) <= len(before) {
		t.Fatal("the kept head was not written once the lock was free")
	}
	if e.l.anchor.LateFor() != 0 {
		t.Fatal("still late after the head was written")
	}
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("check = %+v", r)
	}
}

func TestLatenessIsMeasuredFromTheFirstFailureAndEndsWithTheWrite(t *testing.T) {
	e := newChain(t, 1)
	clk := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	e.l.anchor.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clk }
	adv := func(d time.Duration) { mu.Lock(); clk = clk.Add(d); mu.Unlock() }
	e.fill(1)
	if e.l.CheckpointLate(time.Minute) || e.l.anchor.LateFor() != 0 {
		t.Fatal("late with nothing waiting")
	}
	release := holdLock(t, e.file)
	e.fill(1)
	adv(90 * time.Second)
	e.fill(1) // a later failure does not restart the clock
	if got := e.l.anchor.LateFor(); got != 90*time.Second {
		t.Fatalf("LateFor = %v, want 1m30s from the first failure", got)
	}
	if e.l.CheckpointLate(2 * time.Minute) {
		t.Fatal("late before the threshold")
	}
	adv(40 * time.Second)
	if !e.l.CheckpointLate(2 * time.Minute) {
		t.Fatal("not late after the threshold")
	}
	if e.l.CheckpointLate(0) {
		t.Fatal("a zero threshold turns it off")
	}
	release()
	e.l.anchor.retryPending()
	if e.l.CheckpointLate(time.Nanosecond) || e.l.anchor.LateFor() != 0 {
		t.Fatal("late after the lock was free and the head written")
	}
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("check = %+v", r)
	}
}

// The worker writes the kept head by itself once the lock is free, without another audit row.
func TestTheWorkerWritesTheKeptHeadWhenTheLockIsFree(t *testing.T) {
	old := workerTick
	workerTick = 20 * time.Millisecond
	defer func() { workerTick = old }()
	e := newChain(t, 1)
	e.fill(1)
	release := holdLock(t, e.file)
	before, _ := os.ReadFile(e.file)
	e.fill(1)
	release()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, _ := os.ReadFile(e.file); len(got) > len(before) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the worker did not write the kept head")
}

// The retry itself never waits either: a worker tick behind a held lock returns at once and keeps the head.
func TestARetryBehindAHeldLockReturnsAtOnce(t *testing.T) {
	e := newChain(t, 1)
	e.fill(1)
	release := holdLock(t, e.file)
	defer release()
	e.fill(1)
	start := time.Now()
	e.l.anchor.retryPending()
	if time.Since(start) > time.Second {
		t.Fatal("the retry waited for the lock")
	}
	if e.l.anchor.LateFor() < 0 || e.l.anchor.pending == nil {
		t.Fatal("the head was dropped")
	}
	if err := e.l.anchor.Write(1, "h"); !errors.Is(err, ErrCheckpointLocked) {
		t.Fatalf("%v", err)
	}
}

// At shutdown nothing waits behind the last checkpoint, so it waits for the lock a bounded time and then gives up with the head kept in the rows.
func TestShutdownWaitsABoundedTimeForTheLock(t *testing.T) {
	old := shutdownLockWait
	shutdownLockWait = 50 * time.Millisecond
	defer func() { shutdownLockWait = old }()
	e := newChain(t, 100)
	e.fill(3)
	if err := os.WriteFile(e.file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdLock(t, e.file)
	defer release()
	start := time.Now()
	if err := e.l.Close(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < shutdownLockWait || d > 3*time.Second {
		t.Fatalf("Close took %v", d)
	}
}

// The default threshold (audit.checkpoint_late_after, 2m) by the injected clock, with no real wait: a head that has waited 1m59s is not late, 2m01s is.
func TestTheDefaultLateThresholdByTheInjectedClock(t *testing.T) {
	if DefaultLateAfter != 2*time.Minute {
		t.Fatalf("the default is %v; docs and CONFIG.md say 2m", DefaultLateAfter)
	}
	e := newChain(t, 1)
	clk := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	e.l.anchor.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return clk }
	adv := func(d time.Duration) { mu.Lock(); clk = clk.Add(d); mu.Unlock() }
	e.l.SetLateAfter(func() time.Duration { return DefaultLateAfter })
	e.fill(1)
	release := holdLock(t, e.file)
	defer release()
	e.fill(1)
	if e.l.CheckpointIsLate() {
		t.Fatal("late at once")
	}
	adv(DefaultLateAfter - time.Second)
	if e.l.CheckpointIsLate() {
		t.Fatal("late at 1m59s")
	}
	adv(2 * time.Second)
	if !e.l.CheckpointIsLate() {
		t.Fatal("not late at 2m01s")
	}
}
