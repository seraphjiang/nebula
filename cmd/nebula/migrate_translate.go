package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/dashboards"
	_ "nebula.dev/nebula/core/migrate/dashboards/all"
	"nebula.dev/nebula/core/migrate/translate"
	_ "nebula.dev/nebula/core/migrate/translate/all"
)

func init() {
	RegisterMigrateSubcommand("queries", runMigrateQueries)
	RegisterMigrateSubcommand("dashboards", runMigrateDashboards)
}

// hintFlags collects repeatable --hint key=value flags.
type hintFlags map[string]string

func (h hintFlags) String() string { return fmt.Sprint(map[string]string(h)) }
func (h hintFlags) Set(v string) error {
	k, val, ok := strings.Cut(v, "=")
	if !ok || k == "" {
		return fmt.Errorf("hint %q: want key=value", v)
	}
	h[k] = val
	return nil
}

func readInput(file string) ([]byte, error) {
	if file == "" || file == "-" {
		return io.ReadAll(io.LimitReader(os.Stdin, 64<<20))
	}
	return os.ReadFile(file)
}

// runMigrateQueries implements `nebula migrate queries translate --from spl --to ppl --file q.txt`.
func runMigrateQueries(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "translate" {
		fmt.Fprintln(stderr, "usage: nebula migrate queries translate --from spl|lucene|kql|dsl|promql|clickhouse --to ppl|sql|promql|clickhouse (--file F | --query Q) [--hint k=v]... [--json]")
		return 2
	}
	fs := flag.NewFlagSet("migrate queries translate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "source language")
	to := fs.String("to", "ppl", "target language")
	file := fs.String("file", "", "file with the query (- for stdin)")
	query := fs.String("query", "", "query text")
	asJSON := fs.Bool("json", false, "machine readable output")
	hints := hintFlags{}
	fs.Var(hints, "hint", "translation hint key=value (index, table, timeField, field.<src>, index.<src>, sourcetype.<src>, table.<src>, metric.<src>, dialect, pplParens); repeatable")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *from == "" {
		fmt.Fprintln(stderr, "nebula migrate queries translate: --from is required")
		return 2
	}
	text := *query
	if text == "" {
		b, err := readInput(*file)
		if err != nil {
			fmt.Fprintln(stderr, "nebula migrate queries translate:", err)
			return 1
		}
		text = string(b)
	}
	res, err := translate.Default.Translate(context.Background(), translate.TranslateRequest{FromLanguage: *from, ToLanguage: *to, Text: text, Hints: translate.HintsFromMap(hints)})
	if err != nil {
		fmt.Fprintln(stderr, "nebula migrate queries translate:", err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", " ")
		_ = enc.Encode(res)
	} else {
		fmt.Fprintln(stdout, res.Text)
		for _, w := range res.Warnings {
			fmt.Fprintf(stderr, "warning %d:%d: %s\n", w.Pos.Line, w.Pos.Column, w.Message)
		}
		for _, u := range res.Unsupported {
			fmt.Fprintf(stderr, "unsupported %d:%d: %s: %s\n", u.Pos.Line, u.Pos.Column, u.Name, u.Reason)
		}
		fmt.Fprintf(stderr, "confidence %.2f partial=%v\n", res.Confidence, res.Partial)
	}
	if res.Partial {
		return 3 // translated only in part: callers must review
	}
	return 0
}

var importerAliases = map[string]string{"grafana": "grafana", "osd": "opensearch-dashboards", "opensearch": "opensearch-dashboards",
	"opensearch-dashboards": "opensearch-dashboards", "kibana": "opensearch-dashboards", "splunk": "splunk-dashboard", "splunk-dashboard": "splunk-dashboard"}

// runMigrateDashboards implements `nebula migrate dashboards import --from grafana --file d.json --out dashboards.json`.
func runMigrateDashboards(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "import" {
		fmt.Fprintln(stderr, "usage: nebula migrate dashboards import --from grafana|opensearch-dashboards|splunk --file F --out dashboards.json [--hint k=v]... [--json]")
		return 2
	}
	fs := flag.NewFlagSet("migrate dashboards import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "source format")
	file := fs.String("file", "", "export file (- for stdin)")
	out := fs.String("out", "", "output file for the Nebula dashboards (JSON array of export envelopes); default stdout")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	hints := hintFlags{}
	fs.Var(hints, "hint", "translation hint key=value, passed to the query translators; repeatable")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	id, ok := importerAliases[strings.ToLower(*from)]
	if !ok {
		fmt.Fprintln(stderr, "nebula migrate dashboards import: --from must be grafana, opensearch-dashboards or splunk")
		return 2
	}
	im, ok := migrate.Default.Importer(id, nil)
	if !ok {
		fmt.Fprintln(stderr, "nebula migrate dashboards import: importer not registered:", id)
		return 1
	}
	content, err := readInput(*file)
	if err != nil {
		fmt.Fprintln(stderr, "nebula migrate dashboards import:", err)
		return 1
	}
	opts := map[string]string{}
	for k, v := range hints {
		opts["hint."+k] = v
	}
	res, err := im.Import(context.Background(), migrate.ImportRequest{Content: content, Options: opts, Translate: translate.Default.Func()})
	if err != nil {
		fmt.Fprintln(stderr, "nebula migrate dashboards import:", err)
		return 1
	}
	arr, _ := json.MarshalIndent(res.Dashboards, "", " ")
	if *out != "" {
		if err := os.WriteFile(*out, append(arr, '\n'), 0o644); err != nil {
			fmt.Fprintln(stderr, "nebula migrate dashboards import:", err)
			return 1
		}
	} else {
		fmt.Fprintln(stdout, string(arr))
	}
	rep := stderr // the dashboards go to stdout when --out is empty, so the report goes to stderr
	if *out != "" {
		rep = stdout
	}
	if *asJSON {
		enc := json.NewEncoder(rep)
		enc.SetIndent("", " ")
		_ = enc.Encode(map[string]any{"summary": dashboards.Summarize(res.Report), "report": res.Report})
		return 0
	}
	for _, s := range dashboards.Summarize(res.Report) {
		fmt.Fprintf(rep, "%-24s %s %s\n", s.State, s.Dashboard, s.Message)
	}
	for _, it := range res.Report.Items {
		if it.Status != migrate.StatusExact {
			fmt.Fprintf(rep, "  %s %s: %s\n", it.Status, it.Path, it.Message)
		}
	}
	return 0
}
