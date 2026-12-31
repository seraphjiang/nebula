package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Tamper evidence for the audit log (R153-01, docs/AUDIT.md). The rows are hash chained and append-only for the application, but anyone who can
// write audit.db can still edit a row, cut the tail or rewrite the whole chain with hashes they computed themselves. Three things make that
// visible, each with a limit that docs/AUDIT.md says plainly:
//   - Check walks the chain (all of it, or the last rows) and names the first row that does not follow;
//   - a checkpoint file next to the database (and, set by the operator, a copy outside the reach of the server's writer) holds the head seq and
//     hash every N rows and at shutdown, each line with a keyed MAC chained to the line before, so a cut tail or a rewritten chain no longer
//     matches what was recorded;
//   - the server checks at start, on a schedule, and on request (GET /v1/audit/verify, nebula audit verify).
// What it does not do: an attacker who controls the database, the checkpoint file, its key and the anchor target can rewrite all of them.

// States of the chain as the server reports them.
const (
	StateOK         = "ok"
	StateBroken     = "broken"
	StateUnverified = "unverified"
)

// Result is what one check found.
type Result struct {
	State     string    `json:"state"`            // ok | broken | unverified
	Rows      int64     `json:"rowsChecked"`      // rows whose hash was recomputed
	Full      bool      `json:"full"`             // the whole chain from seq 1, not only its tail
	HeadSeq   int64     `json:"headSeq"`          // the last row the check saw
	HeadHash  string    `json:"headHash"`         //
	BadSeq    int64     `json:"firstBadSeq"`      // the first row that does not follow (0 when none)
	Reason    string    `json:"reason,omitempty"` // plain words
	Kind      string    `json:"kind,omitempty"`   // row_changed | row_missing | tail_removed | chain_rewritten | checkpoint_altered
	Anchor    string    `json:"anchor"`           // none | ok | mismatch: what the checkpoints said
	Gaps      int       `json:"anchorGaps"`       // lines the anchor copy never received (information, never a break)
	Behind    int64     `json:"anchorBehind"`     // lines not yet delivered to the copy or the command
	Failures  int64     `json:"anchorFailures"`   // deliveries that failed since start
	Notes     []string  `json:"notes,omitempty"`  // information in plain words
	RowsKeyed bool      `json:"rowsKeyed"`        // new rows are keyed with a vault secret (R155-01)
	Sealed    bool      `json:"headSealed"`       // a head sealed in the vault was compared
	External  bool      `json:"anchorConfigured"` // audit.anchor_file or audit.anchor_command is set
	Marks     int       `json:"checkpoints"`      // checkpoint lines compared
	Keyed     bool      `json:"checkpointKeyed"`  // the checkpoint MACs use a server secret (without one they only guard against accident)
	At        time.Time `json:"checkedAt"`
	BadOwner  string    `json:"-"` // tenant of the first bad row, so the route can say it only to that tenant
}

// ---- checkpoints ----

// Checkpoint is one line of the checkpoint file.
type Checkpoint struct {
	V    int    `json:"v"`
	Seq  int64  `json:"seq"`
	Hash string `json:"hash"`
	At   string `json:"at"`
	Prev string `json:"prev"` // the MAC of the line before ("" for the first)
	MAC  string `json:"mac"`
}

func (c Checkpoint) mac(key []byte) string {
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "nebula audit checkpoint v%d|%d|%s|%s|%s", c.V, c.Seq, c.Hash, c.At, c.Prev)
	return hex.EncodeToString(m.Sum(nil))
}

// unkeyed is the key used when the site has no secret to derive one from: the lines then only guard against accident.
var unkeyed = sha256.Sum256([]byte("nebula audit checkpoint: no key"))

// DeriveKey makes the checkpoint key from a server secret (the vault master key); nil secret gives the unkeyed constant.
func DeriveKey(secret []byte) (key []byte, keyed bool) {
	if len(secret) == 0 {
		return unkeyed[:], false
	}
	sum := sha256.Sum256(append([]byte("nebula audit checkpoint key\n"), secret...))
	return sum[:], true
}

