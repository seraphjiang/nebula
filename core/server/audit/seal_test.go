package audit

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/store"
)

// R155-01: keyed row hashes, the scheme marker, the head sealed in the vault. The vault is a map here; the attacker writes audit.db and the
// checkpoint file but has neither the row keys nor the sealed head.

type sealEnv struct {
	*chainEnv
	ring   *RowKeys
	mu     sync.Mutex
	sealed *Head
	puts   int
}

func (s *sealEnv) get(context.Context) (*Head, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed == nil {
		return nil, nil
	}
	h := *s.sealed
	return &h, nil
}

func newSealed(t *testing.T, every int64) *sealEnv {
	t.Helper()
	dir := t.TempDir()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	key, keyed := DeriveKey([]byte("a vault master key"))
	ring, err := NewRowKeys()
	if err != nil {
		t.Fatal(err)
	}
	s := &sealEnv{chainEnv: &chainEnv{t: t, dir: dir, l: l, file: filepath.Join(dir, "audit.checkpoints"), key: key}, ring: ring}
	l.SetRowKeys(ring)
	l.SetSealedHead(s.get)
	a := &Anchor{File: s.file, Key: key, Keyed: keyed, Every: every, Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
		Seal: func(seq int64, hash string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.sealed = &Head{Seq: seq, Hash: hash}
			s.puts++
			return nil
		}}
	if err := l.SetAnchor(a); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *sealEnv) opts() CheckOptions {
	return CheckOptions{Files: []string{s.file}, RefFile: s.file, Key: s.key, Keyed: true, RowKeys: s.ring, SealedFn: s.get}
}

