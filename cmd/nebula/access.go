package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extkv"
)

const accessUsage = `usage: nebula access migrate [--dry-run] [--json] [serve flags that locate the database: --config, --home, --db]
       nebula access snapshot purge [--all | --older-than DURATION] [serve flags]

  migrate   move the documents stored before the access model (dashboards in user and tenant scope) to resources, keeping today's
            behaviour: personal documents stay private to their owner, workspace documents stay readable by everyone and editable by
            admins. --dry-run lists every document that would move, its new owner and grants, and every renamed key, and writes
            nothing. The same move runs once, at the first start (a marker is stored, later starts skip it). Rows that
            reappear in the old layout afterwards (a restored backup, an older binary) stay invisible until this command runs
            again, so it is also the repair step.
  snapshot purge   delete the copies of documents kept before the move (they hold personal dashboard content). Default: runs older than
            extensions.migration_snapshot_retention (30 days); --older-than 24h picks another age; --all deletes every copy now.`

// runAccess implements `nebula access` (X36.3d for the first adopter).
func runAccess(args []string, stdout, stderr io.Writer) int {
	if len(args) >= 2 && args[0] == "snapshot" && args[1] == "purge" {
		return runSnapshotPurge(args[2:], stdout, stderr)
	}
	if len(args) == 0 || args[0] != "migrate" {
		fmt.Fprintln(stderr, accessUsage)
		return 2
	}
	fs := flag.NewFlagSet("access migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dry := fs.Bool("dry-run", false, "list what would move and write nothing")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	config.Default.BindFlags(fs)
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "nebula access:", err); return 1 }
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return fail(err)
	}
	p := cfg.String("store.db")
	if p == "" {
		return fail(errors.New("no database configured (--db / store.db): there is nothing to migrate"))
	}
	dir := filepath.Dir(p)
	kv, err := extkv.Open(dir, nil)
	if err != nil {
		return fail(err)
	}
	defer kv.Close()
	reg := authz.NewRegistry()
	for _, d := range extkv.ManagedTypes() {
		if err := reg.Register(d); err != nil {
			return fail(err)
		}
	}
	var aud authz.Auditor
	if !*dry {
		al, err := audit.Open(dir)
		if err != nil {
			return fail(err)
		}
		defer al.Close()
		aud = al
	}
	eng, err := authz.New(authz.Config{Dir: dir, Types: reg, Audit: aud})
	if err != nil {
		return fail(err)
	}
	defer eng.Close()
	kv.SetAccess(eng)
	rep, err := kv.MigrateManaged(context.Background(), *dry)
	if err != nil {
		return fail(err)
	}
	if *asJSON {
		b, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Fprintln(stdout, string(b))
		return 0
	}
	verb := "moved"
	if *dry {
		verb = "would move"
	}
	for _, l := range rep.Lines {
		note := ""
		if l.Renamed {
			note = " (renamed: the key was already taken)"
		}
		fmt.Fprintf(stdout, "%s: %s -> %s, owner %q, grants %v%s\n", l.Tenant, l.From, l.To, l.Owner, l.Grants, note)
	}
	fmt.Fprintf(stdout, "%s %d documents\n", verb, len(rep.Lines))
	return 0
}

// runSnapshotPurge implements `nebula access snapshot purge` (R51-01).
func runSnapshotPurge(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("access snapshot purge", flag.ContinueOnError)
	fs.SetOutput(stderr)
	all := fs.Bool("all", false, "delete every copy now, whatever its age")
	older := fs.Duration("older-than", 0, "delete the copies of runs older than this (default: extensions.migration_snapshot_retention)")
	config.Default.BindFlags(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(stderr, "nebula access:", err); return 1 }
	if *all && *older != 0 {
		return fail(errors.New("--all and --older-than exclude each other"))
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return fail(err)
	}
	p := cfg.String("store.db")
	if p == "" {
		return fail(errors.New("no database configured (--db / store.db): there is nothing to purge"))
	}
	kv, err := extkv.Open(filepath.Dir(p), nil)
	if err != nil {
		return fail(err)
	}
	defer kv.Close()
	var n int64
	switch {
	case *all:
		n, err = kv.PurgeSnapshots(context.Background(), time.Time{})
	default:
		age := *older
		if age == 0 {
			age = cfg.Duration(extkv.KeySnapshotRetention)
		}
		if age <= 0 {
			return fail(errors.New("no age to purge by: retention is 0 (keep); pass --older-than or --all"))
		}
		n, err = kv.ExpireSnapshots(context.Background(), age)
	}
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "deleted %d snapshot rows\n", n)
	return 0
}
