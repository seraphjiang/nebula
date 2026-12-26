package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"nebula.dev/nebula/core/server/config"
	_ "nebula.dev/nebula/core/server/flags" // registers the flags.* keys
)

const configUsage = `usage: nebula config <command> [serve flags]

  keys       list every setting: type, environment variable, flag and properties
  show       print the effective values and the layer each came from (secrets redacted)
  validate   check the config file, environment and flags without starting the server
  docs       print the configuration reference (docs/CONFIG.md is generated from it)
  init       write a commented starter config file with placeholders (--out FILE, default stdout; --force overwrites)

The commands accept the same flags as nebula serve (--config, --addr, ...) and read the same environment.`

// runConfig implements `nebula config`. It returns the process exit code.
func runConfig(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, configUsage)
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet("config "+cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "show: machine readable output")
	initOut := fs.String("out", "", "init: file to write (default stdout)")
	initForce := fs.Bool("force", false, "init: overwrite an existing file")
	config.Default.BindFlags(fs)
	if cmd != "keys" && cmd != "show" && cmd != "validate" && cmd != "docs" && cmd != "init" {
		fmt.Fprintln(stderr, configUsage)
		return 2
	}
	if err := fs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	switch cmd {
	case "keys":
		tw := tabwriter.NewWriter(stdout, 2, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "KEY\tTYPE\tENV\tFLAG\tPROPERTIES")
		for _, k := range config.Default.Keys() {
			var props []string
			for _, p := range []struct {
				on   bool
				name string
			}{{k.Secret, "secret"}, {k.Tenant, "tenant"}, {k.Hot, "hot"}, {k.Bootstrap, "bootstrap"}} {
				if p.on {
					props = append(props, p.name)
				}
			}
			flagName := ""
			if k.Flag != "" {
				flagName = "--" + k.Flag
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", k.Name, k.Type, k.Env, flagName, strings.Join(props, ","))
		}
		tw.Flush()
		return 0
	case "docs":
		fmt.Fprint(stdout, config.Default.Markdown())
		return 0
	case "init":
		if *initOut == "" || *initOut == "-" {
			fmt.Fprint(stdout, ConfigTemplate(config.Default))
			return 0
		}
		if err := writeConfigTemplate(*initOut, *initForce); err != nil {
			fmt.Fprintln(stderr, "nebula config:", err)
			return 1
		}
		fmt.Fprintln(stdout, "wrote", *initOut, "(mode 0600); replace the <placeholders> and enable what you need")
		return 0
	}
	cfg, err := config.Load(config.Options{Flags: config.FlagValues(fs)})
	if err != nil {
		var ve *config.ValidationError
		if errors.As(err, &ve) {
			fmt.Fprintln(stderr, "nebula config: invalid configuration:")
			for _, i := range ve.Issues {
				fmt.Fprintln(stderr, "  -", i)
			}
		} else {
			fmt.Fprintln(stderr, "nebula config:", err)
		}
		return 1
	}
	if cmd == "validate" {
		src := "no config file (defaults, environment and flags)"
		if cfg.FilePath() != "" {
			src = cfg.FilePath()
		}
		fmt.Fprintln(stdout, "configuration is valid:", src)
		return 0
	}
	items, _ := cfg.Describe(context.Background())
	if *asJSON {
		return writeJSON(stdout, stderr, items)
	}
	tw := tabwriter.NewWriter(stdout, 2, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KEY\tVALUE\tSOURCE")
	for _, e := range items {
		src := string(e.Source)
		if e.Origin != "" {
			src += " (" + e.Origin + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", e.Key, displayValue(e.Value), src)
	}
	tw.Flush()
	return 0
}

func displayValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(stderr, "nebula config:", err)
		return 1
	}
	return 0
}