func (s *sealEnv) run(o CheckOptions) Result {
	s.t.Helper()
	r, err := s.l.Check(context.Background(), o)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

// forge recomputes the chain from `from` the way an attacker without the vault does: unkeyed hashes, and (when dropRefs) no references.
func (s *sealEnv) forge(from int64, dropRefs bool) {
	s.t.Helper()
	db := s.attacker()
	rows, err := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, cp_ref FROM audit_events WHERE seq>=? ORDER BY seq`, from)
	if err != nil {
		s.t.Fatal(err)
	}
	type row struct {
		ev          Event
		ts, dt, ref string
	}
	var rs []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.ev.Seq, &r.ts, &r.ev.Tenant, &r.ev.Actor, &r.ev.RequestID, &r.ev.Action, &r.ev.Target, &r.ev.Outcome, &r.dt, &r.ref); err != nil {
			s.t.Fatal(err)
		}
		r.ev.Time, _ = time.Parse(time.RFC3339Nano, r.ts)
		rs = append(rs, r)
	}
	rows.Close()
	var prev string
	if from > 1 {
		_ = db.QueryRow(`SELECT hash FROM audit_events WHERE seq=?`, from-1).Scan(&prev)
	}
	for _, r := range rs {
		if dropRefs {
			r.ref = ""
		}
		h := hashRowRef(prev, r.ev, r.dt, r.ref)
		if _, err := db.Exec(`UPDATE audit_events SET prev_hash=?, hash=?, cp_ref=?, hv=0, kid='' WHERE seq=?`, prev, h, r.ref, r.ev.Seq); err != nil {
			s.t.Fatal(err)
		}
		prev = h
	}
}

func TestKeyedRowsVerifyAndCarryTheirScheme(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	r := s.run(s.opts())
	if r.State != StateOK || !r.RowsKeyed || !r.Sealed {
		t.Fatalf("%+v", r)
	}
	var n int
	_ = s.l.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE hv=1 AND kid=?`, s.ring.Current).Scan(&n)
	if n != 23 {
		t.Fatalf("keyed rows: %d", n)
	}
	if s.puts == 0 {
		t.Fatal("no checkpoint sealed the head")
	}
	if err := s.l.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// The reviewer's attack: recompute every hash without a key, empty references, remove the checkpoint file. It used to verify.
func TestRewriteWithoutTheKeyAndNoCheckpointFileIsFound(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	s.l.anchor.Stop()
	s.forge(1, true)
	if err := os.Remove(s.file); err != nil {
		t.Fatal(err)
	}
	// Every row rewritten unkeyed with no references and no checkpoint file looks like a site that never had keys; only the head sealed in the
	// vault tells (docs/AUDIT.md says so).
	o := s.opts()
	o.SealedFn = nil
	if r := s.run(o); r.State != StateOK {
		t.Fatalf("documented residual changed: %+v", r)
	}
	if r := s.run(s.opts()); r.State != StateBroken || r.Kind != "chain_rewritten" {
		t.Fatalf("with the sealed head: %+v", r)
	}
	// with a partial rewrite the unkeyed row after keyed ones is the downgrade, whatever the rest says
	s2 := newSealed(t, 5)
	s2.fill(23)
	s2.l.anchor.Stop()
	s2.forge(12, true)
	if err := os.Remove(s2.file); err != nil {
		t.Fatal(err)
	}
	o = s2.opts()
	o.SealedFn = nil
	if r := s2.run(o); r.Kind != "scheme_downgrade" || r.BadSeq != 12 {
		t.Fatalf("%+v", r)
	}
	// and with the sealed head: found as well
	if r := s2.run(s2.opts()); r.State != StateBroken {
		t.Fatalf("%+v", r)
	}
}

func TestAnEmptyReferenceAfterTheFirstOneIsADowngradeEvenWhenKeyed(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	s.l.anchor.Stop()
	db := s.attacker()
	// the attacker has the key here (the worst case for the unkeyed rule): only the reference is dropped
	rows, _ := db.Query(`SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash FROM audit_events WHERE seq>=20 ORDER BY seq`)
	type r struct {
		ev       Event
		ts, d, p string
	}
	var rs []r
	for rows.Next() {
		var x r
		_ = rows.Scan(&x.ev.Seq, &x.ts, &x.ev.Tenant, &x.ev.Actor, &x.ev.RequestID, &x.ev.Action, &x.ev.Target, &x.ev.Outcome, &x.d, &x.p)
		x.ev.Time, _ = time.Parse(time.RFC3339Nano, x.ts)
		rs = append(rs, x)
	}
	rows.Close()
	var prev string
	_ = db.QueryRow(`SELECT hash FROM audit_events WHERE seq=19`).Scan(&prev)
	key, _ := s.ring.Key(s.ring.Current)
	for _, x := range rs {
		h := hashRowKeyed(key, s.ring.Current, prev, x.ev, x.d, "")
		if _, err := db.Exec(`UPDATE audit_events SET prev_hash=?, hash=?, cp_ref='' WHERE seq=?`, prev, h, x.ev.Seq); err != nil {
			t.Fatal(err)
		}
		prev = h
	}
	o := s.opts()
	o.SealedFn = nil
	if r := s.run(o); r.Kind != "scheme_downgrade" || r.BadSeq != 20 {
		t.Fatalf("%+v", r)
	}
}

func TestSealedHeadFindsRowsAndCheckpointFileCutTogether(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	s.l.anchor.Stop()
	// cut the rows and the checkpoint file back to the checkpoint at row 10
	db := s.attacker()
	if _, err := db.Exec(`DELETE FROM audit_events WHERE seq>10`); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.file)
	lines := strings.SplitAfter(string(b), "\n")
	if err := os.WriteFile(s.file, []byte(strings.Join(lines[:2], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	o := s.opts()
	o.SealedFn = nil
	if r := s.run(o); r.State != StateOK {
		t.Fatalf("without the sealed head the earlier state is consistent: %+v", r)
	}
	r := s.run(s.opts())
	if r.State != StateBroken || r.Kind != "head_rolled_back" {
		t.Fatalf("%+v", r)
	}
}

func TestSealedHeadFindsACutFileAndARewriteAtTheSealedRow(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	s.l.anchor.Stop()
	// the checkpoint file cut, rows kept: found through the file even if the rows' references were also reset to an old one
	b, _ := os.ReadFile(s.file)
	lines := strings.SplitAfter(string(b), "\n")
	if err := os.WriteFile(s.file, []byte(strings.Join(lines[:1], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := s.run(s.opts()); r.State != StateBroken {
		t.Fatalf("%+v", r)
	}
	// a sealed head that disagrees with the row at its number
	s.mu.Lock()
	s.sealed = &Head{Seq: s.sealed.Seq, Hash: strings.Repeat("0", 64)}
	s.mu.Unlock()
	if r := s.run(s.opts()); r.Kind != "chain_rewritten" {
		t.Fatalf("%+v", r)
	}
}

func TestOldRowsStillVerifyAfterTheMigrationAndNewRowsAreKeyed(t *testing.T) {
	dir := t.TempDir()
	// a database written by the previous version: migrations 1 and 2 only, unkeyed hashes with a reference
	db, err := store.OpenModuleDB(dir, "audit", migrations[:2])
	if err != nil {
		t.Fatal(err)
	}
	prev := ""
	for i := int64(1); i <= 6; i++ {
		e := Event{Seq: i, Time: time.Now().UTC(), Tenant: "A", Actor: "u", RequestID: "r", Action: "x.y", Target: "t", Outcome: "ok"}
		ref := ""
		h := hashRowRef(prev, e, "{}", ref)
		if _, err := db.Exec(`INSERT INTO audit_events (seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash, cp_ref) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
			i, e.Time.Format(time.RFC3339Nano), "A", "u", "r", "x.y", "t", "ok", "{}", prev, h, ref); err != nil {
			t.Fatal(err)
		}
		prev = h
	}
	db.Close()
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ring, _ := NewRowKeys()
	l.SetRowKeys(ring)
	for i := 0; i < 4; i++ {
		if err := l.Record(context.Background(), Entry{Action: "a.b", Target: "n"}); err != nil {
			t.Fatal(err)
		}
	}
	r, err := l.Check(context.Background(), CheckOptions{RowKeys: ring})
	if err != nil || r.State != StateOK || r.Rows != 10 {
		t.Fatalf("%+v %v", r, err)
	}
	var old, keyed int
	_ = l.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE hv=0`).Scan(&old)
	_ = l.db.QueryRow(`SELECT COUNT(*) FROM audit_events WHERE hv=1`).Scan(&keyed)
	if old != 6 || keyed != 4 {
		t.Fatalf("old %d keyed %d", old, keyed)
	}
	// a key rotation: the new key is current, the old stays in the ring, old rows verify
	ring2, _ := NewRowKeys()
	ring.Keys[ring2.Current] = ring2.Keys[ring2.Current]
	oldCur := ring.Current
	ring.Current = ring2.Current
	l.SetRowKeys(ring)
	if err := l.Record(context.Background(), Entry{Action: "a.b", Target: "n"}); err != nil {
		t.Fatal(err)
	}
	if r, _ := l.Check(context.Background(), CheckOptions{RowKeys: ring}); r.State != StateOK {
		t.Fatalf("after rotation: %+v", r)
	}
	// the old key gone from the ring: the rows it made name a key the vault no longer has
	delete(ring.Keys, oldCur)
	if r, _ := l.Check(context.Background(), CheckOptions{RowKeys: ring}); r.Kind != "row_key_missing" {
		t.Fatalf("lost key: %+v", r)
	}
	// no vault at all, keyed rows: the same
	if r, _ := l.Check(context.Background(), CheckOptions{}); r.Kind != "row_key_missing" {
		t.Fatalf("no vault: %+v", r)
	}
}

func TestAKeyedLogRefusesAnUnkeyedRow(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(3)
	s.l.SetRowKeys(nil) // the vault could not be read at start
	err := s.l.Record(context.Background(), Entry{Action: "a.b"})
	if err == nil || !strings.Contains(err.Error(), "row key") {
		t.Fatalf("an unkeyed row was taken after keyed ones: %v", err)
	}
}

func TestAWipedVaultIsFoundByItsNewKeys(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(12)
	fresh, _ := NewRowKeys() // an emptied vault makes new keys
	o := s.opts()
	o.RowKeys = fresh
	if r := s.run(o); r.Kind != "row_key_missing" {
		t.Fatalf("%+v", r)
	}
}

func TestKeyedWritersAndSealingRunTogether(t *testing.T) {
	s := newSealed(t, 3)
	var wg sync.WaitGroup
	for w := 0; w < 6; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 30; i++ {
				if err := s.l.Record(context.Background(), Entry{Action: "a.b", Target: "c"}); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 5; i++ {
			if r, err := s.l.Check(context.Background(), s.opts()); err != nil || r.State != StateOK {
				t.Errorf("check during writes: %+v %v", r, err)
			}
		}
	}()
	wg.Wait()
	if r := s.run(s.opts()); r.State != StateOK || r.Rows != 180 {
		t.Fatalf("%+v", r)
	}
}

func TestNoExternalAnchorNoteAndASealReadFailure(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(2)
	r := s.run(s.opts())
	found := false
	for _, n := range r.Notes {
		found = found || strings.HasPrefix(n, "no_external_anchor: no external anchor is configured")
	}
	if !found || r.External {
		t.Fatalf("%+v", r)
	}
	o := s.opts()
	o.External = true
	if r := s.run(o); len(r.Notes) != 0 || !r.External {
		t.Fatalf("%+v", r)
	}
	o.SealedFn = func(context.Context) (*Head, error) { return nil, errors.New("vault down") }
	if _, err := s.l.Check(context.Background(), o); err == nil {
		t.Fatal("a sealed head that cannot be read was ignored")
	}
}

var _ = sql.ErrNoRows

// Only the scheme marker is changed: the rows keep their references, so the rule "no unkeyed row after a keyed one" has to find it alone.
func TestAnUnkeyedRowAfterKeyedOnesIsADowngradeByItself(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	s.l.anchor.Stop()
	s.forge(12, false)
	o := s.opts()
	o.SealedFn = nil
	if r := s.run(o); r.Kind != "scheme_downgrade" || r.BadSeq != 12 {
		t.Fatalf("%+v", r)
	}
}

// The newest checkpoint line (taken at shutdown, no row names it yet) is cut from the file and the rows stay: only the sealed head knows.
func TestSealedHeadFindsTheNewestCheckpointLineCut(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(23)
	if err := s.l.anchor.Write(23, s.headHash()); err != nil { // what a clean shutdown writes
		t.Fatal(err)
	}
	s.l.anchor.Stop()
	b, _ := os.ReadFile(s.file)
	lines := strings.SplitAfter(string(b), "\n")
	if err := os.WriteFile(s.file, []byte(strings.Join(lines[:len(lines)-2], "")), 0o600); err != nil {
		t.Fatal(err)
	}
	o := s.opts()
	o.SealedFn = nil
	if r := s.run(o); r.State != StateOK {
		t.Fatalf("without the sealed head this cut is not visible: %+v", r)
	}
	if r := s.run(s.opts()); r.Kind != "head_rolled_back" || !strings.Contains(r.Reason, "checkpoint file ends before") {
		t.Fatalf("%+v", r)
	}
}

func (s *sealEnv) headHash() string {
	_, h, _ := s.l.Head(context.Background())
	return h
}

func TestUnreadableRowKeyIsItsOwnKindAndDegrades(t *testing.T) {
	s := newSealed(t, 5)
	s.fill(7)
	s.l.SetRowKeyError(errors.New("vault read failed"))
	o := s.opts()
	o.RowKeys, o.RowKeyErr = nil, s.l.RowKeyError()
	if r := s.run(o); r.Kind != "row_key_unreadable" {
		t.Fatalf("keyed rows and an unreadable key: %+v", r)
	}
	if r := s.run(s.l.Options(0)); r.Kind != "row_key_unreadable" { // the key is fine in this ring, but the log was told it could not be read at start
		t.Fatalf("%+v", r)
	}
	s.l.SetRowKeyError(nil)
	if r := s.run(s.l.Options(0)); r.State != StateOK {
		t.Fatalf("%+v", r)
	}
	// a key that is simply not there is the other kind
	o = s.opts()
	o.RowKeys = nil
	if r := s.run(o); r.Kind != "row_key_missing" {
		t.Fatalf("%+v", r)
	}
}

func TestSchemaCheckSaysOldDataNeedsTheNewServer(t *testing.T) {
	dir := t.TempDir()
	db, err := store.OpenModuleDB(dir, "audit", migrations[:2]) // written by the version before keyed hashes
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	ro, err := OpenReadOnly(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.CheckSchema(context.Background()); !errors.Is(err, ErrOldSchema) {
		t.Fatalf("%v", err)
	}
	l, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	ro2, _ := OpenReadOnly(dir)
	defer ro2.Close()
	if err := ro2.CheckSchema(context.Background()); err != nil {
		t.Fatalf("after the upgrade: %v", err)
	}
}