// Anchor writes the checkpoints. File is the checkpoint file next to the database (mode 0600). CopyFile and Command are set by the operator to put
// every line where the server's writer cannot rewrite it (another mount, a command that posts it).
//
// Delivery to them never drops a line (R154-01): the checkpoint file is the queue. A worker reads the lines it has not delivered yet from it, in
// order, and moves its cursor only after a line was delivered; a failure is counted and logged and the same line is tried again later (and after
// a restart: the copy file's cursor is found from its own last line, the command's cursor is kept in <File>.sent). A new copy file is seeded with
// every line the checkpoint file has.
type Anchor struct {
	File     string
	CopyFile string
	Command  string
	Key      []byte
	Keyed    bool
	Every    int64
	Log      *slog.Logger
	// Seal, when set, records every checkpoint's head in the vault (R155-01). It must not write an audit row.
	Seal func(seq int64, hash string) error
	// Now is the clock of lateness (tests); nil: time.Now.
	Now func() time.Time

	mu      sync.Mutex // guards last, n, stopped and the kick channel: Write and Stop never race on it
	last    string     // MAC of the last line written
	n       int64      // number of lines in File
	size    int64      // the size of File when last, n were read or written (Ref reads again when it differs)
	stopped bool
	// pending is the newest head whose checkpoint could not be written because the file lock was busy (R159-03, R160-01); lateSince is when it first
	// had to wait (unix nanoseconds, zero when none waits).
	pending *struct {
		seq  int64
		hash string
	}
	lateSince atomic.Int64
	kick      chan struct{}
	wg        sync.WaitGroup

	dmu      sync.Mutex // guards the delivery cursors and the counters
	sentFile int64
	sentCmd  int64
	failures int64
}

// AnchorStatus is what delivery to the copy and the command looks like now.
type AnchorStatus struct {
	Behind   int64 `json:"anchorBehind"`   // lines not yet delivered to every target
	Failures int64 `json:"anchorFailures"` // failed deliveries since start (each is tried again)
}

// Start reads the checkpoint file, seeds a new copy file, finds the delivery cursors and starts the worker.
func (a *Anchor) Start() error {
	if a.Log == nil {
		a.Log = slog.Default()
	}
	cps, err := ReadCheckpoints(a.File, a.Key)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// an altered file is reported by the check; new lines still chain to its last valid line, so the file is not silently replaced
		a.Log.Error("audit checkpoint file does not verify; new checkpoints continue after the last valid line", "err", err)
	}
	if n := len(cps); n > 0 {
		a.last, a.n = cps[n-1].MAC, int64(n)
	}
	a.sentFile, a.sentCmd = a.n, a.n
	if a.CopyFile != "" {
		a.sentFile = 0 // a copy that is new gets everything the checkpoint file has
		if have, _, err := ReadCheckpointsLoose(a.CopyFile, a.Key); err == nil && len(have) > 0 {
			for i := len(cps) - 1; i >= 0; i-- { // resume after the last line the copy already has
				if cps[i].MAC == have[len(have)-1].MAC {
					a.sentFile = int64(i + 1)
					break
				}
			}
		}
	}
	if a.Command != "" {
		a.sentCmd = max(a.n-1, 0) // the first start posts the head, not the whole history
		if b, err := os.ReadFile(a.File + ".sent"); err == nil {
			if v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && v >= 0 && v <= a.n {
				a.sentCmd = v
			}
		}
	}
	a.kick = make(chan struct{}, 1)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		t := time.NewTicker(workerTick)
		defer t.Stop()
		a.deliver() // seeds a new copy
		for {
			select {
			case _, ok := <-a.kick:
				a.deliver()
				if !ok {
					return
				}
			case <-t.C:
				a.retryPending() // a checkpoint that waited for the file lock
				a.deliver()      // retries what failed
			}
		}
	}()
	return nil
}

// Stop ends the worker after one last delivery attempt. It is safe while Write is called (a Write after Stop still reaches the file).
func (a *Anchor) Stop() {
	a.mu.Lock()
	if a.stopped || a.kick == nil {
		a.mu.Unlock()
		return
	}
	a.stopped = true
	close(a.kick) // under the lock that Write holds while it sends: nobody sends on a closed channel
	a.mu.Unlock()
	a.wg.Wait()
}

