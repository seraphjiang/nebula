package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

// Tamper evidence for the audit log (R153-01, docs/AUDIT.md): checkpoints next to the database (and, set by the operator, a copy where the
// server's writer cannot rewrite them), a check of the last rows at start, a full check on a slow schedule, and the state word. The file name
// sorts after wire_extstore (which opens the log), wire_vault (the key) and wire_notify (the notices).
func init() {
	config.Default.Register(
		config.Key{Name: "audit.verify_interval", Type: config.Duration, Default: 24 * time.Hour, Min: ptr(int64(0)), Hot: true,
			Description: "How often the server verifies the whole audit chain in the background (0 turns it off). The result is written as an audit event `audit.verify`; a break is logged as an error, raises a notice to the administrators and turns /healthz to degraded (no detail there). `nebula audit verify` and GET /v1/audit/verify check on demand (docs/AUDIT.md)."},
		config.Key{Name: "audit.watch_first_look", Type: config.Duration, Default: 2 * time.Second, Min: ptr(int64(0)), Env: "NEBULA_AUDIT_WATCH_FIRST_LOOK",
			Description: "How long after start the audit watch first looks at the state of the chain to raise or close the notices (the notification service is not ready earlier than the first moments). Later looks are every 30 seconds. The watch logs `audit watch pass` at debug level after each look, with ready=true once the notices could be written."},
		config.Key{Name: "audit.checkpoint_late_after", Type: config.Duration, Default: audit.DefaultLateAfter, Min: ptr(int64(0)), Hot: true, Env: "NEBULA_AUDIT_CHECKPOINT_LATE_AFTER",
			Description: "How long the newest audit head may wait for its checkpoint because another process holds the checkpoint file lock before /healthz says degraded and the administrators get the notice audit.checkpoint_late (0 turns it off). Audit writes never wait for that lock: the head is kept and written when the lock is free."},
		config.Key{Name: "audit.watch_every", Type: config.Duration, Default: 30 * time.Second, Min: ptr(int64(0)), Env: "NEBULA_AUDIT_WATCH_EVERY",
			Description: "How often the audit watch looks at the state of the chain, the row key and the checkpoint lateness to raise or close the notices (and runs the scheduled check when it is due)."},
		config.Key{Name: "audit.verify_startup_rows", Type: config.Int, Default: 5000, Env: "NEBULA_AUDIT_VERIFY_STARTUP_ROWS", Min: ptr(int64(0)),
			Description: "How many of the last audit rows the server recomputes at start, and compares with the checkpoints (0: no check at start; the state stays unverified until the first scheduled check)."},
		config.Key{Name: "audit.checkpoint_every", Type: config.Int, Default: 1000, Env: "NEBULA_AUDIT_CHECKPOINT_EVERY", Min: ptr(int64(0)),
			Description: "Write a checkpoint (head seq and hash with a keyed MAC) to <db dir>/audit.checkpoints every this many audit rows, and at start and shutdown (0: only at start and shutdown). Needs a database directory."},
		config.Key{Name: "audit.anchor_file", Type: config.String, Env: "NEBULA_AUDIT_ANCHOR_FILE",
			Description: "A second file that gets every checkpoint line, for a place the server's writer cannot rewrite (another mount, a write-once or append-only file). The protection is that the server cannot edit it; a path the server can rewrite adds little (docs/AUDIT.md)."},
		config.Key{Name: "audit.anchor_command", Type: config.String, Env: "NEBULA_AUDIT_ANCHOR_COMMAND",
			Description: "A program (path, no shell, no arguments) that receives every checkpoint line on standard input, to post it somewhere the server's writer cannot rewrite. It runs with only PATH in its environment and is stopped after 15 seconds; a failure is logged and never stops the server."},
	)
	RegisterServeModule(ServeModule{Name: "xauditchain", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			if env.Services == nil || env.Services.Audit == nil || env.Config == nil {
				return httpapi.Module{}, nil, nil
			}
			w := &auditWatch{al: env.Services.Audit, cfg: env.Config, log: env.Log}
			if w.log == nil {
				w.log = slog.Default()
			}
			currentAudit = w.al
			key, keyed, err := auditKey(context.Background(), env.Services.Secrets, true)
			if err != nil {
				w.log.Error("the audit checkpoint key could not be read from the vault; checkpoints are not keyed", "err", err)
				key, _ = audit.DeriveKey(nil)
				keyed = false
			}
			// R155-01: keyed row hashes (a separate vault secret) and the head sealed in the vault.
			ring, rerr := auditRowKeys(context.Background(), env.Services.Secrets, true)
			if rerr != nil {
				w.log.Error("the audit row key could not be read from the vault; new rows are not keyed (and are refused if the log is already keyed)", "err", rerr)
				ring = nil
				w.al.SetRowKeyError(rerr) // /healthz degraded, the route says why, the administrators get a notice (R156)
				w.keyNotice = true
			}
			w.al.SetRowKeys(ring)
			w.al.SetLateAfter(func() time.Duration { return env.Config.Duration("audit.checkpoint_late_after") })
			w.al.SetCheckHook(func(ctx context.Context, r audit.Result, broke bool) { w.after(ctx, r, broke, "route") })
			if ring == nil && env.Services.Secrets == nil {
				w.log.Warn("the audit rows have no vault key to be keyed with: they guard against accident, not against someone who edits the file")
			}
			var seal func(int64, string) error
			if sec := env.Services.Secrets; sec != nil {
				w.al.SetSealedHead(func(ctx context.Context) (*audit.Head, error) { return readSealedHead(ctx, sec) })
				seal = func(seq int64, hash string) error {
					return writeSealedHead(context.Background(), sec, audit.Head{Seq: seq, Hash: hash, At: time.Now().UTC().Format(time.RFC3339)})
				}
			}
			if env.DBDir != "" {
				a := &audit.Anchor{Seal: seal, File: filepath.Join(env.DBDir, "audit.checkpoints"), CopyFile: env.Config.String("audit.anchor_file"), Command: env.Config.String("audit.anchor_command"),
					Key: key, Keyed: keyed, Every: env.Config.Int("audit.checkpoint_every"), Log: w.log}
				if err := w.al.SetAnchor(a); err != nil {
					return httpapi.Module{}, nil, err
				}
				if !keyed {
					w.log.Warn("the audit checkpoints have no server secret to be keyed with (no vault key yet): they guard against accident, not against someone who edits the files")
				}
			}
			n := env.Config.Int("audit.verify_startup_rows")
			if sec := env.Services.Secrets; sec != nil && n == 0 {
				if h, err := readSealedHead(context.Background(), sec); err == nil && h == nil {
					n = 1 // no head is sealed yet (first start after the upgrade): a short check, whose checkpoint seals it
				}
			}
			if n > 0 {
				w.verify(context.Background(), n, "startup")
			}
			ctx, cancel := context.WithCancel(context.Background())
			w.stop = cancel
			w.wg.Add(1)
			go func() { defer w.wg.Done(); w.loop(ctx) }()
			return httpapi.Module{}, closerFunc(func() error { cancel(); w.wg.Wait(); return nil }), nil
		}
	}})
}

