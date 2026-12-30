package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/vault"
)

const auditUsage = `usage: nebula audit verify [--data DIR] [--from SEQ] [--anchor FILE]
       nebula audit reseal --confirm [--data DIR]

  verify   recompute the hash chain of the audit log (read only: a copy is not needed, nothing is written) and compare it with the
           checkpoints. Prints the rows checked, the head seq and hash, and the first bad row with the reason. Exit code 0: the chain
           is sound and matches every checkpoint; 1: it is broken; 2: it could not be checked.
           --data DIR     the directory that holds audit.db (default: the directory of store.db)
           --from SEQ     start at this row instead of row 1 (the rows before it are not recomputed)
           --anchor FILE  also compare with this copy of the checkpoints (audit.anchor_file is used when set)
  reseal   accept the audit log as it is now after a restore from a backup: the head sealed in the vault is newer than the restored log and
           every later check says head_rolled_back. Stop the server first. Needs the master key (the same --home, --vault-key-file or
           NEBULA_VAULT_MASTER_KEY the server uses). It refuses unless the chain, its checkpoints and its keys are otherwise sound, writes an
           audit row ` + "`audit.reseal`" + ` that names the old and the new head, and seals the new head. Without --confirm it only says what it would do.
The commands accept the serve flags that locate things (--config, --home, --db, --vault-key-file) and the same environment.
What a sound result proves and what it cannot is in docs/AUDIT.md.`

// runAudit implements `nebula audit`. It returns the exit code.
func runAudit(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "verify" && args[0] != "reseal") {
		fmt.Fprintln(stderr, auditUsage)
		return 2
	}
	reseal := args[0] == "reseal"
	fs := flag.NewFlagSet("audit "+args[0], flag.ContinueOnError)
	confirm := fs.Bool("confirm", false, "reseal: do it")
	fs.SetOutput(stderr)
	data := fs.String("data", "", "directory that holds audit.db")
	from := fs.Int64("from", 0, "start at this row")
	anchor := fs.String("anchor", "", "a copy of the checkpoints to compare with")
	config.Default.BindFlags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "nebula audit:", err)
		return 2
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return fail(err)
	}
	dir := *data
	if dir == "" {
		if p := cfg.String("store.db"); p != "" {
			dir = filepath.Dir(p)
		}
	}
	if dir == "" {
		return fail(errors.New("no database directory: give --data DIR or --db / store.db"))
	}
	local := filepath.Join(dir, "audit.checkpoints")
	files := []string{local, cfg.String("audit.anchor_file"), *anchor}
	if reseal {
		return runReseal(cfg, dir, local, *confirm, stdout, stderr)
	}
	al, err := audit.OpenReadOnly(dir)
	if err != nil {
		return fail(err)
	}
	defer al.Close()
	if err := al.CheckSchema(context.Background()); err != nil {
		return fail(err) // an old site that the new server has not upgraded yet: say so, not a raw SQL error
	}
	sec, err := cliAuditSecrets(cfg, dir)
	if err != nil {
		return fail(err)
	}
	defer sec.close()
	r, err := al.Check(context.Background(), audit.CheckOptions{From: *from, Files: []string{local}, CopyFiles: files[1:], RefFile: local, Key: sec.key, Keyed: sec.keyed,
		RowKeys: sec.ring, SealedFn: sec.sealed(), External: cfg.String("audit.anchor_file") != "" || cfg.String("audit.anchor_command") != "" || *anchor != ""})
	if err != nil {
		return fail(err)
	}
	keyed := sec.keyed
	fmt.Fprintf(stdout, "audit log: %s\n", filepath.Join(dir, "audit.db"))
	scope := "the whole chain"
	if !r.Full {
		scope = fmt.Sprintf("from row %d", *from)
	}
	fmt.Fprintf(stdout, "rows checked: %d (%s)\n", r.Rows, scope)
	fmt.Fprintf(stdout, "head: row %d, hash %s\n", r.HeadSeq, r.HeadHash)
	switch {
	case r.Marks > 0:
		fmt.Fprintf(stdout, "checkpoints: %d compared, all match\n", r.Marks)
	case r.Anchor == "mismatch":
		fmt.Fprintln(stdout, "checkpoints: do not match")
	default:
		fmt.Fprintln(stdout, "checkpoints: none found (a rewritten chain or a removed end can only be seen with checkpoints)")
	}
	for _, n := range r.Notes {
		fmt.Fprintln(stdout, "note:", n)
	}
	if !keyed {
		fmt.Fprintln(stdout, "note: this site has no vault master key, so the checkpoint lines are not keyed")
	}
	if !r.RowsKeyed {
		fmt.Fprintln(stdout, "note: the rows are not keyed (no vault row key): an unkeyed chain can be recomputed by anyone who can write audit.db")
	}
	if r.Sealed {
		fmt.Fprintln(stdout, "head sealed in the vault: compared")
	}
	if r.State == audit.StateBroken {
		if r.BadSeq > 0 {
			fmt.Fprintf(stdout, "BROKEN at row %d: %s\n", r.BadSeq, r.Reason)
		} else {
			fmt.Fprintf(stdout, "BROKEN: %s\n", r.Reason)
		}
		return 1
	}
	fmt.Fprintln(stdout, "OK: the chain is sound")
	return 0
}

