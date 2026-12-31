package audit

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"sync"
	"testing"
)

// p69a: the command line opens the same audit.db and checkpoint file as the running server. Two Log values over one directory stand for the two
// processes; the interleaving is forced by the order of the calls, not by timing.

func secondProcess(t *testing.T, e *chainEnv) *Log {
	t.Helper()
	b, err := Open(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	key, keyed := DeriveKey([]byte("a vault master key"))
	if err := b.SetAnchor(&Anchor{File: e.file, Key: key, Keyed: keyed, Every: 0, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestASecondWriterClosingDoesNotForkTheCheckpointChain(t *testing.T) {
	e := newChain(t, 3)
	e.fill(3) // the server wrote a checkpoint at seq 3
	b := secondProcess(t, e)
	if err := b.Record(context.Background(), Entry{Action: "cli.x", Target: "t", Tenant: "A", Actor: "cli"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil { // writes a final checkpoint from its own view of the file
		t.Fatal(err)
	}
	e.fill(3) // the server crosses the next boundary with its in-memory chain state from before
	if _, err := ReadCheckpoints(e.file, e.key); err != nil {
		t.Fatalf("the checkpoint chain forked: %v", err)
	}
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("check = %+v", r)
	}
}

func TestDetachWritesNoCheckpoint(t *testing.T) {
	e := newChain(t, 3)
	e.fill(3)
	before, _ := os.ReadFile(e.file)
	b := secondProcess(t, e)
	if err := b.Record(context.Background(), Entry{Action: "cli.x", Target: "t", Tenant: "A", Actor: "cli"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Detach(); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(e.file)
	if !bytes.Equal(before, after) {
		t.Fatal("a detached log wrote a checkpoint")
	}
}

func TestTwoWritersOnOneDatabaseNeverFailOrBreakTheChain(t *testing.T) {
	e := newChain(t, 5)
	b := secondProcess(t, e)
	defer b.Detach()
	var wg sync.WaitGroup
	errs := make(chan error, 400)
	for _, l := range []*Log{e.l, b} {
		for w := 0; w < 2; w++ {
			wg.Add(1)
			go func(l *Log) {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					if err := l.Record(context.Background(), Entry{Action: "a.b", Target: "t", Tenant: "A", Actor: "u"}); err != nil {
						errs <- err
					}
				}
			}(l)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("a row write failed: %v", err)
	}
	if r := e.check(0); r.State != StateOK || r.HeadSeq != 160 {
		t.Fatalf("check = %+v", r)
	}
}

// p69b: the second process started while the checkpoint file was still empty (or older than now), and the first has written a checkpoint since. Its
// rows must name the checkpoint that is in the file, or the chain reads as a downgrade ("names no checkpoint although the rows before it do").
// This is what failed in batch 126 when the two writers of the test above ran in another order.
func TestASecondWriterNamesTheCheckpointsWrittenAfterItStarted(t *testing.T) {
	e := newChain(t, 5)
	b := secondProcess(t, e) // starts on an empty checkpoint file
	defer b.Detach()
	e.fill(6) // the first process writes a checkpoint at seq 5; row 6 names it
	if err := b.Record(context.Background(), Entry{Action: "cli.x", Target: "t", Tenant: "A", Actor: "cli"}); err != nil {
		t.Fatal(err)
	}
	e.fill(1)
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("check = %+v", r)
	}
}
