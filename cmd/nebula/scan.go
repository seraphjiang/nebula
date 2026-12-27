package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nebula.dev/nebula/core/secscan"
)

const scanUsage = `  nebula ext scan <dir|file.nebulaext> [--format text|json|sarif] [--out file] [--allowlist file] [--advisories file] [--fail-on high] [--first-party] [--include-sources] [-v]
                                                            static security scan of an extension (manifest, bundles, styles, package); exit 1 at or above --fail-on
  nebula scan repo [--root .] [same flags]                  scan a checkout: Go, extension and shell sources, manifests, dependencies, secrets
  nebula scan rules                                         list every rule with its severity and the rules version`

type scanFlags struct {
	format, out, allow, adv, failOn string
	verbose, firstParty, sources    bool
	root                            string
}

func parseScanFlags(name string, args []string, withRoot bool) (scanFlags, []string, error) {
	var f scanFlags
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&f.format, "format", "text", "text, json or sarif")
	fs.StringVar(&f.out, "out", "", "write the report to this file instead of stdout")
	fs.StringVar(&f.allow, "allowlist", "", "allowlist file (every entry needs a justification)")
	fs.StringVar(&f.adv, "advisories", os.Getenv("NEBULA_SECSCAN_ADVISORIES"), "offline advisory file for dependency checks")
	fs.StringVar(&f.failOn, "fail-on", "high", "lowest severity that makes the exit status 1 (info, low, medium, high, critical)")
	fs.BoolVar(&f.verbose, "v", false, "list allowlisted and low findings too")
	fs.BoolVar(&f.firstParty, "first-party", false, "scan as admission scans the operator's own catalog: apply the allowlist compiled into the binary and leave out test directories and spec files")
	fs.BoolVar(&f.sources, "include-sources", false, "scan web/src and server/src of a directory too (admission skips them: they are not served)")
	if withRoot {
		fs.StringVar(&f.root, "root", ".", "repository root")
	}
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return f, nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	return f, pos, nil
}

func (f scanFlags) options() (secscan.Options, secscan.Severity, error) {
	var o secscan.Options
	sev, err := secscan.ParseSeverity(f.failOn)
	if err != nil {
		return o, sev, err
	}
	if o.Allowlist, err = secscan.LoadAllowlist(f.allow); err != nil {
		return o, sev, err
	}
	if o.Advisories, err = secscan.LoadAdvisories(f.adv); err != nil {
		return o, sev, err
	}
	return o, sev, nil
}

func (f scanFlags) emit(out io.Writer, rep *secscan.Report, fail secscan.Severity) error {
	w := out
	if f.out != "" {
		file, err := os.Create(f.out)
		if err != nil {
			return err
		}
		defer file.Close()
		w = file
	}
	switch f.format {
	case "text":
		secscan.WriteText(w, rep, f.verbose)
	case "json":
		if err := secscan.WriteJSON(w, rep); err != nil {
			return err
		}
	case "sarif":
		if err := secscan.WriteSARIF(w, rep); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown --format %q", f.format)
	}
	if rep.Fails(fail) {
		return &scanFailure{n: len(rep.Active()), at: fail}
	}
	return nil
}

type scanFailure struct {
	n  int
	at secscan.Severity
}

func (e *scanFailure) Error() string {
	return fmt.Sprintf("security scan failed: findings at %s or above (see the report)", e.at)
}

func extScan(args []string, out io.Writer) error {
	f, pos, err := parseScanFlags("ext scan", args, false)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("scan needs exactly one directory or .nebulaext file\n%s", scanUsage)
	}
	o, fail, err := f.options()
	if err != nil {
		return err
	}
	if f.firstParty {
		o.Allowlist = secscan.DefaultAllowlist().Merge(o.Allowlist)
		o.SkipDevFiles = true
	}
	o.IncludeSources = f.sources
	rep, err := secscan.ScanTarget(pos[0], o)
	if err != nil {
		return err
	}
	return f.emit(out, rep, fail)
}

// runScan implements `nebula scan`.
func runScan(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage:\n"+scanUsage)
		return 2
	}
	switch args[0] {
	case "rules":
		fmt.Fprintf(stdout, "rules version %s\n", secscan.RulesVersion())
		for _, r := range secscan.Rules() {
			fmt.Fprintf(stdout, "%-24s %-8s %s\n", r.ID, r.Severity, r.Message)
		}
		return 0
	case "repo":
		f, pos, err := parseScanFlags("scan repo", args[1:], true)
		if err == nil && len(pos) > 0 {
			err = fmt.Errorf("unexpected argument %q", pos[0])
		}
		var o secscan.Options
		var fail secscan.Severity
		if err == nil {
			if f.allow == "" {
				if p := filepath.Join(f.root, "security", "scan-allowlist.json"); fileExists(p) {
					f.allow = p
				}
			}
			o, fail, err = f.options()
		}
		if err == nil {
			var rep *secscan.Report
			if rep, err = secscan.ScanRepo(f.root, secscan.RepoOptions{Options: o}); err == nil {
				rep.Warnings = append(rep.Warnings, o.Allowlist.Stale()...)
				err = f.emit(stdout, rep, fail)
			}
		}
		if err != nil {
			fmt.Fprintln(stderr, "nebula scan:", err)
			if _, ok := err.(*scanFailure); ok {
				return 1
			}
			return 2
		}
		return 0
	}
	fmt.Fprintln(stderr, "usage:\n"+scanUsage)
	return 2
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