// Ref is the reference to the last checkpoint that the next audit rows carry: its line number and MAC ("" before the first).
//
// The file is the truth (p69b): another process (the command line next to the server) may have appended lines since this one read it. When the
// file's size is not the size this Anchor last saw, the last valid line is read again, so a row never names an older checkpoint than rows before it
// (or none, which reads as a downgrade).
func (a *Anchor) Ref() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if fi, err := os.Stat(a.File); err == nil && fi.Size() != a.size {
		if f, err := os.Open(a.File); err == nil {
			if cps, _, _ := readCheckpointsFrom(f, a.Key); len(cps) > 0 {
				a.last, a.n = cps[len(cps)-1].MAC, int64(len(cps))
			}
			f.Close()
		}
		a.size = fi.Size()
	}
	if a.n == 0 {
		return ""
	}
	return strconv.FormatInt(a.n, 10) + ":" + a.last
}

// Status says how far delivery is behind.
func (a *Anchor) Status() AnchorStatus {
	a.mu.Lock()
	n := a.n
	a.mu.Unlock()
	a.dmu.Lock()
	defer a.dmu.Unlock()
	var behind int64
	if a.CopyFile != "" {
		behind = max(behind, n-a.sentFile)
	}
	if a.Command != "" {
		behind = max(behind, n-a.sentCmd)
	}
	return AnchorStatus{Behind: behind, Failures: a.failures}
}

// Write appends one checkpoint of (seq, hash).
func (a *Anchor) Write(seq int64, hash string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.writeLocked(seq, hash, 0)
}

// ErrCheckpointLocked says the checkpoint file lock was busy: another process (the command line, a second server) holds it. The head is kept and
// written by the next Write or by the delivery worker, whichever comes first; how long it has been waiting is LateFor (R160-01).
var ErrCheckpointLocked = errors.New("the checkpoint file is locked by another process")

// workerTick is how often the delivery worker retries what failed; a variable so a test can shorten it.
var workerTick = 30 * time.Second

// shutdownLockWait is how long the last checkpoint at shutdown waits for the file lock: nothing is waiting behind it then.
var shutdownLockWait = 5 * time.Second

func (a *Anchor) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// LateFor is how long the newest head has been waiting for its checkpoint because the file lock was busy (zero when none waits). It reads an atomic,
// so a health check never waits for a write.
func (a *Anchor) LateFor() time.Duration {
	since := a.lateSince.Load()
	if since == 0 {
		return 0
	}
	return max(a.now().Sub(time.Unix(0, since)), 0)
}

func (a *Anchor) keepPending(seq int64, hash string) {
	if a.pending == nil || seq >= a.pending.seq {
		a.pending = &struct {
			seq  int64
			hash string
		}{seq, hash}
	}
}

// lockFailed keeps the head and starts the clock of lateness (once per episode: an error line and the count are made when it starts).
func (a *Anchor) lockFailed(seq int64, hash string) error {
	a.keepPending(seq, hash)
	if a.lateSince.CompareAndSwap(0, a.now().UnixNano()) {
		a.dmu.Lock()
		a.failures++
		a.dmu.Unlock()
		if a.Log != nil {
			a.Log.Error("AUDIT CHECKPOINT NOT WRITTEN: the checkpoint file is locked by another process (a stopped or hung command?); the head is kept and written when the lock is free", "seq", seq, "file", a.File)
		}
	}
	return ErrCheckpointLocked
}

// retryPending writes the kept head once the lock is free (called by the worker on its tick). It never waits for the lock.
func (a *Anchor) retryPending() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		return
	}
	p := *a.pending
	_ = a.writeLocked(p.seq, p.hash, 0)
}

// WriteWait is Write for the last checkpoint at shutdown: it waits up to wait for the lock.
func (a *Anchor) WriteWait(seq int64, hash string, wait time.Duration) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.writeLocked(seq, hash, wait)
}

