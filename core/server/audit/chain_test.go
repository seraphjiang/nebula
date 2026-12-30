package audit

import (
	"context"
	"database/sql"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// R153-01: what the chain check and the checkpoints do and do not catch. The attacker here writes audit.db with a plain sqlite handle (the
// triggers are the application's guard, not a lock against someone with the file).

type chainEnv struct {
	t    *testing.T
	dir  string
	l    *Log
	raw  *sql.DB
	file string
	key  []byte
}

func newChain(t *testing.T, every int64) *chainEnv {
	t.Helper()
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	key, keyed := DeriveKey([]byte("a vault master key"))
	e := &chainEnv{t: t, dir: dir, l: l, file: filepath.Join(dir, "audit.checkpoints"), key: key}
	if every >= 0 {
		if err := l.SetAnchor(&Anchor{File: e.file, Key: key, Keyed: keyed, Every: every, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *chainEnv) fill(n int) {
	e.t.Helper()
	for i := 0; i < n; i++ {
		if err := e.l.Record(context.Background(), Entry{Action: "a.b", Target: "t/" + string(rune('a'+i%26)), Tenant: []string{"A", "B"}[i%2], Actor: "u"}); err != nil {
			e.t.Fatal(err)
		}
	}
}

// attacker opens the file the way someone with write access would, and removes the guards.
func (e *chainEnv) attacker() *sql.DB {
	e.t.Helper()
	if e.raw == nil {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(e.dir, "audit.db")+"?_pragma=busy_timeout(5000)")
		if err != nil {
			e.t.Fatal(err)
		}
		for _, q := range []string{`DROP TRIGGER audit_no_update`, `DROP TRIGGER audit_no_delete`} {
			if _, err := db.Exec(q); err != nil {
				e.t.Fatal(err)
			}
		}
		e.raw = db
		e.t.Cleanup(func() { db.Close() })
	}
	return e.raw
}

func (e *chainEnv) check(tail int64) Result {
	e.t.Helper()
	r, err := e.l.Check(context.Background(), CheckOptions{Tail: tail, Files: []string{e.file}, Key: e.key, Keyed: true})
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

// rewrite replaces the chain from seq `from` with rows the attacker computed, hashes included: a chain that verifies by itself.
func (e *chainEnv) rewrite(from int64) {
	e.t.Helper()
	db := e.attacker()
	rows, err := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail FROM audit_events WHERE seq>=? ORDER BY seq`, from)
	if err != nil {
		e.t.Fatal(err)
	}
	type row struct {
		ev     Event
		ts, dt string
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ev.Seq, &r.ts, &r.ev.Tenant, &r.ev.Actor, &r.ev.RequestID, &r.ev.Action, &r.ev.Target, &r.ev.Outcome, &r.dt); err != nil {
			e.t.Fatal(err)
		}
		r.ev.Time, _ = time.Parse(time.RFC3339Nano, r.ts)
		rs = append(rs, r)
	}
	rows.Close()
	var prev string
	if from > 1 {
		_ = db.QueryRow(`SELECT hash FROM audit_events WHERE seq=?`, from-1).Scan(&prev)
	}
	for i, r := range rs {
		if i == 0 {
			r.ev.Target = "t/forged" // the edit the attacker wanted
		}
		h := hashRow(prev, r.ev, r.dt)
		if _, err := db.Exec(`UPDATE audit_events SET target=?, prev_hash=?, hash=? WHERE seq=?`, r.ev.Target, prev, h, r.ev.Seq); err != nil {
			e.t.Fatal(err)
		}
		prev = h
	}
}

func TestCleanLogWithConcurrentWritersVerifies(t *testing.T) {
	e := newChain(t, 50)
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() { defer wg.Done(); e.fill(60) }()
	}
	for i := 0; i < 5; i++ { // checks while writers run
		if r := e.check(0); r.State != StateOK {
			t.Fatalf("during writes: %+v", r)
		}
	}
	wg.Wait()
	r := e.check(0)
	if r.State != StateOK || r.Rows != 240 || r.HeadSeq != 240 || !r.Full || r.Anchor != "ok" || r.Marks != 4 {
		t.Fatalf("%+v", r)
	}
	if r := e.check(30); r.State != StateOK || r.Rows != 30 || r.Full {
		t.Fatalf("tail: %+v", r)
	}
}

func TestTamperedRowIsFoundByTheChain(t *testing.T) {
	e := newChain(t, 100)
	e.fill(40)
	if _, err := e.attacker().Exec(`UPDATE audit_events SET outcome='ok', actor='mallory' WHERE seq=17`); err != nil {
		t.Fatal(err)
	}
	r := e.check(0)
	if r.State != StateBroken || r.BadSeq != 17 || r.Kind != "row_changed" || !strings.Contains(r.Reason, "17") {
		t.Fatalf("%+v", r)
	}
	if r := e.check(10); r.State != StateOK { // a tail check does not look that far back; the full one does
		t.Fatalf("tail %+v", r)
	}
	if r := e.check(30); r.State != StateBroken {
		t.Fatalf("a tail that covers the row: %+v", r)
	}
	if r.BadOwner != "" && r.BadOwner != e.rowOwner(17) {
		t.Errorf("owner %q", r.BadOwner)
	}
}

func (e *chainEnv) rowOwner(seq int64) string {
	var tn string
	_ = e.l.db.QueryRow(`SELECT tenant FROM audit_events WHERE seq=?`, seq).Scan(&tn)
	return tn
}

func TestRemovedRowIsFound(t *testing.T) {
	e := newChain(t, 100)
	e.fill(30)
	if _, err := e.attacker().Exec(`DELETE FROM audit_events WHERE seq=12`); err != nil {
		t.Fatal(err)
	}
	if r := e.check(0); r.State != StateBroken || r.Kind != "row_missing" || r.BadSeq != 12 {
		t.Fatalf("%+v", r)
	}
}

// Cutting the end of the log leaves a chain that verifies by itself. Only a checkpoint says the log used to be longer.
func TestCutTailNeedsTheCheckpoint(t *testing.T) {
	e := newChain(t, 10)
	e.fill(45) // checkpoints at 10, 20, 30, 40
	if _, err := e.attacker().Exec(`DELETE FROM audit_events WHERE seq>25`); err != nil {
		t.Fatal(err)
	}
	// without the checkpoint file the shortened log is a sound chain
	r, err := e.l.Check(context.Background(), CheckOptions{})
	if err != nil || r.State != StateOK || r.HeadSeq != 25 {
		t.Fatalf("without checkpoints: %+v %v", r, err)
	}
	r = e.check(0)
	if r.State != StateBroken || r.Kind != "tail_removed" || r.BadSeq != 30 {
		t.Fatalf("with the checkpoint: %+v", r)
	}
	if r := e.check(5); r.State != StateBroken || r.Kind != "tail_removed" { // the tail check compares the checkpoints too
		t.Fatalf("tail check: %+v", r)
	}
}

// A rewritten chain, hashes recomputed, verifies by itself too. The checkpoint holds the old hash of a row, so it shows.
func TestRewrittenChainNeedsTheCheckpoint(t *testing.T) {
	e := newChain(t, 10)
	e.fill(35)
	e.rewrite(12)
	r, err := e.l.Check(context.Background(), CheckOptions{})
	if err != nil || r.State != StateOK || r.Rows != 35 {
		t.Fatalf("a rewritten chain verifies by itself: %+v %v", r, err)
	}
	r = e.check(0)
	if r.State != StateBroken || r.Kind != "chain_rewritten" || r.BadSeq != 20 || r.Anchor != "mismatch" {
		t.Fatalf("with the checkpoint: %+v", r)
	}
}

// The checkpoint file is keyed and chained: editing it, or writing a line without the key, is itself found.
func TestCheckpointFileCannotBeForgedWithoutTheKey(t *testing.T) {
	e := newChain(t, 10)
	e.fill(25)
	b, _ := os.ReadFile(e.file)
	if err := os.WriteFile(e.file, []byte(strings.Replace(string(b), `"seq":10`, `"seq":11`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.check(0); r.State != StateBroken || r.Kind != "checkpoint_altered" {
		t.Fatalf("edited line: %+v", r)
	}
	// a whole file forged by someone who does not hold the key
	other, _ := DeriveKey([]byte("not the server's secret"))
	a := &Anchor{File: e.file + ".forged", Key: other, Every: 1, Log: slog.Default()}
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	_ = a.Write(3, "00")
	r, err := e.l.Check(context.Background(), CheckOptions{Files: []string{e.file + ".forged"}, Key: e.key})
	if err != nil || r.State != StateBroken || r.Kind != "checkpoint_altered" {
		t.Fatalf("forged file: %+v %v", r, err)
	}
	a.Stop()
}

// The operator's copy outside the writer's reach catches an attacker who also rewrote the local checkpoint file.
func TestAnchorCopyCatchesALocalRewrite(t *testing.T) {
	e := newChain(t, -1)
	copyFile := filepath.Join(t.TempDir(), "elsewhere.log")
	key, keyed := DeriveKey([]byte("a vault master key"))
	if err := e.l.SetAnchor(&Anchor{File: e.file, CopyFile: copyFile, Key: key, Keyed: keyed, Every: 10, Log: slog.Default()}); err != nil {
		t.Fatal(err)
	}
	e.fill(30)
	e.l.anchor.Stop() // lets the copy worker finish
	e.l.anchor.out = make(chan []byte, 1)
	if _, err := os.Stat(copyFile); err != nil {
		t.Fatalf("no copy: %v", err)
	}
	// the attacker rewrites the chain and the local checkpoint file (here: removes it); the copy still has the old hashes
	e.rewrite(5)
	_ = os.Remove(e.file)
	r, err := e.l.Check(context.Background(), CheckOptions{Files: []string{e.file, copyFile}, Key: key, Keyed: true})
	if err != nil || r.State != StateBroken || r.Kind != "chain_rewritten" {
		t.Fatalf("%+v %v", r, err)
	}
}

// What it cannot do: someone who holds the database, the key and every anchor target rewrites them all together.
func TestFullControlStillWins(t *testing.T) {
	e := newChain(t, 10)
	e.fill(30)
	e.rewrite(5)
	// a rewritten chain with checkpoints regenerated from it, with the key
	_ = os.Remove(e.file)
	a := &Anchor{File: e.file, Key: e.key, Every: 10, Log: slog.Default()}
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	var h string
	_ = e.l.db.QueryRow(`SELECT hash FROM audit_events WHERE seq=30`).Scan(&h)
	_ = a.Write(30, h)
	a.Stop()
	if r := e.check(0); r.State != StateOK {
		t.Fatalf("the limit of the design is documented, not hidden: %+v", r)
	}
}

func TestStartupCheckStateAndHead(t *testing.T) {
	e := newChain(t, 1000)
	e.fill(12)
	r, broke, err := e.l.CheckAndRecord(context.Background(), CheckOptions{Tail: 5000, Files: []string{e.file}, Key: e.key, Keyed: true})
	if err != nil || broke || r.State != StateOK || e.l.State().State != StateOK {
		t.Fatalf("%+v %v", r, err)
	}
	cps, err := ReadCheckpoints(e.file, e.key)
	if err != nil || len(cps) != 1 || cps[0].Seq != 12 {
		t.Fatalf("the verified head is checkpointed: %+v %v", cps, err)
	}
	if _, err := e.attacker().Exec(`UPDATE audit_events SET target='x' WHERE seq=7`); err != nil {
		t.Fatal(err)
	}
	r, broke, _ = e.l.CheckAndRecord(context.Background(), CheckOptions{Tail: 5000, Files: []string{e.file}, Key: e.key, Keyed: true})
	if r.State != StateBroken || !broke || e.l.State().State != StateBroken {
		t.Fatalf("%+v", r)
	}
	e.fill(2) // a broken chain is never anchored
	e.l.Close()
	cps, _ = ReadCheckpoints(e.file, e.key)
	if len(cps) != 1 {
		t.Fatalf("a broken head was anchored: %d lines", len(cps))
	}
}

func TestReadOnlyOpenChangesNothing(t *testing.T) {
	e := newChain(t, 100)
	e.fill(5)
	ro, err := OpenReadOnly(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if r, err := ro.Check(context.Background(), CheckOptions{}); err != nil || r.State != StateOK || r.Rows != 5 {
		t.Fatalf("%+v %v", r, err)
	}
	if err := ro.Record(context.Background(), Entry{Action: "x.y"}); err == nil {
		t.Fatal("a read only handle wrote a row")
	}
	if _, err := OpenReadOnly(t.TempDir()); err == nil {
		t.Fatal("opened a database that is not there")
	}
}

// A clean shutdown anchors the head, so rows written since the last periodic checkpoint are covered too.
func TestShutdownWritesTheHeadCheckpoint(t *testing.T) {
	e := newChain(t, 1000)
	e.fill(7)
	if err := e.l.Close(); err != nil {
		t.Fatal(err)
	}
	cps, err := ReadCheckpoints(e.file, e.key)
	if err != nil || len(cps) != 1 || cps[0].Seq != 7 {
		t.Fatalf("%+v %v", cps, err)
	}
	l2, err := Open(e.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l2.Close() })
	e.l = l2
	if _, err := e.attacker().Exec(`DELETE FROM audit_events WHERE seq>5`); err != nil {
		t.Fatal(err)
	}
	if r := e.check(0); r.State != StateBroken || r.Kind != "tail_removed" {
		t.Fatalf("rows after the last periodic checkpoint were cut: %+v", r)
	}
}