// currentAudit is the audit log of this server (nil when none): /healthz reads the state word from it.
var currentAudit *audit.Log

// auditChainBroken is the instance wide condition that turns /healthz to degraded: the state word only, never a detail.
func auditChainBroken() bool {
	return currentAudit != nil && (currentAudit.State().State == audit.StateBroken || currentAudit.RowKeyError() != nil || currentAudit.CheckpointIsLate())
}

// auditKeyName is the vault secret that holds the checkpoint key: 32 random bytes made once. It lives in the vault, sealed by the master key that is kept
// apart from the database, and it survives a master key rotation (the vault re-wraps it). The checkpoint key is not derived from the master key
// file itself, which changes when the master key is rotated.
const auditKeyName = "audit/checkpoint-key"

// auditKey reads the checkpoint key from the vault, making and storing it when create is set and there is none. Without a vault the key is the
// unkeyed constant (keyed false): the checkpoints then only guard against accident.
func auditKey(ctx context.Context, sec datasource.Secrets, create bool) (key []byte, keyed bool, err error) {
	if sec == nil {
		k, _ := audit.DeriveKey(nil)
		return k, false, nil
	}
	ctx = tenant.WithPrincipal(ctx, tenant.Principal{TenantID: audit.SystemTenant, UserID: "system", AuthMethod: tenant.AuthService})
	got, err := sec.Get(ctx, auditKeyName)
	if errors.Is(err, vault.ErrNotFound) {
		if !create {
			k, _ := audit.DeriveKey(nil)
			return k, false, nil
		}
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, false, err
		}
		got = map[string]string{"key": hex.EncodeToString(b)}
		if err := sec.Put(ctx, auditKeyName, got); err != nil {
			return nil, false, err
		}
	} else if err != nil {
		return nil, false, err
	}
	k, keyed := audit.DeriveKey([]byte(got["key"]))
	return k, keyed, nil
}

