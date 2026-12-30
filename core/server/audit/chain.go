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
	"strings"
	"sync"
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
	State    string    `json:"state"`            // ok | broken | unverified
	Rows     int64     `json:"rowsChecked"`      // rows whose hash was recomputed
	Full     bool      `json:"full"`             // the whole chain from seq 1, not only its tail
	HeadSeq  int64     `json:"headSeq"`          // the last row the check saw
	HeadHash string    `json:"headHash"`         //
	BadSeq   int64     `json:"firstBadSeq"`      // the first row that does not follow (0 when none)
	Reason   string    `json:"reason,omitempty"` // plain words
	Kind     string    `json:"kind,omitempty"`   // row_changed | row_missing | tail_removed | chain_rewritten | checkpoint_altered
	Anchor   string    `json:"anchor"`           // none | ok | mismatch: what the checkpoints said
	Marks    int       `json:"checkpoints"`      // checkpoint lines compared
	Keyed    bool      `json:"checkpointKeyed"`  // the checkpoint MACs use a server secret (without one they only guard against accident)
	At       time.Time `json:"checkedAt"`
	BadOwner string    `json:"-"` // tenant of the first bad row, so the route can say it only to that tenant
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
// every line where the server's writer cannot rewrite it (another mount, a command that posts it). A failure there is logged, never fatal.
type Anchor struct {
	File     string
	CopyFile string
	Command  string
	Key      []byte
	Keyed    bool
	Every    int64
	Log      *slog.Logger

	mu   sync.Mutex
	last string // MAC of the last line written
	out  chan []byte
	wg   sync.WaitGroup
}

// Start reads the last MAC of the file and starts the copy worker.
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
		a.last = cps[n-1].MAC
	}
	a.out = make(chan []byte, 8)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		for line := range a.out {
			a.copyOut(line)
		}
	}()
	return nil
}

// Stop ends the copy worker after it has sent what is queued.
func (a *Anchor) Stop() {
	if a.out != nil {
		close(a.out)
		a.wg.Wait()
		a.out = nil
	}
}

// Write appends one checkpoint of (seq, hash).
func (a *Anchor) Write(seq int64, hash string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := Checkpoint{V: 1, Seq: seq, Hash: hash, At: time.Now().UTC().Format(time.RFC3339), Prev: a.last}
	c.MAC = c.mac(a.Key)
	line, _ := json.Marshal(c)
	line = append(line, '\n')
	if err := appendFile(a.File, line); err != nil {
		return err
	}
	a.last = c.MAC
	if a.out != nil {
		select {
		case a.out <- line:
		default:
			a.Log.Warn("audit checkpoint copy is behind; a line was not forwarded")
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

func (a *Anchor) copyOut(line []byte) {
	if a.CopyFile != "" {
		if err := appendFile(a.CopyFile, line); err != nil {
			a.Log.Error("audit anchor file not written", "err", err)
		}
	}
	if a.Command != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, a.Command) // the program the operator named, no shell, the line on stdin
		cmd.Stdin = bytes.NewReader(line)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		if err := cmd.Run(); err != nil {
			a.Log.Error("audit anchor command failed", "err", err)
		}
	}
}

// ReadCheckpoints reads and verifies a checkpoint file: every line's MAC and the chain of MACs. It returns the lines that verified and an error
// for the first that did not (a missing file is os.ErrNotExist).
func ReadCheckpoints(path string, key []byte) ([]Checkpoint, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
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
			return out, fmt.Errorf("line %d does not verify", n)
		}
		out = append(out, c)
		prev = c.MAC
	}
	return out, sc.Err()
}

// ---- the check ----

// CheckOptions says how much to check and against what.
type CheckOptions struct {
	// Tail is how many of the last rows to recompute; 0 means the whole chain. From, when set, starts at that seq instead (the command line).
	Tail int64
	From int64
	// Files are checkpoint files to compare with (the local one and the operator's copy); Key their MAC key.
	Files []string
	Key   []byte
	Keyed bool
}

const chunk = 2000

// Check recomputes the chain and compares it with the checkpoints. It reads in chunks, so writers are not held up for long. It never changes
// anything. The error is for a failure to read; a broken chain is a Result with State broken.
func (l *Log) Check(ctx context.Context, o CheckOptions) (Result, error) {
	res := Result{State: StateOK, Anchor: "none", Keyed: o.Keyed, At: l.now().UTC()}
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
	bad := func(seq int64, owner, kind, why string) (Result, error) {
		res.State, res.BadSeq, res.BadOwner, res.Kind, res.Reason = StateBroken, seq, owner, kind, why
		return res, nil
	}
	for {
		rows, err := l.db.QueryContext(ctx, `SELECT seq, ts, tenant, actor, request_id, action, target, outcome, detail, prev_hash, hash FROM audit_events WHERE seq>=? ORDER BY seq LIMIT ?`, expect, chunk)
		if err != nil {
			return res, err
		}
		n := 0
		for rows.Next() {
			var e Event
			var ts, detail, ph, h string
			if err := rows.Scan(&e.Seq, &ts, &e.Tenant, &e.Actor, &e.RequestID, &e.Action, &e.Target, &e.Outcome, &detail, &ph, &h); err != nil {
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
			case hashRow(prev, e, detail) != h:
				rows.Close()
				return bad(e.Seq, e.Tenant, "row_changed", fmt.Sprintf("row %d was changed after it was written", e.Seq))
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
	return res, nil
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

// Options is the check the server runs with its own checkpoint files (tail 0 is the whole chain).
func (l *Log) Options(tail int64) CheckOptions {
	o := CheckOptions{Tail: tail}
	if a := l.anchor; a != nil {
		o.Files, o.Key, o.Keyed = []string{a.File, a.CopyFile}, a.Key, a.Keyed
	}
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
