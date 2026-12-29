package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	// Decoys are the red herrings of a noisy incident (seed-incident --noise); absent without it. The scorer ignores them: the result notes
	// `noise: on` and which decoy words the player's cause mentions.
	Decoys []decoyJSON `json:"decoys,omitempty"`
}

type decoyJSON struct {
	Kind    string   `json:"kind"`
	Service string   `json:"service"`
	At      string   `json:"at"`
	Until   string   `json:"until"`
	Text    string   `json:"text"`
	Words   []string `json:"words"`
}

func encodeIncidentKey(k sampledata.IncidentKey) ([]byte, error) {
	out := incidentKeyJSON{
		Service:      k.Service,
		FirstBad:     k.FirstBad.UTC().Format(time.RFC3339),
		CauseWords:   k.CauseWords,
		AlertFiredAt: k.AlertFiredAt.UTC().Format(time.RFC3339),
	}
	for _, d := range k.Decoys {
		out.Decoys = append(out.Decoys, decoyJSON{Kind: d.Kind, Service: d.Service, At: d.At.UTC().Format(time.RFC3339), Until: d.Until.UTC().Format(time.RFC3339), Text: d.Text, Words: d.Words})
	}
	return json.MarshalIndent(out, "", "  ")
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

func defaultKeyPath() (string, error) {
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory, pass --key-out: %w", err)
	}
	return filepath.Join(h, ".config", "nebula", "drill-key.json"), nil
}

// sameEndpoint compares two base URLs by scheme, host and port, ignoring a trailing slash and the default port.
func sameEndpoint(a, b string) bool {
	norm := func(s string) string {
		u, err := url.Parse(strings.TrimSpace(s))
		if err != nil || u.Host == "" {
			return "invalid:" + s
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			host = "127.0.0.1"
		}
		return strings.ToLower(u.Scheme) + "://" + net.JoinHostPort(host, port) + strings.TrimRight(u.Path, "/")
	}
	return norm(a) == norm(b)
}

// drillSeriesMatcher is the only matcher the seeder ever deletes with. It is a constant, not built from input.
const drillSeriesMatcher = `{job="drill"}`

// resetDrillPrometheus deletes the previous drill series so a second seed-incident can write its own (the values depend on the generation
// time, and Prometheus rejects a duplicate timestamp with a different value). It needs the admin API, which only the drill-prometheus
// container turns on. Hard limits: the job must be the drill job, the URL must not be the demo Prometheus, the matcher is the constant above.
// A failure aborts the seed before anything was written (never a half re-seed).
func resetDrillPrometheus(ctx context.Context, promURL, demoProm string, n nameSet) error {
	if n.PromJob != "drill" {
		return fmt.Errorf("refusing to delete series of job %q: only job \"drill\" is ever deleted", n.PromJob)
	}
	if sameEndpoint(promURL, demoProm) {
		return fmt.Errorf("refusing to delete series on %s: it is the demo Prometheus", promURL)
	}
	base := strings.TrimRight(promURL, "/")
	q := url.Values{"match[]": {drillSeriesMatcher}}
	c, b, err := do(ctx, "POST", base+"/api/v1/admin/tsdb/delete_series?"+q.Encode(), nil, nil, "", "")
	if err == nil && c/100 != 2 {
		return fmt.Errorf("cannot clear the previous drill series on %s (HTTP %d): the drill Prometheus needs --web.enable-admin-api; recreate it with: docker compose --env-file ~/.config/nebula/devdata.env up -d --no-deps --force-recreate drill-prometheus", promURL, c)
	}
	if err := must(c, b, err, "prometheus delete drill series"); err != nil {
		return err
	}
	c, b, err = do(ctx, "POST", base+"/api/v1/admin/tsdb/clean_tombstones", nil, nil, "", "")
	return must(c, b, err, "prometheus clean tombstones")
}

func runSeedIncident(ctx context.Context, e endpoints, args []string) error {
	fs := flag.NewFlagSet("seed-incident", flag.ContinueOnError)
	def, kerr := defaultKeyPath()
	keyOut := fs.String("key-out", def, "file the answer key is written to (mode 0600, never printed)")
	prom := fs.String("prom", "http://"+net.JoinHostPort("127.0.0.1", getenv("NEBULA_DEV_DRILL_PROM_PORT", "19091")), "URL of the drill Prometheus (nebula-dev-drill-prometheus)")
	noise := fs.Bool("noise", false, "add the decoys of the second drill (an unrelated deploy, a harmless blip, steady auth warnings, a late config change); the answer key is the same")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *keyOut == "" {
		return kerr
	}
	if sameEndpoint(*prom, e.Prom) {
		return fmt.Errorf("refusing --prom %s: it is the demo Prometheus; the drill series belong in nebula-dev-drill-prometheus", *prom)
	}
	if err := drillNames.validate(); err != nil {
		return err
	}
	if err := resetDrillPrometheus(ctx, *prom, e.Prom, drillNames); err != nil {
		return fmt.Errorf("prometheus reset: %w", err)
	}
	now := time.Now()
	names := drillNames
	names.PromRun = strconv.FormatInt(now.Unix(), 10)
	d, key := sampledata.GenerateIncidentOpts(now, incidentSeed, sampledata.IncidentOptions{Noise: *noise})
	kb, err := encodeIncidentKey(key)
	if err != nil {
		return err
	}
	fmt.Printf("generated %d spans, %d logs, %d metric series\n", len(d.Spans), len(d.Logs), len(d.Metrics))
	if err := e.seedOpenSearch(ctx, d, names); err != nil {
		return fmt.Errorf("opensearch: %w", err)
	}
	fmt.Println("seeded opensearch")
	if err := e.seedClickHouse(ctx, d, names); err != nil {
		return fmt.Errorf("clickhouse: %w", err)
	}
	fmt.Println("seeded clickhouse")
	pe := e
	pe.Prom = *prom
	if err := pe.seedPrometheus(ctx, d, names); err != nil {
		return fmt.Errorf("prometheus: %w", err)
	}
	fmt.Println("seeded prometheus")
	if err := writeKeyFile(*keyOut, kb); err != nil {
		return fmt.Errorf("key file: %w", err)
	}
	fmt.Println("answer key written")
	return nil
}