// auditRowKeyName and auditSealName are the vault secrets of R155-01: the ring of row keys, and the head sealed at each checkpoint. Both live
// under the system workspace and are written without an audit row (the vault does not record one), so sealing never recurses into the log.
const (
	auditRowKeyName = "audit/row-key"
	auditSealName   = "audit/sealed-head"
)

func systemCtx(ctx context.Context) context.Context {
	return tenant.WithPrincipal(ctx, tenant.Principal{TenantID: audit.SystemTenant, UserID: "system", AuthMethod: tenant.AuthService})
}

// auditRowKeys reads the ring of row keys, making and storing one when create is set and there is none. Without a vault, or without a stored ring
// when create is false, the ring is nil (rows are unkeyed).
func auditRowKeys(ctx context.Context, sec datasource.Secrets, create bool) (*audit.RowKeys, error) {
	if sec == nil {
		return nil, nil
	}
	ctx = systemCtx(ctx)
	got, err := sec.Get(ctx, auditRowKeyName)
	if errors.Is(err, vault.ErrNotFound) {
		if !create {
			return nil, nil
		}
		r, err := audit.NewRowKeys()
		if err != nil {
			return nil, err
		}
		if err := sec.Put(ctx, auditRowKeyName, r.Values()); err != nil {
			return nil, err
		}
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	return audit.ParseRowKeys(got)
}

// readSealedHead returns the sealed head, or nil when there is none yet.
func readSealedHead(ctx context.Context, sec datasource.Secrets) (*audit.Head, error) {
	got, err := sec.Get(systemCtx(ctx), auditSealName)
	if errors.Is(err, vault.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seq, perr := strconv.ParseInt(got["seq"], 10, 64)
	if perr != nil || got["hash"] == "" {
		return nil, errors.New("the sealed audit head in the vault is not valid")
	}
	return &audit.Head{Seq: seq, Hash: got["hash"], At: got["at"]}, nil
}

func writeSealedHead(ctx context.Context, sec datasource.Secrets, h audit.Head) error {
	return sec.Put(systemCtx(ctx), auditSealName, map[string]string{"seq": strconv.FormatInt(h.Seq, 10), "hash": h.Hash, "at": h.At})
}

type auditWatch struct {
	al   *audit.Log
	cfg  *config.Config
	log  *slog.Logger
	stop context.CancelFunc
	wg   sync.WaitGroup

	mu           sync.Mutex
	lastFull     time.Time
	pending      bool // a break that no notice has been sent for yet
	passes       int  // looks done by the loop (only the loop touches it)
	lateNotified bool // the checkpoint lateness notice was raised and not yet closed
	keyNotice    bool // the row key could not be read at start and no notice has been sent for it yet
}

// verify runs a check (tail rows, 0 for all), keeps the state, writes the audit event and raises the alarm on a break.
func (w *auditWatch) verify(ctx context.Context, tail int64, trigger string) audit.Result {
	r, broke, err := w.al.CheckAndRecord(ctx, w.al.Options(tail))
	if err != nil {
		w.log.Error("audit chain check could not run", "trigger", trigger, "err", err)
		return r
	}
	out := "ok"
	if r.State == audit.StateBroken {
		out = "failed"
	}
	_ = w.al.Record(ctx, audit.Entry{Action: "audit.verify", Target: "audit", Outcome: out, Tenant: audit.SystemTenant, Actor: "system",
		Detail: map[string]any{"trigger": trigger, "state": r.State, "rows": r.Rows, "full": r.Full, "headSeq": r.HeadSeq, "firstBadSeq": r.BadSeq, "kind": r.Kind, "checkpoints": r.Marks, "anchor": r.Anchor}})
	w.after(ctx, r, broke, trigger)
	return r
}

// after is what every check that ran leads to, whoever started it (schedule, start, the verify route): resolve what no longer holds, and on a
// break log it and raise the notice once (p70a, p23-1).
func (w *auditWatch) after(ctx context.Context, r audit.Result, broke bool, trigger string) {
	w.resolveOpen(ctx)
	if r.State == audit.StateBroken {
		w.log.Error("AUDIT LOG INTEGRITY CHECK FAILED: the audit log was changed outside the server or its end was removed. Run `nebula audit verify` on the server and treat this as a security incident.",
			"trigger", trigger, "kind", r.Kind, "firstBadSeq", r.BadSeq, "reason", r.Reason)
		if broke {
			w.mu.Lock()
			w.pending = true
			w.mu.Unlock()
		}
		w.notify()
	}
}

// resolveOpen marks the notices in the inbox resolved whose condition no longer holds (R157-03): the chain notice when the last check came back
// sound, the row key notice when the row key reads. It looks at the state, not at a change of it inside this process, so it also closes the
// notices of an earlier process (stop, restore or reseal, start). It is idempotent, and does nothing until the notification service exists:
// the loop calls it again.
func (w *auditWatch) resolveOpen(ctx context.Context) {
	if currentNotify == nil {
		return
	}
	st := w.al.State().State
	keyOK := w.al.RowKeyError() == nil
	if st != audit.StateOK && keyOK {
		return
	}
	for _, tn := range w.al.Tenants(ctx) {
		if st == audit.StateOK {
			currentNotify.ResolveNotices(ctx, tn, "audit.chain_broken")
		}
		if keyOK {
			currentNotify.ResolveNotices(ctx, tn, "audit.row_key_unreadable")
		}
	}
}

// notify tells the administrators of every workspace once per break, as soon as the notification service exists.
func (w *auditWatch) notify() {
	w.mu.Lock()
	if currentNotify == nil || (!w.pending && !w.keyNotice) {
		w.mu.Unlock()
		return
	}
	keyOnly := w.keyNotice
	chain := w.pending
	w.pending, w.keyNotice = false, false
	w.mu.Unlock()
	r := w.al.State()
	ctx := context.Background()
	tenants := w.al.Tenants(ctx)
	if keyOnly {
		for _, tn := range tenants {
			currentNotify.Notice(ctx, tn, "audit-rowkey:"+tn, "audit.row_key_unreadable", map[string]any{"link": "/"}, "", true)
		}
	}
	if chain && r.Kind != "row_key_unreadable" { // an unreadable key is its own notice, not a sign of tampering
		for _, tn := range tenants {
			currentNotify.Notice(ctx, tn, "audit-chain:"+tn+":"+r.Kind+":"+strconv.FormatInt(r.BadSeq, 10), "audit.chain_broken", map[string]any{"link": "/"}, "", true)
		}
	}
}

func (w *auditWatch) loop(ctx context.Context) {
	t := time.NewTimer(w.cfg.Duration("audit.watch_first_look")) // the first look is early: a break found at start and a notice of an earlier process are handled at once
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			t.Reset(max(w.cfg.Duration("audit.watch_every"), 10*time.Millisecond))
		}
		w.pass(ctx)
	}
}

