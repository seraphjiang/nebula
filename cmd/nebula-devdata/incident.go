package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"nebula.dev/nebula/core/sampledata"
)

// The on-call drill lives in its own namespace, so the demo data is never touched: its own OpenSearch indices, its
// own ClickHouse database, and its own Prometheus container (job label drill).
var drillNames = nameSet{OSLogs: "otel-logs-drill", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"}

const incidentSeed = 7

// incidentKeyJSON is the on-disk shape of the answer key (times RFC3339, UTC).
type incidentKeyJSON struct {
	Service      string   `json:"service"`
	FirstBad     string   `json:"firstBad"`
	CauseWords   []string `json:"causeWords"`
	AlertFiredAt string   `json:"alertFiredAt"`
}

func encodeIncidentKey(k sampledata.IncidentKey) ([]byte, error) {
	return json.MarshalIndent(incidentKeyJSON{
		Service:      k.Service,
		FirstBad:     k.FirstBad.UTC().Format(time.RFC3339),
		CauseWords:   k.CauseWords,
		AlertFiredAt: k.AlertFiredAt.UTC().Format(time.RFC3339),
	}, "", "  ")
}

// writeKeyFile writes the key with mode 0600, also when the file already exists with looser permissions.
func writeKeyFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func defaultKeyPath() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config", "nebula", "drill-key.json")
}

func runSeedIncident(ctx context.Context, e endpoints, args []string) error {
	fs := flag.NewFlagSet("seed-incident", flag.ContinueOnError)
	keyOut := fs.String("key-out", defaultKeyPath(), "file the answer key is written to (mode 0600, never printed)")
	prom := fs.String("prom", "http://"+net.JoinHostPort("127.0.0.1", getenv("NEBULA_DEV_DRILL_PROM_PORT", "19091")), "URL of the drill Prometheus (nebula-dev-drill-prometheus)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	d, key := sampledata.GenerateIncident(time.Now(), incidentSeed)
	kb, err := encodeIncidentKey(key)
	if err != nil {
		return err
	}
	fmt.Printf("generated %d spans, %d logs, %d metric series\n", len(d.Spans), len(d.Logs), len(d.Metrics))
	if err := e.seedOpenSearch(ctx, d, drillNames); err != nil {
		return fmt.Errorf("opensearch: %w", err)
	}
	fmt.Println("seeded opensearch")
	if err := e.seedClickHouse(ctx, d, drillNames); err != nil {
		return fmt.Errorf("clickhouse: %w", err)
	}
	fmt.Println("seeded clickhouse")
	pe := e
	pe.Prom = *prom
	if err := pe.seedPrometheus(ctx, d, drillNames); err != nil {
		return fmt.Errorf("prometheus: %w", err)
	}
	fmt.Println("seeded prometheus")
	if err := writeKeyFile(*keyOut, kb); err != nil {
		return fmt.Errorf("key file: %w", err)
	}
	fmt.Println("answer key written")
	return nil
}
