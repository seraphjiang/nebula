package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	"nebula.dev/nebula/core/provision"
)

const provisionUsage = `usage: nebula provision --url <base-url> --token-file <file> --file <provision.yaml> [flags]

Makes a running server match a declarative file (extensions, data sources and dashboards) using only the public API.
Idempotent: a second run changes nothing and says so. Secrets are references (env or file), never printed.

flags:
  --url                   base URL of the server including any base path, e.g. https://host/nebula
  --token-file            file holding an admin API token (mode 0600)
  --file                  provisioning file (see deploy/provision.example.yaml)
  --dry-run               print the plan, change nothing
  --allow-unsigned-core   install the required core extensions without a signature (dev servers and unsigned deployments)
  --allow-all-requested   let "grantPermissions: all-requested" grant everything an extension asks for
  --rotate-secrets        re-send secretRef values for data sources that already match
  --allow-insecure-http   allow sending the token over http to a non-loopback host

exit codes: 0 done (or nothing to do, or dry run), 1 plan or apply failed, 2 usage or invalid file, 3 token rejected or not an admin`

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
	exitAuth  = 3
)

func runProvision(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("provision", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	baseURL := fs.String("url", "", "")
	tokenFile := fs.String("token-file", "", "")
	file := fs.String("file", "", "")
	dry := fs.Bool("dry-run", false, "")
	allowAll := fs.Bool("allow-all-requested", false, "")
	allowUnsignedCore := fs.Bool("allow-unsigned-core", false, "")
	rotate := fs.Bool("rotate-secrets", false, "")
	insecure := fs.Bool("allow-insecure-http", false, "")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "nebula provision: %v\n%s\n", err, provisionUsage)
		return exitUsage
	}
	if *baseURL == "" || *tokenFile == "" || *file == "" || fs.NArg() > 0 {
		fmt.Fprintf(stderr, "nebula provision: --url, --token-file and --file are required\n%s\n", provisionUsage)
		return exitUsage
	}
	f, err := provision.Load(*file)
	if err != nil {
		fmt.Fprintf(stderr, "nebula provision: %s: %v\n", *file, err)
		return exitUsage
	}
	token, err := readSecretFile(*tokenFile)
	if err != nil {
		fmt.Fprintf(stderr, "nebula provision: token file: %v\n", err)
		return exitUsage
	}
	c, err := provision.NewClient(*baseURL, token, *insecure)
	if err != nil {
		fmt.Fprintf(stderr, "nebula provision: %v\n", err)
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	fail := func(err error) int {
		var ae *provision.APIError
		switch {
		case errors.Is(err, provision.ErrNotAdmin):
			fmt.Fprintln(stderr, "nebula provision: the token is valid but does not have the admin scope; use an admin token")
			return exitAuth
		case errors.As(err, &ae) && ae.Status == http.StatusUnauthorized:
			fmt.Fprintln(stderr, "nebula provision: the server rejected the token (401); check --token-file and that --url points at the right tenant and base path")
			return exitAuth
		case errors.As(err, &ae) && ae.Status == http.StatusNotFound:
			fmt.Fprintf(stderr, "nebula provision: %v\n  check --url: it must include the server's base path\n", err)
			return exitFail
		case errors.As(err, &ae) && ae.Status == http.StatusForbidden:
			fmt.Fprintf(stderr, "nebula provision: forbidden: %v\n", err)
			return exitAuth
		}
		fmt.Fprintf(stderr, "nebula provision: %v\n", err)
		return exitFail
	}
	if err := c.CheckAdmin(ctx); err != nil {
		return fail(err)
	}
	plan, err := c.BuildPlan(ctx, f, provision.Options{AllowAllRequested: *allowAll, AllowUnsignedCore: *allowUnsignedCore, RotateSecrets: *rotate})
	if err != nil {
		fmt.Fprintln(stderr, "nebula provision: cannot plan, nothing was changed:")
		fmt.Fprintln(stderr, err)
		return exitFail
	}
	for _, s := range plan.Steps {
		mark := "="
		if s.Change {
			mark = "+"
		}
		fmt.Fprintf(stdout, "%s %s %s: %s\n", mark, s.Kind, s.Target, s.Summary)
	}
	for _, w := range plan.Warnings {
		fmt.Fprintf(stdout, "! %s\n", w)
	}
	for _, sk := range plan.Skipped {
		fmt.Fprintf(stdout, "x %s\n", sk)
	}
	n := plan.Changes()
	// dashboardsMode per-entry: the valid entries are applied, the refused ones make the run fail at the end.
	skipped := len(plan.Skipped)
	finish := func() int {
		if skipped > 0 {
			fmt.Fprintf(stderr, "nebula provision: %d dashboard entr%s refused (dashboardsMode per-entry), the rest was handled\n", skipped, map[bool]string{true: "y was", false: "ies were"}[skipped == 1])
			return exitFail
		}
		return exitOK
	}
	if *dry {
		if n == 0 {
			fmt.Fprintln(stdout, "dry run: no changes, the server already matches the file")
		} else {
			fmt.Fprintf(stdout, "dry run: %d change(s) would be applied\n", n)
		}
		return finish()
	}
	if n == 0 {
		fmt.Fprintln(stdout, "no changes: the server already matches the file")
		return finish()
	}
	if err := plan.Apply(ctx, c, func(s provision.Step) { fmt.Fprintf(stdout, "applied %s %s\n", s.Kind, s.Target) }); err != nil {
		fmt.Fprintf(stderr, "nebula provision: apply stopped: %v\n", err)
		return exitFail
	}
	fmt.Fprintf(stdout, "done: %d change(s) applied\n", n)
	return finish()
}