// auditSecrets is what the command line reads from the vault of the data directory.
type auditSecrets struct {
	key    []byte
	keyed  bool
	ring   *audit.RowKeys
	vault  *vault.Vault
	sealOK bool
}

func (a *auditSecrets) close() {
	if a.vault != nil {
		a.vault.Close()
	}
}

// sealed is the reader of the sealed head (nil without a vault).
func (a *auditSecrets) sealed() func(context.Context) (*audit.Head, error) {
	if a.vault == nil {
		return nil
	}
	return func(ctx context.Context) (*audit.Head, error) { return readSealedHead(ctx, a.vault) }
}

// cliAuditSecrets reads the checkpoint key, the row keys and (through sealed) the sealed head from the vault of the data directory (read only: it
// never makes a key). Without a vault the site cannot have been keyed. When the vault exists and its master key cannot be opened the check
// refuses rather than report every line as altered.
func cliAuditSecrets(cfg *config.Config, dir string) (*auditSecrets, error) {
	unkeyed, _ := audit.DeriveKey(nil)
	out := &auditSecrets{key: unkeyed}
	if _, err := os.Stat(filepath.Join(dir, "vault.db")); err != nil {
		return out, nil
	}
	opts := vaultOptions(cfg, vaultKeyFile(cfg, cfg.String("server.home")))
	prov, err := vault.OpenProvider(opts)
	if err != nil {
		return nil, fmt.Errorf("the checkpoint key is in the vault and the master key cannot be opened (%v): give the same --home, --vault-key-file or NEBULA_VAULT_MASTER_KEY the server uses", err)
	}
	v, err := vault.Open(dir, prov)
	if err != nil {
		return nil, err
	}
	k, keyed, err := auditKey(context.Background(), v, false)
	if err != nil {
		v.Close()
		return nil, fmt.Errorf("the checkpoint key could not be read from the vault: %v", err)
	}
	ring, err := auditRowKeys(context.Background(), v, false)
	if err != nil {
		v.Close()
		return nil, fmt.Errorf("the audit row key could not be read from the vault: %v", err)
	}
	out.key, out.keyed, out.ring, out.vault = k, keyed, ring, v
	return out, nil
}

