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
	"nebula.dev/nebula/core/server/auth"
	"nebula.dev/nebula/core/server/config"
)

const authUsage = `usage: nebula auth unlock <username> [--tenant NAME] [--data DIR]

  unlock   clear the sign-in lock and wrong-password count of a sign-in name, and the confirmation counter of that person. Five wrong
           passwords lock a name for 15 minutes whoever sends them, so a sole administrator can be kept out; this is the way back in.
           It runs on the server host against the data directory (the server may keep running), needs no session, never creates a
           database and never prints a password or a key. It writes an audit row ` + "`access.user.unlock`" + ` (actor cli) before it clears anything, so
           it needs the same --home, --vault-key-file or NEBULA_VAULT_MASTER_KEY the server uses when the site has a vault.
           --tenant NAME  the workspace of the person (default: identity.tenant)
           --data DIR     the directory that holds auth.db (default: the directory of store.db)
           Exit code 0: cleared (or nothing was locked); 1: no such person; 2: it could not run.
The command accepts the serve flags that locate things (--config, --home, --db, --vault-key-file) and the same environment.`

// runAuth implements `nebula auth` (R158-03). It returns the exit code.
func runAuth(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "unlock" {
		fmt.Fprintln(stderr, authUsage)
		return 2
	}
	fs := flag.NewFlagSet("auth unlock", flag.ContinueOnError)
	fs.SetOutput(stderr)
	data := fs.String("data", "", "directory that holds auth.db")
	tn := fs.String("tenant", "", "workspace of the person")
	config.Default.BindFlags(fs)
	// flags may come before or after the name
	var words []string
	for rest := args[1:]; len(rest) > 0; {
		if err := fs.Parse(rest); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		rest = fs.Args()
		if len(rest) > 0 {
			words = append(words, rest[0])
			rest = rest[1:]
		}
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "nebula auth unlock:", err)
		return 2
	}
	if len(words) != 1 {
		fmt.Fprintln(stderr, authUsage)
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
	if _, err := os.Stat(filepath.Join(dir, "auth.db")); err != nil {
		return fail(fmt.Errorf("cannot open the sign-in database %s: %v", filepath.Join(dir, "auth.db"), err))
	}
	tenantID := *tn
	if tenantID == "" {
		tenantID = cfg.String("identity.tenant")
	}
	if tenantID == "" {
		tenantID = "default"
	}
	sec, err := cliAuditSecrets(cfg, dir)
	if err != nil {
		return fail(err)
	}
	defer sec.close()
	al, err := audit.Open(dir)
	if err != nil {
		return fail(err)
	}
	defer al.Detach()
	al.SetRowKeys(sec.ring)
	ctx := context.Background()
	local := filepath.Join(dir, "audit.checkpoints")
	if err := al.SetAnchor(&audit.Anchor{File: local, Key: sec.key, Keyed: sec.keyed, Every: 0, Log: slog.New(slog.NewTextHandler(stderr, nil))}); err != nil {
		return fail(err)
	}
	db, err := auth.OpenDB(dir)
	if err != nil {
		return fail(fmt.Errorf("cannot open the sign-in database: %v", err))
	}
	defer db.Close()
	res, err := auth.UnlockOffline(ctx, db, tenantID, words[0], time.Now(), func(userID string, signIn, stepUp bool) error {
		var last error
		for i := 0; i < 5; i++ { // the running server writes the audit log too: a busy answer is tried again
			last = al.Record(ctx, audit.Entry{Action: "access.user.unlock", Target: "user/" + userID, Tenant: tenantID, Actor: "cli",
				Detail: map[string]any{"user": userID, "signInLocked": signIn, "stepUpLocked": stepUp, "via": "cli"}})
			if last == nil {
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
		return fmt.Errorf("the audit row could not be written, so nothing was cleared: %v", last)
	})
	switch {
	case errors.Is(err, auth.ErrNoSuchUser):
		fmt.Fprintf(stderr, "nebula auth unlock: no person with that sign-in name in workspace %q (--tenant NAME for another workspace)\n", tenantID)
		return 1
	case err != nil:
		return fail(err)
	}
	switch {
	case res.SignInLocked && res.StepUpLocked:
		fmt.Fprintln(stdout, "UNLOCKED: the sign-in lock and the confirmation lock are cleared. The person can sign in now.")
	case res.SignInLocked:
		fmt.Fprintln(stdout, "UNLOCKED: the sign-in lock is cleared. The person can sign in now.")
	case res.StepUpLocked:
		fmt.Fprintln(stdout, "UNLOCKED: the confirmation lock is cleared (the sign-in name was not locked).")
	default:
		fmt.Fprintln(stdout, "Nothing was locked. The wrong-password counts of the name and of the confirmation are cleared anyway.")
	}
	return 0
}
