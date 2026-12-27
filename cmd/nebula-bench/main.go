// Command nebula-bench is the reproducible performance and load driver (see docs/PERF.md). It is pure Go, uses no
// external load tool and only talks to processes it starts itself on ephemeral loopback ports with synthetic data.
//
//	go run ./cmd/nebula-bench -smoke -out perf-results.json
//
// Suites: load (HTTP throughput and latency against the real binary), shell (bundle size, boot time in headless
// Chromium) and rebuild (dev-server edit-to-ready latency on a scratch copy of the repository).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func itoa(n int) string { return strconv.Itoa(n) }

type Results struct {
	Schema      int            `json:"schema"`
	GeneratedAt string         `json:"generatedAt"`
	Commit      string         `json:"commit,omitempty"`
	Machine     Machine        `json:"machine"`
	Load        *LoadResult    `json:"load,omitempty"`
	API         *ApiResult     `json:"api,omitempty"`
	Shell       *ShellResult   `json:"shell,omitempty"`
	Rebuild     *RebuildResult `json:"rebuild,omitempty"`
}

type Machine struct {
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	CPUs      int    `json:"cpus"`
	GoVersion string `json:"goVersion"`
}

func main() {
	root := flag.String("root", ".", "repository root")
	bin := flag.String("bin", "", "nebula binary to test (default: build one from -root)")
	suites := flag.String("suites", "load,shell,rebuild", "comma-separated: load, api, shell, rebuild")
	apiClients := flag.String("api-clients", "1,8,32", "client counts of the api suite")
	apiDur := flag.Duration("api-duration", 1500*time.Millisecond, "measuring time per endpoint and client count in the api suite")
	clients := flag.Int("clients", 16, "concurrent clients per endpoint")
	dur := flag.Duration("duration", 4*time.Second, "measuring time per endpoint")
	boots := flag.Int("boot-runs", 5, "shell boot time samples")
	smoke := flag.Bool("smoke", false, "quick preset: 8 clients, 2s per endpoint, 3 boot samples")
	out := flag.String("out", "", "write the JSON results here (default stdout)")
	flag.Parse()
	if *smoke {
		*clients, *dur, *boots = 8, 2*time.Second, 3
		if !flagSet("api-clients") {
			*apiClients = "1,8"
		}
		if !flagSet("api-duration") {
			*apiDur = 400 * time.Millisecond
		}
	}
	abs, err := filepath.Abs(*root)
	if err != nil {
		fatal(err)
	}
	want := map[string]bool{}
	for _, s := range strings.Split(*suites, ",") {
		want[strings.TrimSpace(s)] = true
	}
	res := &Results{Schema: 1, GeneratedAt: time.Now().UTC().Format(time.RFC3339), Commit: os.Getenv("GITHUB_SHA"),
		Machine: Machine{OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), GoVersion: runtime.Version()}}

	binary := *bin
	if binary == "" && (want["load"] || want["shell"] || want["api"]) {
		dir, err := os.MkdirTemp("", "nebula-bench-bin-")
		if err != nil {
			fatal(err)
		}
		defer os.RemoveAll(dir)
		binary = filepath.Join(dir, "nebula")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w", "-o", binary, "./cmd/nebula")
		cmd.Dir, cmd.Env = abs, append(os.Environ(), "CGO_ENABLED=0")
		if o, err := cmd.CombinedOutput(); err != nil {
			fatal(fmt.Errorf("build: %v\n%s", err, o))
		}
	}
	if want["load"] {
		logf("load: %d clients x %s per endpoint", *clients, *dur)
		if res.Load, err = runLoad(binary, *clients, *dur); err != nil {
			fatal(fmt.Errorf("load: %w", err))
		}
	}
	if want["api"] {
		var cs []int
		for _, f := range strings.Split(*apiClients, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil || n < 1 {
				fatal(fmt.Errorf("-api-clients: %q", f))
			}
			cs = append(cs, n)
		}
		logf("api: every read endpoint and the main writes, clients %v x %s", cs, *apiDur)
		if res.API, err = runAPI(binary, cs, *apiDur); err != nil {
			fatal(fmt.Errorf("api: %w", err))
		}
	}
	if want["shell"] {
		logf("shell: bundle size and boot time")
		sh := bundleSizes(filepath.Join(abs, "core", "server", "shellassets", "dist"))
		if sh.BundleSkipped == "" {
			sh.BootMs, sh.BootSkipped = bootTime(abs, binary, *boots)
		}
		res.Shell = &sh
	}
	if want["rebuild"] {
		logf("rebuild: dev supervisor on a scratch repo")
		res.Rebuild = runRebuild(abs)
	}
	b, _ := json.MarshalIndent(res, "", "  ")
	b = append(b, '\n')
	if *out == "" {
		os.Stdout.Write(b)
		return
	}
	if err := os.WriteFile(*out, b, 0o644); err != nil {
		fatal(err)
	}
	logf("wrote %s", *out)
}

func logf(f string, a ...any) { fmt.Fprintf(os.Stderr, "[bench] "+f+"\n", a...) }
func fatal(err error)         { fmt.Fprintln(os.Stderr, "nebula-bench:", err); os.Exit(1) }

func flagSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
