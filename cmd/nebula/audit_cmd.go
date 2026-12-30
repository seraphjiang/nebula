package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/vault"
)

const auditUsage = `usage: nebula audit verify [--data DIR] [--from SEQ] [--anchor FILE]

  verify   recompute the hash chain of the audit log (read only: a copy is not needed, nothing is written) and compare it with the
           checkpoints. Prints the rows checked, the head seq and hash, and the first bad row with the reason. Exit code 0: the chain
           is sound and matches every checkpoint; 1: it is broken; 2: it could not be checked.
           --data DIR     the directory that holds audit.db (default: the directory of store.db)
           --from SEQ     start at this row instead of row 1 (the rows before it are not recomputed)
           --anchor FILE  also compare with this copy of the checkpoints (audit.anchor_file is used when set)
The commands accept the serve flags that locate things (--config, --home, --db, --vault-key-file) and the same environment.
What a sound result proves and what it cannot is in docs/AUDIT.md.`

// runAudit implements `nebula audit`. It returns the exit code.
func runAudit(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "verify" {
		fmt.Fprintln(stderr, auditUsage)
		return 2
	}
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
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
	al, err := audit.OpenReadOnly(dir)
	if err != nil {
		return fail(err)
	}
	defer al.Close()
	local := filepath.Join(dir, "audit.checkpoints")
	files := []string{local, cfg.String("audit.anchor_file"), *anchor}
	key, keyed, err := cliAuditKey(cfg, dir, files)
	if err != nil {
		return fail(err)
	}
	r, err := al.Check(context.Background(), audit.CheckOptions{From: *from, Files: []string{local}, CopyFiles: files[1:], RefFile: local, Key: key, Keyed: keyed})
	if err != nil {
		return fail(err)
	}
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

// cliAuditKey reads the checkpoint key from the vault of the data directory (read only: it never makes one). Without a master key or a stored
// key the checkpoints cannot have been keyed; when a checkpoint file exists and the key cannot be read, the check refuses rather than report
// every line as altered.
func cliAuditKey(cfg *config.Config, dir string, files []string) ([]byte, bool, error) {
	unkeyed, _ := audit.DeriveKey(nil)
	if _, err := os.Stat(filepath.Join(dir, "vault.db")); err != nil {
		return unkeyed, false, nil
	}
	opts := vaultOptions(cfg, vaultKeyFile(cfg, cfg.String("server.home")))
	prov, err := vault.OpenProvider(opts)
	if err != nil {
		return nil, false, fmt.Errorf("the checkpoint key is in the vault and the master key cannot be opened (%v): give the same --home, --vault-key-file or NEBULA_VAULT_MASTER_KEY the server uses", err)
	}
	v, err := vault.Open(dir, prov)
	if err != nil {
		return nil, false, err
	}
	defer v.Close()
	k, keyed, err := auditKey(context.Background(), v, false)
	if err != nil {
		return nil, false, fmt.Errorf("the checkpoint key could not be read from the vault: %v", err)
	}
	return k, keyed, nil
}
