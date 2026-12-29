// Command nebula-devdata seeds the local dev data stack (deploy/dev/datastack) with deterministic OTel-style demo
// logs, traces and metrics: OpenSearch (logs, spans), Prometheus (remote-write backfill) and ClickHouse (logs,
// spans, metrics). Loopback only. See docs/DEVDATA.md.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nebula.dev/nebula/core/sampledata"
)

func loadEnvFile() {
	p := os.Getenv("NEBULA_DEVDATA_ENV")
	if p == "" {
		h, _ := os.UserHomeDir()
		p = filepath.Join(h, ".config", "nebula", "devdata.env")
	}
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok && !strings.HasPrefix(k, "#") && os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func endpointsFromEnv() endpoints {
	loadEnvFile()
	host := "127.0.0.1"
	return endpoints{
		OS:         "http://" + net.JoinHostPort(host, getenv("NEBULA_DEV_OS_PORT", "19200")),
		Prom:       "http://" + net.JoinHostPort(host, getenv("NEBULA_DEV_PROM_PORT", "19090")),
		CH:         "http://" + net.JoinHostPort(host, getenv("NEBULA_DEV_CH_HTTP_PORT", "18123")),
		CHUser:     "nebula",
		CHPassword: os.Getenv("NEBULA_DEV_CH_PASSWORD"),
	}
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: nebula-devdata seed [--if-empty] [--traces N] | seed-incident [--key-out FILE] [--prom URL] [--noise] | status")
		os.Exit(2)
	}
	e := endpointsFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	switch os.Args[1] {
	case "seed":
		fs := flag.NewFlagSet("seed", flag.ExitOnError)
		ifEmpty := fs.Bool("if-empty", false, "skip when OpenSearch already holds the demo logs")
		traces := fs.Int("traces", 3000, "number of traces to generate over the last 24h")
		fs.Parse(os.Args[2:])
		if *ifEmpty {
			if n, err := e.osCount(ctx, osLogs); err == nil && n > 0 {
				fmt.Println("demo data already present, skipping (run `npm run devdata:seed` to regenerate)")
				return
			}
		}
		d := sampledata.Generate(time.Now(), 24*time.Hour, *traces, 42)
		fmt.Printf("generated %d spans, %d logs, %d metric series\n", len(d.Spans), len(d.Logs), len(d.Metrics))
		for name, fn := range map[string]func(context.Context, *sampledata.Dataset, nameSet) error{"opensearch": e.seedOpenSearch, "clickhouse": e.seedClickHouse, "prometheus": e.seedPrometheus} {
			if err := fn(ctx, d, demoNames); err != nil {
				fmt.Fprintf(os.Stderr, "seed %s failed: %v\n", name, err)
				os.Exit(1)
			}
			fmt.Println("seeded", name)
		}
	case "seed-incident":
		if err := runSeedIncident(ctx, e, os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "seed-incident failed:", err)
			os.Exit(1)
		}
	case "status":
		bad := false
		report := func(name, v string, err error) {
			if err != nil {
				bad = true
				fmt.Printf("%-34s DOWN: %v\n", name, err)
				return
			}
			fmt.Printf("%-34s %s\n", name, v)
		}
		for _, idx := range []string{osLogs, osSpans} {
			n, err := e.osCount(ctx, idx)
			report("opensearch "+idx, fmt.Sprint(n), err)
		}
		v, err := e.promInstant(ctx, `count(http_server_requests_total)`)
		report("prometheus request series", v, err)
		for _, t := range []string{chLogs, chTraces, "otel_metrics_gauge"} {
			v, err := e.chScalar(ctx, "SELECT count() FROM "+t)
			report("clickhouse otel."+t, v, err)
		}
		if bad {
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown command")
		os.Exit(2)
	}
}
