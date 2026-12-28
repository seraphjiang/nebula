package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/extkv"
)

const accessUsage = `usage: nebula access migrate [--dry-run] [--json] [serve flags that locate the database: --config, --home, --db]

  migrate   move the documents stored before the access model (dashboards in user and tenant scope) to resources, keeping today's
            behaviour: personal documents stay private to their owner, workspace documents stay readable by everyone and editable by
            admins. --dry-run lists every document that would move, its new owner and grants, and every renamed key, and writes
            nothing. The same move runs once at every start (idempotent), so this command is for looking first.`

// runAccess implements `nebula access` (X36.3d for the first adopter).
func runAccess(args []string, stdout, stderr io.Writer) int {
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