// writeLocked appends the checkpoint. wait is how long to wait for the file lock: 0 (the request path) tries once and keeps the head when it is busy.
func (a *Anchor) writeLocked(seq int64, hash string, wait time.Duration) error {
	// The file is the truth, not this process's memory: another process (the command line, a second server) may have appended since. Under an
	// exclusive file lock the last valid line is read again, so the new line chains to it and the chain never forks (p69a).
	f, err := os.OpenFile(a.File, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := lockExclusive(f, wait); err != nil {
		if errors.Is(err, errLockTimeout) {
			return a.lockFailed(seq, hash)
		}
		return err
	}
	defer unlockFile(f)
	if cps, _, _ := readCheckpointsFrom(f, a.Key); len(cps) > 0 {
		a.last, a.n = cps[len(cps)-1].MAC, int64(len(cps))
	}
	c := Checkpoint{V: 1, Seq: seq, Hash: hash, At: time.Now().UTC().Format(time.RFC3339), Prev: a.last}
	c.MAC = c.mac(a.Key)
	line, _ := json.Marshal(c)
	line = append(line, '\n')
	if _, err := f.Write(line); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	a.last = c.MAC
	a.n++
	a.pending = nil // this head is newer than any that was kept
	a.lateSince.Store(0)
	if fi, err := f.Stat(); err == nil {
		a.size = fi.Size()
	}
	if a.Seal != nil {
		if err := a.Seal(seq, hash); err != nil {
			a.Log.Error("the audit head could not be sealed in the vault", "err", err)
		}
	}
	if a.kick != nil && !a.stopped {
		select {
		case a.kick <- struct{}{}:
		default: // a kick is already waiting; the worker reads every undelivered line from the file
		}
	}
	return nil
}

func appendFile(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// deliver sends every line after the cursors, in order, and stops at the first failure of a target (counted, logged, tried again at the next kick
// or tick).
func (a *Anchor) deliver() {
	if a.CopyFile == "" && a.Command == "" {
		return
	}
	a.mu.Lock()
	n := a.n
	a.mu.Unlock()
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if a.sentFile >= n && a.sentCmd >= n {
		return
	}
	raw, err := os.ReadFile(a.File)
	if err != nil {
		a.failures++
		a.Log.Error("audit checkpoint file cannot be read for delivery", "err", err)
		return
	}
	lines := bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n"))
	fail := func(what string, err error) {
		a.failures++
		a.Log.Error("audit anchor delivery failed; the line is kept and tried again", "target", what, "behind", n-a.sentFile, "err", err)
	}
	for a.CopyFile != "" && a.sentFile < n && a.sentFile < int64(len(lines)) {
		if err := appendFile(a.CopyFile, append(append([]byte{}, lines[a.sentFile]...), '\n')); err != nil {
			fail("file", err)
			break
		}
		a.sentFile++
	}
	for a.Command != "" && a.sentCmd < n && a.sentCmd < int64(len(lines)) {
		if err := a.runCommand(append(append([]byte{}, lines[a.sentCmd]...), '\n')); err != nil {
			fail("command", err)
			break
		}
		a.sentCmd++
		_ = os.WriteFile(a.File+".sent", []byte(strconv.FormatInt(a.sentCmd, 10)+"\n"), 0o600)
	}
}

func (a *Anchor) runCommand(line []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.Command) // the program the operator named, no shell, the line on stdin
	cmd.Stdin = bytes.NewReader(line)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	return cmd.Run()
}

// ReadCheckpointsLoose reads a copy of the checkpoints that may have gaps (a line it never received, or it started in the middle): every line's
// MAC must verify, the link to the line before is checked only where that line is present, and a missing link is counted as a gap, never an error.
func ReadCheckpointsLoose(path string, key []byte) (out []Checkpoint, gaps int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var c Checkpoint
		if json.Unmarshal(sc.Bytes(), &c) != nil || c.V != 1 || !hmac.Equal([]byte(c.MAC), []byte(c.mac(key))) {
			return out, gaps, fmt.Errorf("line %d does not verify", n)
		}
		if k := len(out); k > 0 && c.Prev != out[k-1].MAC {
			gaps++
		}
		out = append(out, c)
	}
	return out, gaps, sc.Err()
}

// ReadCheckpoints reads and verifies a checkpoint file: every line's MAC and the chain of MACs. It returns the lines that verified and an error
// for the first that did not (a missing file is os.ErrNotExist).
func ReadCheckpoints(path string, key []byte) ([]Checkpoint, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out, _, err := readCheckpointsFrom(f, key)
	return out, err
}

// readCheckpointsFrom is ReadCheckpoints on an open file, read from its start.
func readCheckpointsFrom(f *os.File, key []byte) ([]Checkpoint, int, error) {
	if _, err := f.Seek(0, 0); err != nil {
		return nil, 0, err
	}
	var out []Checkpoint
	prev := ""
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var c Checkpoint
		if json.Unmarshal(sc.Bytes(), &c) != nil || c.V != 1 || c.Prev != prev || !hmac.Equal([]byte(c.MAC), []byte(c.mac(key))) {
			return out, n, fmt.Errorf("line %d does not verify", n)
		}
		out = append(out, c)
		prev = c.MAC
	}
	return out, n, sc.Err()
}