// runReseal accepts the log as it is after a restore from a backup (R155-01). CLI only, and only with the master key: it opens the vault, which
// an attacker who merely edits audit.db cannot do. The server must be stopped (it would not know the new checkpoint line).
func runReseal(cfg *config.Config, dir, local string, confirm bool, stdout, stderr io.Writer) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "nebula audit reseal:", err)
		return 2
	}
	lk, err := lockDataDir(dir, true) // the running server keeps the checkpoint chain in memory: a second writer would fork it
	if err != nil {
		return fail(err)
	}
	defer lk.Close()
	sec, err := cliAuditSecrets(cfg, dir)
	if err != nil {
		return fail(err)
	}
	defer sec.close()
	if sec.vault == nil {
		return fail(errors.New("this site has no vault, so no head is sealed and there is nothing to reseal"))
	}
	al, err := audit.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer al.Close()
	ctx := context.Background()
	al.SetRowKeys(sec.ring)
	old, err := readSealedHead(ctx, sec.vault)
	if err != nil {
		return fail(err)
	}
	// reseal is for one state only: the log or its checkpoint file ends before the head sealed in the vault (a restore). Sound with a matching
	// head: nothing to do. Broken in any other way: not for reseal, it would hide a real break.
	full := audit.CheckOptions{Files: []string{local}, RefFile: local, Key: sec.key, Keyed: sec.keyed, RowKeys: sec.ring, External: true, SealedFn: sec.sealed()}
	r0, err := al.Check(ctx, full)
	if err != nil {
		return fail(err)
	}
	if r0.State == audit.StateOK {
		fmt.Fprintln(stdout, "Nothing to reseal: the log is sound and the head sealed in the vault matches it.")
		return 0
	}
	if r0.Kind != "head_rolled_back" {
		fmt.Fprintf(stdout, "REFUSED: the log is broken in a way a reseal does not fix (%s: %s). Resealing would hide it.\n", r0.Kind, r0.Reason)
		return 1
	}
	// every check but the sealed head itself: the chain, its keys and the checkpoint file must be sound, or resealing would hide a real break
	r, err := al.Check(ctx, audit.CheckOptions{Files: []string{local}, RefFile: local, Key: sec.key, Keyed: sec.keyed, RowKeys: sec.ring, External: true})
	if err != nil {
		return fail(err)
	}
	if r.State == audit.StateBroken {
		fmt.Fprintf(stdout, "REFUSED: the log is broken for another reason (%s: %s). Resealing would hide it.\n", r.Kind, r.Reason)
		return 1
	}
	seq, hash, err := al.Head(ctx)
	if err != nil {
		return fail(err)
	}
	oldSeq, oldHash := int64(0), ""
	if old != nil {
		oldSeq, oldHash = old.Seq, old.Hash
	}
	fmt.Fprintf(stdout, "sealed head in the vault: row %d\nhead of the log now:     row %d\n", oldSeq, seq)
	if !confirm {
		fmt.Fprintln(stdout, "Nothing was changed. Run again with --confirm (server stopped) to seal the head of the log as it is and record that in the audit log.")
		return 2
	}
	a := &audit.Anchor{File: local, Key: sec.key, Keyed: sec.keyed, Every: 0, Log: slog.New(slog.NewTextHandler(stderr, nil)),
		Seal: func(s int64, h string) error {
			return writeSealedHead(ctx, sec.vault, audit.Head{Seq: s, Hash: h, At: time.Now().UTC().Format(time.RFC3339)})
		}}
	if err := al.SetAnchor(a); err != nil {
		return fail(err)
	}
	if err := al.Record(ctx, audit.Entry{Action: "audit.reseal", Target: "audit", Tenant: audit.SystemTenant, Actor: "cli",
		Detail: map[string]any{"oldSealedSeq": oldSeq, "oldSealedHash": oldHash, "headSeqBefore": seq, "headHashBefore": hash}}); err != nil {
		return fail(err)
	}
	nseq, nhash, err := al.Head(ctx)
	if err != nil {
		return fail(err)
	}
	if err := a.Write(nseq, nhash); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "RESEALED: the head is now row %d (audit row %d `audit.reseal` names the old head, row %d)\n", nseq, nseq, oldSeq)
	return 0
}
