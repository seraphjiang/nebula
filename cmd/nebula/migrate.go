package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/builtin"
	_ "nebula.dev/nebula/core/migrate/translate/all"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
	"net/http"
)

// migrateSubcommands holds subcommands contributed by other files (queries, dashboards); see migrate_translate.go.
var migrateSubcommands = map[string]func(args []string, stdout, stderr io.Writer) int{}

// RegisterMigrateSubcommand adds a `nebula migrate <name>` subcommand handled outside runMigrate.
func RegisterMigrateSubcommand(name string, h func(args []string, stdout, stderr io.Writer) int) {
	migrateSubcommands[name] = h
}

// runMigrate implements `nebula migrate plan|run|resume|verify|types` (docs/MIGRATION.md). Outbound requests of
// sources and sinks use the connector network guard under the operator policy from the platform configuration
// (connectors.allowed_address_ranges and friends), exactly like datasources.
func runMigrate(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: nebula migrate plan|run|resume|verify -f job.yaml [--json] | nebula migrate types")
		return 2
	}
	cmd := args[0]
	if h, ok := migrateSubcommands[cmd]; ok { // contributed subcommands, see RegisterMigrateSubcommand
		return h(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("migrate "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	config.Default.BindFlags(fs)
	file := fs.String("f", "", "job file (yaml)")
	asJSON := fs.Bool("json", false, "machine readable output")
	checkpoint := fs.String("checkpoint", "", "checkpoint file (overrides run.checkpoint)")
	restart := fs.Bool("restart", false, "run: discard an existing checkpoint")
	sample := fs.Int("sample", 20, "verify: records sampled per stream")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "nebula migrate:", err)
		return 1
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		return fail(err)
	}
	pol, err := netguardPolicy(cfg)
	if err != nil {
		return fail(err)
	}
	netguard.SetPlatform(pol)
	reg := migrate.Default // translators (core/migrate/translate/all) register themselves here
	if err := builtin.Register(reg); err != nil && !strings.Contains(err.Error(), "already provided") {
		return fail(err)
	}
	out := func(v any, text func()) {
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", " ")
			_ = enc.Encode(v)
		} else {
			text()
		}
	}
	if cmd == "types" {
		out(map[string]any{"sources": reg.Sources(nil), "sinks": reg.Sinks(nil), "translators": reg.Translators(nil), "dashboardImporters": reg.Importers(nil)}, func() {
			for _, d := range reg.Sources(nil) {
				fmt.Fprintf(stdout, "source %-12s %s (%s)\n", d.ID, d.Label, d.Owner)
			}
			for _, d := range reg.Sinks(nil) {
				fmt.Fprintf(stdout, "sink   %-12s %s (%s)\n", d.ID, d.Label, d.Owner)
			}
			for _, d := range reg.Translators(nil) {
				fmt.Fprintf(stdout, "translator %s: %s -> %s\n", d.ID, d.From, d.To)
			}
		})
		return 0
	}
	if cmd != "plan" && cmd != "run" && cmd != "resume" && cmd != "verify" {
		fmt.Fprintf(stderr, "nebula migrate: unknown command %q\n", cmd)
		return 2
	}
	if *file == "" {
		return fail(fmt.Errorf("-f job.yaml is required"))
	}
	job, err := migrate.LoadJob(*file)
	if err != nil {
		return fail(err)
	}
	if *checkpoint != "" {
		job.Run.Checkpoint = *checkpoint
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	env := &migrate.Env{Registry: reg, Log: func(f string, a ...any) { fmt.Fprintf(stderr, f+"\n", a...) },
		HTTP: func(narrow []string) (*http.Client, error) {
			r, err := netguard.ParseRanges(narrow)
			if err != nil {
				return nil, fmt.Errorf("allowedAddressRanges: %w", err)
			}
			return netguard.NewClient(netguard.Options{Narrow: r, Timeout: 30 * time.Minute}), nil
		}}
	sess, err := env.Open(ctx, job)
	if err != nil {
		return fail(err)
	}
	defer sess.Close()
	switch cmd {
	case "plan":
		p, err := sess.Plan(ctx)
		if err != nil {
			return fail(err)
		}
		out(p, func() { printPlan(stdout, p) })
	case "run", "resume":
		res, err := sess.Run(ctx, migrate.RunOptions{Resume: cmd == "resume", Restart: *restart})
		if res != nil {
			out(res, func() {
				fmt.Fprintf(stdout, "tasks %d: done %d, skipped %d, failed %d; records logs=%d traces=%d metrics=%d; %s\n", res.Tasks, res.Done, res.Skipped, res.Failed,
					res.Records[migrate.Logs], res.Records[migrate.Traces], res.Records[migrate.Metrics], res.Duration.Round(time.Millisecond))
				for _, e := range res.Errors {
					fmt.Fprintln(stdout, "  failed:", e)
				}
			})
		}
		if err != nil {
			return fail(err)
		}
	case "verify":
		rep, err := sess.Verify(ctx, *sample)
		if err != nil {
			return fail(err)
		}
		out(rep, func() { printVerify(stdout, rep) })
		if !rep.OK {
			return 1
		}
	}
	return 0
}

func printPlan(w io.Writer, p *migrate.Plan) {
	fmt.Fprintf(w, "job %s: %s -> %s\n", p.Name, p.Source, p.Sink)
	for _, s := range p.Streams {
		fmt.Fprintf(w, "  %-8s %-40s est %-10d %s .. %s  %d windows\n", s.Stream.Signal, s.Stream.Name, s.Stream.Est, s.From.Format(time.RFC3339), s.To.Format(time.RFC3339), s.Windows)
	}
	fmt.Fprintf(w, "streams %d, tasks %d, estimated records %d (logs %d, traces %d, metrics %d)\n", len(p.Streams), p.Tasks, p.TotalEst,
		p.BySignal[migrate.Logs], p.BySignal[migrate.Traces], p.BySignal[migrate.Metrics])
	for _, x := range p.Warnings {
		fmt.Fprintln(w, "warning:", x)
	}
}

func printVerify(w io.Writer, r *migrate.VerifyReport) {
	for _, c := range r.Counts {
		st := "ok"
		if !c.OK {
			st = "MISMATCH"
		}
		fmt.Fprintf(w, "count %-8s %-32s source %-8d sink %-8d %s\n", c.Signal, c.Name, c.Source, c.Sink, st)
	}
	for _, s := range r.Samples {
		fmt.Fprintf(w, "sample %-32s checked %d missing %d diffs %d %s\n", s.Stream, s.Checked, s.Missing, s.NDiffs, s.Skipped)
		for _, d := range s.Diffs {
			fmt.Fprintln(w, "   ", d)
		}
	}
	if r.OK {
		fmt.Fprintln(w, "verify: OK")
	} else {
		fmt.Fprintln(w, "verify: FAILED")
	}
}