// ---- the check ----

// CheckOptions says how much to check and against what.
type CheckOptions struct {
	// Tail is how many of the last rows to recompute; 0 means the whole chain. From, when set, starts at that seq instead (the command line).
	Tail int64
	From int64
	// Files are checkpoint files to compare with (the local one and the operator's copy); Key their MAC key.
	Files []string
	// CopyFiles are copies kept elsewhere (audit.anchor_file): they may have gaps, which are reported and never a break; a line they hold that
	// the database contradicts is a break.
	CopyFiles []string
	// RefFile is the checkpoint file the rows refer to (the local one): the last checkpoint a row names must be in it (R154-02).
	RefFile string
	Key     []byte
	Keyed   bool
	// RowKeys verify keyed rows (R155-01); nil on a site without a vault. SealedFn reads the head sealed in the vault (nil: none to compare).
	RowKeys  *RowKeys
	SealedFn func(ctx context.Context) (*Head, error)
	// RowKeyErr is why the row key could not be read from the vault (nil when it could): the result then says row_key_unreadable.
	RowKeyErr error
	// External says whether an anchor outside the server's reach is set (information in the result only).
	External bool
}

const chunk = 2000

// Check recomputes the chain and compares it with the checkpoints. It reads in chunks, so writers are not held up for long. It never changes
// anything. The error is for a failure to read; a broken chain is a Result with State broken.
func (l *Log) Check(ctx context.Context, o CheckOptions) (Result, error) {
	res := Result{State: StateOK, Anchor: "none", Keyed: o.Keyed, At: l.now().UTC(), RowsKeyed: o.RowKeys != nil && o.RowKeys.Current != "", External: o.External}
	var sealed *Head
	if o.SealedFn != nil {
		h, err := o.SealedFn(ctx)
		if err != nil {
			return res, fmt.Errorf("the head sealed in the vault cannot be read: %w", err)
		}
		sealed = h
	}
	var head int64
	_ = l.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM audit_events`).Scan(&head)
	from := int64(1)
	switch {
	case o.From > 1:
		from = o.From
	case o.Tail > 0 && head > o.Tail:
		from = head - o.Tail + 1
	}
	res.Full = from == 1
	prev := ""
	if from > 1 { // the row before the window is not recomputed; the first row of the window must point at its stored hash
		if err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE seq=?`, from-1).Scan(&prev); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}
	}
	expect := from
	var seenKeyed, seenRef bool // the log is keyed / names checkpoints from some row on: after that an unkeyed row or an empty reference is a downgrade
	if from > 1 {
		if err := l.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM audit_events WHERE seq<? AND hv>0), EXISTS(SELECT 1 FROM audit_events WHERE seq<? AND cp_ref<>'')`, from, from).Scan(&seenKeyed, &seenRef); err != nil {
			return res, err
		}
	}
	var refN int64 // the newest checkpoint a row of the window names
	var refMAC string
	bad := func(seq int64, owner, kind, why string) (Result, error) {
		res.State, res.BadSeq, res.BadOwner, res.Kind, res.Reason = StateBroken, seq, owner, kind, why
		return res, nil
	}
	for {
		rows, err := l.db.QueryContext(ctx, `SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash, cp_ref, hv, kid FROM audit_events WHERE seq>=? ORDER BY seq LIMIT ?`, expect, chunk)
		if err != nil {
			return res, err
		}
		n := 0
		for rows.Next() {
			var e Event
			var ts, detail, ph, h, ref, kid string
			var hv int64
			if err := rows.Scan(&e.Seq, &ts, &e.Tenant, &e.Actor, &e.RequestID, &e.Action, &e.Target, &e.Outcome, &detail, &ph, &h, &ref, &hv, &kid); err != nil {
				rows.Close()
				return res, err
			}
			n++
			e.Time, _ = time.Parse(time.RFC3339Nano, ts)
			switch {
			case e.Seq != expect:
				rows.Close()
				return bad(expect, "", "row_missing", fmt.Sprintf("row %d is missing or out of order: the log jumps to row %d", expect, e.Seq))
			case ph != prev:
				rows.Close()
				return bad(e.Seq, e.Tenant, "row_missing", fmt.Sprintf("row %d does not follow row %d: a row was removed or replaced", e.Seq, e.Seq-1))
			}
			want, herr := rowHashWith(o.RowKeys, hv, kid, prev, e, detail, ref)
			switch {
			case errors.Is(herr, errNoRowKey) && o.RowKeyErr != nil:
				rows.Close()
				return bad(e.Seq, e.Tenant, "row_key_unreadable", "the audit row key could not be read from the vault, so rows written with it cannot be checked and no new row is taken until it can be read")
			case errors.Is(herr, errNoRowKey):
				rows.Close()
				return bad(e.Seq, e.Tenant, "row_key_missing", fmt.Sprintf("row %d was written with a key (%s) that this vault does not have: the vault was replaced, emptied or is not the one of this log", e.Seq, kid))
			case herr != nil || want != h:
				rows.Close()
				return bad(e.Seq, e.Tenant, "row_changed", fmt.Sprintf("row %d was changed after it was written", e.Seq))
			case (seenKeyed && hv == 0) || (seenRef && ref == ""):
				rows.Close()
				return bad(e.Seq, e.Tenant, "scheme_downgrade", fmt.Sprintf("row %d is unkeyed or names no checkpoint although the rows before it do: the chain was rewritten from some row on without the vault's keys", e.Seq))
			}
			seenKeyed, seenRef = seenKeyed || hv > 0, seenRef || ref != ""
			if n, mac, ok := parseRef(ref); ok && n >= refN {
				refN, refMAC = n, mac
			}
			prev, expect = h, expect+1
			res.Rows++
			res.HeadSeq, res.HeadHash = e.Seq, h
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return res, err
		}
		if n < chunk {
			break
		}
	}
	// R155-01: the head sealed in the vault. The log must reach it and agree with it: rows cut back (or a database older than the vault) end before it.
	if sealed != nil && sealed.Seq > 0 {
		res.Sealed = true
		var h string
		err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE seq=?`, sealed.Seq).Scan(&h)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			res.Anchor = "mismatch"
			return bad(sealed.Seq, "", "head_rolled_back", fmt.Sprintf("the log ends before row %d, which the vault recorded as the head: rows were cut off, or the database is older than the vault (restored from a backup: `nebula audit reseal --confirm`), or rows not yet on disk were lost in a power failure", sealed.Seq))
		case err != nil:
			return res, err
		case h != sealed.Hash:
			res.Anchor = "mismatch"
			return bad(sealed.Seq, "", "chain_rewritten", fmt.Sprintf("row %d no longer matches the head the vault recorded when it was written: the chain was rewritten", sealed.Seq))
		}
	}
	// R154-02: the last checkpoint the rows name must still be in the checkpoint file. This is what shows a checkpoint file that was cut or
	// removed while the rows stayed; it cannot show rows and file cut together back to an earlier point (docs/AUDIT.md); the sealed head does.
	if o.RefFile != "" && (refN > 0 || res.Sealed) {
		cps, err := ReadCheckpoints(o.RefFile, o.Key)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			res.Anchor = "mismatch"
			return bad(0, "", "checkpoint_altered", "a checkpoint file was altered or cannot be read with this server's key ("+filepath.Base(o.RefFile)+")")
		}
		if refN > 0 && (refN > int64(len(cps)) || cps[refN-1].MAC != refMAC) {
			res.Anchor = "mismatch"
			return bad(0, "", "checkpoint_missing", fmt.Sprintf("the rows name checkpoint %d, which the checkpoint file does not have: the checkpoint file was cut or removed", refN))
		}
		if res.Sealed && (len(cps) == 0 || cps[len(cps)-1].Seq < sealed.Seq) {
			res.Anchor = "mismatch"
			return bad(0, "", "head_rolled_back", fmt.Sprintf("the checkpoint file ends before row %d, which the vault recorded as the head: the checkpoint file was cut or replaced", sealed.Seq))
		}
	}
	// the checkpoints: each recorded (seq, hash) must still be in the database, and the log must not end before the last one
	for _, f := range o.Files {
		if f == "" {
			continue
		}
		cps, err := ReadCheckpoints(f, o.Key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			res.Anchor = "mismatch"
			return bad(0, "", "checkpoint_altered", "a checkpoint file was altered or cannot be read with this server's key ("+filepath.Base(f)+")")
		}
		for _, c := range cps {
			var h string
			err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE seq=?`, c.Seq).Scan(&h)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				res.Anchor = "mismatch"
				if c.Seq > res.HeadSeq || c.Seq > head {
					return bad(c.Seq, "", "tail_removed", fmt.Sprintf("the log ends before row %d, which a checkpoint recorded: the end of the log was removed, or rows that were not yet on disk were lost in a power failure", c.Seq))
				}
				return bad(c.Seq, "", "row_missing", fmt.Sprintf("row %d, which a checkpoint recorded, is missing", c.Seq))
			case err != nil:
				return res, err
			case h != c.Hash:
				res.Anchor = "mismatch"
				return bad(c.Seq, "", "chain_rewritten", fmt.Sprintf("row %d no longer matches the checkpoint taken when it was written: the chain was rewritten", c.Seq))
			}
			res.Marks++
		}
		if res.Marks > 0 {
			res.Anchor = "ok"
		}
	}
	// the copies kept elsewhere: every line must verify by its MAC and agree with the database; a line they never received is information
	for _, f := range o.CopyFiles {
		if f == "" {
			continue
		}
		cps, gaps, err := ReadCheckpointsLoose(f, o.Key)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			res.Anchor = "mismatch"
			return bad(0, "", "checkpoint_altered", "the anchor copy was altered or cannot be read with this server's key ("+filepath.Base(f)+")")
		}
		for _, c := range cps {
			var h string
			err := l.db.QueryRowContext(ctx, `SELECT hash FROM audit_events WHERE seq=?`, c.Seq).Scan(&h)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				res.Anchor = "mismatch"
				return bad(c.Seq, "", "tail_removed", fmt.Sprintf("the log ends before row %d, which the anchor copy recorded: the end of the log was removed, or rows that were not yet on disk were lost in a power failure", c.Seq))
			case err != nil:
				return res, err
			case h != c.Hash:
				res.Anchor = "mismatch"
				return bad(c.Seq, "", "chain_rewritten", fmt.Sprintf("row %d no longer matches the anchor copy taken when it was written: the chain was rewritten", c.Seq))
			}
			res.Marks++
		}
		if len(cps) > 0 && res.Anchor != "mismatch" {
			res.Anchor = "ok"
		}
		if gaps > 0 {
			res.Gaps += gaps
			res.Notes = append(res.Notes, fmt.Sprintf("anchor_gap: the anchor copy %s lacks %d checkpoint line(s) it never received; every line it has verifies", filepath.Base(f), gaps))
		}
	}
	if o.RowKeyErr != nil {
		return bad(0, "", "row_key_unreadable", "the audit row key could not be read from the vault, so the log refuses keyed rows (and takes no new row once it is keyed) until it can be read")
	}
	if !o.External && o.RefFile != "" {
		res.Notes = append(res.Notes, "no_external_anchor: no external anchor is configured (audit.anchor_file or audit.anchor_command), so cutting the log and its checkpoint file together to an earlier point is found only through the head sealed in the vault, which an older copy of the vault would hide")
	}
	if a := l.anchor; a != nil {
		st := a.Status()
		res.Behind, res.Failures = st.Behind, st.Failures
		if st.Behind > 0 {
			res.Notes = append(res.Notes, fmt.Sprintf("anchor_behind: %d checkpoint line(s) are not yet delivered to the anchor file or command; they are kept and tried again", st.Behind))
		}
	}
	return res, nil
}

func parseRef(ref string) (n int64, mac string, ok bool) {
	i := strings.IndexByte(ref, ':')
	if i <= 0 {
		return 0, "", false
	}
	v, err := strconv.ParseInt(ref[:i], 10, 64)
	return v, ref[i+1:], err == nil && v > 0
}

// ---- state and anchor on the Log ----

// SetAnchor makes the log write checkpoints. Call it once, before the first Record.
func (l *Log) SetAnchor(a *Anchor) error {
	if err := a.Start(); err != nil {
		return err
	}
	l.anchor = a
	return nil
}

// CheckAndRecord runs a check, keeps it as the state of the chain, and (only when the chain is sound) writes a checkpoint of its head, so a
// restart always leaves the latest verified head behind. It returns the result and whether the chain just became broken.
func (l *Log) CheckAndRecord(ctx context.Context, o CheckOptions) (Result, bool, error) {
	r, err := l.Check(ctx, o)
	if err != nil {
		return r, false, err
	}
	broke := l.SetResult(r)
	if r.State == StateOK && l.anchor != nil && r.HeadSeq > 0 {
		if err := l.anchor.Write(r.HeadSeq, r.HeadHash); err != nil {
			l.anchor.Log.Error("audit checkpoint not written", "err", err)
		}
	}
	return r, broke, nil
}

// SetCheckHook sets what Observe calls after it keeps a result: the server's alarm path (log line, notice, resolve), the same for every check.
func (l *Log) SetCheckHook(f func(ctx context.Context, r Result, becameBroken bool)) {
	l.stMu.Lock()
	l.onCheck = f
	l.stMu.Unlock()
}

// Observe keeps a result that Check returned as the state of the chain and runs the check hook, so a check from the route (Check now) does what
// the scheduled and start-up checks do: the state word, the notice to the administrators, the resolve of an old notice (p70a).
func (l *Log) Observe(ctx context.Context, r Result) bool {
	broke := l.SetResult(r)
	l.stMu.Lock()
	f := l.onCheck
	l.stMu.Unlock()
	if f != nil {
		f(ctx, r, broke)
	}
	return broke
}

// Options is the check the server runs with its own checkpoint files (tail 0 is the whole chain).
func (l *Log) Options(tail int64) CheckOptions {
	o := CheckOptions{Tail: tail}
	if a := l.anchor; a != nil {
		o.Files, o.CopyFiles, o.RefFile, o.Key, o.Keyed = []string{a.File}, []string{a.CopyFile}, a.File, a.Key, a.Keyed
		o.External = a.CopyFile != "" || a.Command != ""
	}
	o.RowKeys, o.SealedFn, o.RowKeyErr = l.rowKeys, l.sealGet, l.RowKeyError()
	return o
}

// State is the last result the server computed ("unverified" before any).
func (l *Log) State() Result {
	l.stMu.Lock()
	defer l.stMu.Unlock()
	if l.last.State == "" {
		return Result{State: StateUnverified}
	}
	return l.last
}

// SetResult stores a result as the state of the chain and returns whether it changed to broken.
func (l *Log) SetResult(r Result) (becameBroken bool) {
	l.stMu.Lock()
	defer l.stMu.Unlock()
	becameBroken = r.State == StateBroken && l.last.State != StateBroken
	l.last = r
	return becameBroken
}

// OpenReadOnly opens an existing audit database for reading only (the command line): it does not migrate, create or write anything.
func OpenReadOnly(dir string) (*Log, error) {
	p := filepath.Join(dir, "audit.db")
	if _, err := os.Stat(p); err != nil {
		return nil, fmt.Errorf("no audit database at %s", p)
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", "file:"+p+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Log{db: db, now: time.Now}, nil
}

// Tenants lists the tenants that have rows (system rows excluded): who is told when the chain breaks.
func (l *Log) Tenants(ctx context.Context) []string {
	rows, err := l.db.QueryContext(ctx, `SELECT DISTINCT tenant FROM audit_events WHERE tenant<>? ORDER BY tenant`, SystemTenant)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var t string
		if rows.Scan(&t) == nil && !strings.HasPrefix(t, "_") {
			out = append(out, t)
		}
	}
	return out
}

// CheckpointLate says whether the newest head has waited for its checkpoint longer than after (zero turns it off). /healthz reads it.
func (l *Log) CheckpointLate(after time.Duration) bool {
	a := l.anchor
	return a != nil && after > 0 && a.LateFor() > after
}

// SetLateAfter gives the threshold of CheckpointIsLate (read each time, so a configuration change takes effect).
func (l *Log) SetLateAfter(f func() time.Duration) {
	l.stMu.Lock()
	l.lateAfter = f
	l.stMu.Unlock()
}

// DefaultLateAfter is the default of audit.checkpoint_late_after: how long a head may wait for its checkpoint before /healthz says degraded.
const DefaultLateAfter = 2 * time.Minute

// CheckpointIsLate is CheckpointLate with the configured threshold: the instance wide condition /healthz and the notice use.
func (l *Log) CheckpointIsLate() bool {
	l.stMu.Lock()
	f := l.lateAfter
	l.stMu.Unlock()
	return f != nil && l.CheckpointLate(f())
}

// RetryCheckpoint writes the kept head if the checkpoint file lock is free now (the audit watch calls it on every look). It never waits.
func (l *Log) RetryCheckpoint() {
	if a := l.anchor; a != nil {
		a.retryPending()
	}
}