// pass is one look of the watch: it closes and raises the notices from the state, and runs the scheduled check when it is due.
func (w *auditWatch) pass(ctx context.Context) {
	ready := currentNotify != nil
	w.resolveOpen(ctx)
	w.notify()             // a break found at start waits here for the notification service
	w.al.RetryCheckpoint() // a head that waited for the file lock is written as soon as it is free
	w.checkLate(ctx)
	w.passes++
	w.log.Debug("audit watch pass", "n", w.passes, "ready", ready) // the barrier tests wait on: the notices are settled once ready is true
	iv := w.cfg.Duration("audit.verify_interval")
	w.mu.Lock()
	due := iv > 0 && time.Since(w.lastFull) >= iv
	if due {
		w.lastFull = time.Now()
	}
	w.mu.Unlock()
	if due {
		w.verify(ctx, 0, "schedule")
	}
}

// checkLate raises audit.checkpoint_late once when the newest head has waited for its checkpoint longer than audit.checkpoint_late_after, and closes it
// from the state when the head is written (R160-01). A notice that was read is not raised again for the same episode.
func (w *auditWatch) checkLate(ctx context.Context) {
	if currentNotify == nil {
		return
	}
	late := w.al.CheckpointIsLate()
	w.mu.Lock()
	raise := late && !w.lateNotified
	if late {
		w.lateNotified = true
	}
	w.mu.Unlock()
	switch {
	case raise:
		for _, tn := range w.al.Tenants(ctx) {
			currentNotify.Notice(ctx, tn, "audit-late:"+tn, "audit.checkpoint_late", map[string]any{"link": "/"}, "", true)
		}
	case !late:
		w.mu.Lock()
		w.lateNotified = false
		w.mu.Unlock()
		for _, tn := range w.al.Tenants(ctx) {
			currentNotify.ResolveNotices(ctx, tn, "audit.checkpoint_late")
		}
	}
}
