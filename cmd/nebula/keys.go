package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/vault"
)

const keysUsage = `usage: nebula keys <command> [flags]

  init     create the vault master key file (mode 0600) if it does not exist. Default location: vault.key_file,
           else the user's config directory (nebula/vault.key). --print only prints a new base64 master key for
           vault.master_key / NEBULA_VAULT_MASTER_KEY and writes nothing. Existing keys are never overwritten.
  status   show the master key ids and how many stored credentials each one wraps (no key material is printed)
  rotate   add a new master key (key file) or use the configured one (vault.master_key), re-wrap every data key
           under it. --reencrypt also gives every credential a new data key. --prune removes master keys that
           wrap nothing any more from the key file.

Back up the key file separately from the database. Without it the stored credentials cannot be read.
The commands accept the serve flags that locate things (--config, --home, --db, --vault-key-file) and the same environment.`

// runKeys implements `nebula keys`. It returns the process exit code. It never prints key material, except
// `keys init --print`, whose whole purpose is to print one new random key.
func runKeys(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, keysUsage)
		return 2
	}
	cmd := args[0]
	if cmd != "init" && cmd != "status" && cmd != "rotate" {
		fmt.Fprintln(stderr, keysUsage)
		return 2
	}
	fs := flag.NewFlagSet("keys "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	printOnly := fs.Bool("print", false, "init: print a new base64 master key and write nothing")
	reencrypt := fs.Bool("reencrypt", false, "rotate: also give every credential a new data key")
	prune := fs.Bool("prune", false, "rotate: remove master keys that wrap nothing from the key file")
	config.Default.BindFlags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "nebula keys:", err)
		return 1
	}
	if cmd == "init" && *printOnly {
		k, err := vault.GenerateMasterKey()
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, k)
		return 0
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return fail(err)
	}
	opts := vaultOptions(cfg, cfg.String("vault.key_file"))
	if cmd == "init" {
		path := opts.KeyFile
		if path == "" {
			if path, err = vault.DefaultKeyFile(); err != nil {
				return fail(err)
			}
		}
		if _, err := os.Stat(path); err == nil {
			fmt.Fprintln(stdout, "master key file already exists, left unchanged:", path)
			return 0
		}
		if _, err := vault.OpenLocalProvider(path); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "created master key file (mode 0600):", path)
		if opts.KeyFile == "" {
			fmt.Fprintln(stdout, "nebula serve finds it automatically; to use another path set vault.key_file or NEBULA_VAULT_KEY_FILE")
		}
		fmt.Fprintln(stdout, "back it up separately from the database: without it stored credentials cannot be read")
		return 0
	}
	opts.KeyFile = vaultKeyFile(cfg, cfg.String("server.home"))
	prov, err := vault.OpenProvider(opts)
	if err != nil {
		return fail(err)
	}
	dbDir := ""
	if p := cfg.String("store.db"); p != "" {
		dbDir = filepath.Dir(p)
	}
	if dbDir == "" {
		return fail(errors.New("no database configured (--db / store.db): nothing to inspect or rotate"))
	}
	v, err := vault.Open(dbDir, prov)
	if err != nil {
		return fail(err)
	}
	defer v.Close()
	ctx := context.Background()
	switch cmd {
	case "status":
		printUsage(stdout, prov, v)
	case "rotate":
		n, err := rotateMaster(ctx, prov, v)
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "re-wrapped %d data key(s) under master key %s\n", n, prov.CurrentKeyID())
		if *reencrypt {
			n, err := v.ReencryptAll(ctx)
			if err != nil {
				return fail(err)
			}
			fmt.Fprintf(stdout, "gave %d credential(s) a new data key\n", n)
		}
		if *prune {
			lp, ok := prov.(*vault.LocalProvider)
			if !ok {
				return fail(errors.New("--prune applies to the key file; remove retired keys from vault.previous_master_keys instead"))
			}
			use, err := v.KeyUsage(ctx)
			if err != nil {
				return fail(err)
			}
			gone, err := lp.Prune(use)
			if err != nil {
				return fail(err)
			}
			fmt.Fprintf(stdout, "removed %d unused master key(s) from the key file: %s\n", len(gone), strings.Join(gone, ", "))
		}
		printUsage(stdout, prov, v)
	}
	return 0
}

func printUsage(w io.Writer, prov vault.KeyProvider, v *vault.Vault) {
	use, err := v.KeyUsage(context.Background())
	if err != nil {
		fmt.Fprintln(w, "usage unavailable:", err)
		return
	}
	ids := make([]string, 0, len(use))
	for id := range use {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	fmt.Fprintln(w, "current master key:", prov.CurrentKeyID())
	for _, id := range ids {
		mark := ""
		if id == prov.CurrentKeyID() {
			mark = " (current)"
		}
		fmt.Fprintf(w, "  %s wraps %d data key(s)%s\n", id, use[id], mark)
	}
	if len(ids) == 0 {
		fmt.Fprintln(w, "  no stored credentials")
	}
}
