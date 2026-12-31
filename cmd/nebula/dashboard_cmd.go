package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"nebula.dev/nebula/core/server/dashformat"
)

const dashboardUsage = `usage: nebula dashboard validate [--json] FILE...

  validate  check dashboard documents (an export file or a bare dashboard, schema version 2) against the format of docs/adr/0012-dashboard-format.md:
            the embedded schema (closed objects, no references, caps on lengths and counts), the limits of the text (256 KiB, 32 levels of nesting,
            no duplicate key, no __proto__, constructor, prototype or schema reference key anywhere) and the rules a schema cannot say (unique panel
            ids and variable names, the 12 column grid). This is the strict check of the write paths (provisioning, an agent, an import file); a
            dashboard stored by an older build is read more leniently by the Dashboards page. A FILE of - reads the standard input.
            It prints "FILE: ok", or one line per problem "FILE: /path: what is wrong" (the place and the rule, never the value; a problem with no place is just "FILE: what is wrong"). A closed set lists the values it allows. --json prints one
            JSON object per file instead. Exit code 0: every file is valid; 1: a file is not valid or could not be read; 2: usage.
            It needs no server and no data directory.`

// runDashboard implements `nebula dashboard`. It returns the exit code.
func runDashboard(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "validate" {
		fmt.Fprintln(stderr, dashboardUsage)
		return 2
	}
	fs := flag.NewFlagSet("dashboard validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "one JSON object per file")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	files := fs.Args()
	if len(files) == 0 {
		fmt.Fprintln(stderr, dashboardUsage)
		return 2
	}
	type result struct {
		File     string               `json:"file"`
		Valid    bool                 `json:"valid"`
		Problems []dashformat.Problem `json:"problems"`
	}
	code := 0
	for _, f := range files {
		raw, err := readDashboardFile(f)
		f = dashformat.Shown(f, 300) // R176-04: a file name is as untrusted as a key; nothing a terminal acts on is printed
		var ps []dashformat.Problem
		if err != nil {
			ps = []dashformat.Problem{{Path: "", Issue: err.Error()}}
		} else {
			ps = dashformat.Validate(raw)
		}
		if len(ps) > 0 {
			code = 1
		}
		if *asJSON {
			if ps == nil {
				ps = []dashformat.Problem{}
			}
			b, _ := json.Marshal(result{File: f, Valid: len(ps) == 0, Problems: ps})
			fmt.Fprintln(stdout, string(b))
			continue
		}
		if len(ps) == 0 {
			fmt.Fprintf(stdout, "%s: ok\n", f)
			continue
		}
		for _, p := range ps {
			fmt.Fprintf(stdout, "%s: %s\n", f, p.String())
		}
	}
	return code
}

// readDashboardFile reads at most one byte more than a document may hold, so a huge or endless file is refused without being read whole.
func readDashboardFile(name string) ([]byte, error) {
	var r io.Reader = os.Stdin
	if name != "-" {
		fh, err := os.Open(name)
		if err != nil {
			return nil, fmt.Errorf("the file could not be read")
		}
		defer fh.Close()
		r = fh
	}
	b, err := io.ReadAll(io.LimitReader(r, dashformat.MaxDocBytes+1))
	if err != nil {
		return nil, fmt.Errorf("the file could not be read")
	}
	return b, nil
}
