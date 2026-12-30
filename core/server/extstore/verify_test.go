package extstore

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
)

// p65a (R154-03): the verify route runs one check for the instance and answers every workspace from it, never with a 429.

type vclock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *vclock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *vclock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newTestVerifier(res audit.Result, delay chan struct{}) (*verifier, *vclock, *int32) {
	var n int32
	clk := &vclock{t: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)}
	v := &verifier{now: clk.now}
	v.check = func(ctx context.Context) (audit.Result, error) {
		atomic.AddInt32(&n, 1)
		if delay != nil {
			select {
			case <-delay:
			case <-ctx.Done():
				return audit.Result{}, ctx.Err()
			}
		}
		r := res
		r.At = clk.now()
		return r, nil
	}
	return v, clk, &n
}

func body(t *testing.T, v *verifier, tn string, fresh bool) map[string]any {
	t.Helper()
	out, err := v.answer(context.Background(), tn, fresh)
	if err != nil {
		t.Fatalf("%s fresh=%v: %v", tn, fresh, err)
	}
	return out.(map[string]any)
}

func TestTenParallelCallersInTwoWorkspacesRunOneCheck(t *testing.T) {
	gate := make(chan struct{})
	bad := audit.Result{State: audit.StateBroken, Kind: "row_changed", Reason: "row 7 was changed after it was written", BadSeq: 7, BadOwner: "A", Rows: 99, HeadSeq: 99, HeadHash: "deadbeef"}
	v, _, n := newTestVerifier(bad, gate)
	var wg sync.WaitGroup
	got := make([]map[string]any, 10)
	tns := make([]string, 10)
	for i := range got {
		tns[i] = []string{"A", "B"}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := v.answer(context.Background(), tns[i], i%3 == 0)
			if err != nil {
				t.Errorf("caller %d: %v", i, err)
				return
			}
			got[i] = out.(map[string]any)
		}()
	}
	time.Sleep(100 * time.Millisecond) // all ten are waiting on the one running check
	close(gate)
	wg.Wait()
	if *n != 1 {
		t.Fatalf("checks run: %d", *n)
	}
	for i, g := range got {
		if g == nil {
			continue
		}
		if g["state"] != "broken" || g["kind"] != "row_changed" {
			t.Errorf("caller %d: %v", i, g)
		}
		switch tns[i] {
		case "A":
			if g["firstBadSeq"] != int64(7) || g["reason"] != "row 7 was changed after it was written" {
				t.Errorf("the owner does not get its row: %v", g)
			}
		case "B":
			if _, has := g["firstBadSeq"]; has || g["elsewhere"] != true || g["reason"] != verifyKinds["row_changed"] {
				t.Errorf("another workspace sees A's row detail: %v", g)
			}
		}
		for _, k := range []string{"rowsChecked", "headSeq", "headHash", "head", "rows"} {
			if _, has := g[k]; has {
				t.Errorf("the answer carries %q", k)
			}
		}
	}
}

func TestFreshWithinThirtySecondsIsCachedAndAfterThatRunsAgain(t *testing.T) {
	v, clk, n := newTestVerifier(audit.Result{State: audit.StateOK}, nil)
	first := body(t, v, "A", false)
	if first["cached"] != false || *n != 1 {
		t.Fatalf("first: %v %d", first, *n)
	}
	clk.add(10 * time.Second)
	for _, tn := range []string{"A", "B"} {
		b := body(t, v, tn, true)
		if b["cached"] != true || b["checkedAt"] != first["checkedAt"] || *n != 1 {
			t.Fatalf("fresh within 30 s: %v checks %d", b, *n)
		}
	}
	clk.add(21 * time.Second) // 31 s after the check
	b := body(t, v, "A", true)
	if b["cached"] != false || *n != 2 {
		t.Fatalf("after 30 s: %v checks %d", b, *n)
	}
	// B asks fresh right after A's fresh check: the cache is 0 s old, so it is answered from it
	if b2 := body(t, v, "B", true); b2["cached"] != true || *n != 2 {
		t.Fatalf("B: %v checks %d", b2, *n)
	}
	// a request without fresh takes a result up to five minutes old, and a new check after that
	clk.add(4 * time.Minute)
	if b3 := body(t, v, "B", false); b3["cached"] != true || *n != 2 {
		t.Fatalf("not fresh, 4 min: %v %d", b3, *n)
	}
	clk.add(2 * time.Minute)
	if b4 := body(t, v, "B", false); b4["cached"] != false || *n != 3 {
		t.Fatalf("not fresh, 6 min: %v %d", b4, *n)
	}
}

func TestAWorkspaceCannotForceChecksFasterThanEveryThirtySeconds(t *testing.T) {
	v, clk, n := newTestVerifier(audit.Result{State: audit.StateOK}, nil)
	body(t, v, "A", true)
	for i := 0; i < 5; i++ {
		clk.add(31 * time.Second)
		body(t, v, "B", false) // keeps the cache fresh enough for the not-fresh path only up to 5 minutes: no new check
	}
	if *n != 1 {
		t.Fatalf("not-fresh callers started checks: %d", *n)
	}
	// A asks fresh each 31 s: a check each time is allowed (the instance minimum is the same 30 s); never faster
	for i := 0; i < 3; i++ {
		clk.add(31 * time.Second)
		body(t, v, "A", true)
		body(t, v, "A", true) // the second in the same instant is cached
	}
	if *n != 4 {
		t.Fatalf("checks: %d", *n)
	}
}

func TestNothingAnswers429AndAFailedCheckIsNotCached(t *testing.T) {
	var calls int32
	clk := &vclock{t: time.Now()}
	v := &verifier{now: clk.now}
	v.check = func(ctx context.Context) (audit.Result, error) {
		if atomic.AddInt32(&calls, 1) == 1 {
			return audit.Result{}, errors.New("disk")
		}
		return audit.Result{State: audit.StateOK, At: clk.now()}, nil
	}
	_, err := v.answer(context.Background(), "A", false)
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Status != 500 {
		t.Fatalf("a failed check: %v", err)
	}
	for i := 0; i < 20; i++ {
		out, err := v.answer(context.Background(), "A", i%2 == 0)
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if out.(map[string]any)["state"] != "ok" {
			t.Fatal(out)
		}
	}
	if calls != 2 {
		t.Fatalf("checks: %d", calls)
	}
}

func TestACallerThatLeavesDoesNotCancelTheCheckForTheOthers(t *testing.T) {
	gate := make(chan struct{})
	v, _, n := newTestVerifier(audit.Result{State: audit.StateOK}, gate)
	ctx, cancel := context.WithCancel(context.Background())
	starter := make(chan error, 1)
	go func() { _, err := v.answer(ctx, "A", false); starter <- err }()
	time.Sleep(50 * time.Millisecond)
	other := make(chan map[string]any, 1)
	go func() { out, _ := v.answer(context.Background(), "B", false); m, _ := out.(map[string]any); other <- m }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	close(gate)
	<-starter
	if m := <-other; m == nil || m["state"] != "ok" || *n != 1 {
		t.Fatalf("%v %d", m, *n)
	}
}
