package builtin_test

// Live migration tests against the local dev data stack (docs/DEVDATA.md). Skipped unless NEBULA_DEVDATA=1. They only
// create indices and tables prefixed migrate_test_ and remove them afterwards.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/builtin"
	"nebula.dev/nebula/core/server/connector/netguard"
)

func port(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func setup(t *testing.T) (osURL, promURL, chURL string, env *migrate.Env) {
	t.Helper()
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 and run `npm run devdata:up` to run the live migration tests")
	}
	// the operator allows exactly the dev stack address, as the connector tests do
	old := netguard.Platform()
	netguard.SetPlatform(netguard.Policy{Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}, BlockPrivate: true})
	t.Cleanup(func() { netguard.SetPlatform(old) })
	p := os.Getenv("NEBULA_DEVDATA_ENV")
	if p == "" {
		h, _ := os.UserHomeDir()
		p = filepath.Join(h, ".config", "nebula", "devdata.env")
	}
	if f, err := os.Open(p); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok && os.Getenv(k) == "" {
				t.Setenv(k, v)
			}
		}
	}
	if os.Getenv("NEBULA_DEV_CH_PASSWORD") == "" {
		t.Fatal("NEBULA_DEV_CH_PASSWORD is not set; run npm run devdata:up")
	}
	reg := migrate.NewRegistry()
	if err := builtin.Register(reg); err != nil {
		t.Fatal(err)
	}
	env = &migrate.Env{Registry: reg, Backoff: 10 * time.Millisecond, HTTP: func(narrow []string) (*http.Client, error) {
		r, err := netguard.ParseRanges(narrow)
		if err != nil {
			return nil, err
		}
		return netguard.NewClient(netguard.Options{Narrow: r, Timeout: time.Minute}), nil
	}}
	return "http://127.0.0.1:" + port("NEBULA_DEV_OS_PORT", "19200"), "http://127.0.0.1:" + port("NEBULA_DEV_PROM_PORT", "19090"),
		"http://127.0.0.1:" + port("NEBULA_DEV_CH_HTTP_PORT", "18123"), env
}

func chExec(t *testing.T, base, q string) string {
	t.Helper()
	req, _ := http.NewRequest("POST", base+"/?database=otel", strings.NewReader(q))
	req.SetBasicAuth("nebula", os.Getenv("NEBULA_DEV_CH_PASSWORD"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("clickhouse %d: %s", resp.StatusCode, b)
	}
	return strings.TrimSpace(string(b))
}

var testTables = []string{"logs", "traces", "gauge", "sum", "hist"}

func cleanup(t *testing.T, osURL, chURL string) {
	del := func() {
		for _, tb := range testTables {
			chExec(t, chURL, "DROP TABLE IF EXISTS otel.migrate_test_"+tb)
		}
		for _, ix := range []string{"logs", "traces", "metrics"} {
			req, _ := http.NewRequest("DELETE", osURL+"/migrate_test_"+ix, nil)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}
	del()
	t.Cleanup(del)
}

func chSink(chURL string) string {
	return fmt.Sprintf(`
sink:
  type: clickhouse
  config:
    url: %q
    database: otel
    username: nebula
    tables: {logs: migrate_test_logs, traces: migrate_test_traces, gauge: migrate_test_gauge, sum: migrate_test_sum, histogram: migrate_test_hist}
  secrets: {password: {env: NEBULA_DEV_CH_PASSWORD}}
`, chURL)
}

func runJob(t *testing.T, env *migrate.Env, spec string, verifyOK bool) (*migrate.Result, *migrate.VerifyReport) {
	t.Helper()
	j, err := migrate.ParseJob([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	j.Run.Checkpoint = filepath.Join(t.TempDir(), "cp.json")
	ctx := context.Background()
	s, err := env.Open(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	res, err := s.Run(ctx, migrate.RunOptions{})
	if err != nil {
		t.Fatalf("run: %v %+v", err, res)
	}
	rep, err := s.Verify(ctx, 25)
	if err != nil {
		t.Fatal(err)
	}
	if rep.OK != verifyOK {
		t.Fatalf("verify ok=%v want %v: %+v", rep.OK, verifyOK, rep)
	}
	return res, rep
}

func TestLiveClickHouseToOpenSearch(t *testing.T) {
	osURL, _, chURL, env := setup(t)
	cleanup(t, osURL, chURL)
	spec := fmt.Sprintf(`
source:
  type: clickhouse
  config: {url: %q, database: otel, username: nebula}
  secrets: {password: {env: NEBULA_DEV_CH_PASSWORD}}
sink:
  type: opensearch
  config:
    baseUrl: %q
    indices: {logs: migrate_test_logs, traces: migrate_test_traces, metrics: migrate_test_metrics}
selection: {names: ["otel_logs", "otel_traces", "otel_metrics_*"], from: "-72h", to: "now"}
mapping: {attributeRename: {"http.route": "route"}}
run: {window: 6h, concurrency: 4, batchSize: 500}
`, chURL, osURL)
	res, rep := runJob(t, env, spec, true)
	if res.Records[migrate.Logs] < 1000 || res.Records[migrate.Traces] < 1000 || res.Records[migrate.Metrics] < 1000 {
		t.Fatalf("expected the demo data set: %+v", res.Records)
	}
	for _, s := range rep.Samples {
		if s.Checked == 0 {
			t.Fatalf("sample was skipped: %+v", s)
		}
	}
	// replay is idempotent: the same data again, counts unchanged
	res2, _ := runJob(t, env, spec, true)
	if res2.Records[migrate.Logs] != res.Records[migrate.Logs] {
		t.Fatalf("%+v vs %+v", res2.Records, res.Records)
	}
}

func TestLiveOpenSearchToClickHouse(t *testing.T) {
	osURL, _, chURL, env := setup(t)
	cleanup(t, osURL, chURL)
	spec := fmt.Sprintf(`
source:
  type: opensearch
  config: {baseUrl: %q}
selection: {names: ["otel-logs-demo", "otel-traces-demo"], from: "-72h", to: "now"}
mapping: {attributeRename: {http_route: http.route, http_method: http.method, http_status: http.status_code}}
run: {window: 6h, concurrency: 4}
%s`, osURL, chSink(chURL))
	res, _ := runJob(t, env, spec, true)
	if res.Records[migrate.Logs] < 1000 || res.Records[migrate.Traces] < 1000 {
		t.Fatalf("%+v", res.Records)
	}
	if n := chExec(t, chURL, "SELECT count() FROM otel.migrate_test_logs WHERE ServiceName != '' AND ResourceAttributes['host.name'] != ''"); n == "0" {
		t.Fatal("service and host did not reach resource attributes")
	}
	if n := chExec(t, chURL, "SELECT count() FROM otel.migrate_test_logs WHERE LogAttributes['http.route'] != ''"); n == "0" {
		t.Fatal("attributeRename not applied")
	}
	// the logs carry the trace and span ids of real spans: join like the dev stack example query
	if n := chExec(t, chURL, "SELECT count() FROM otel.migrate_test_logs l JOIN otel.migrate_test_traces t ON l.TraceId = t.TraceId AND l.SpanId = t.SpanId"); n == "0" {
		t.Fatal("logs and traces do not join after migration")
	}
}

func TestLivePrometheusToClickHouse(t *testing.T) {
	osURL, promURL, chURL, env := setup(t)
	cleanup(t, osURL, chURL)
	spec := fmt.Sprintf(`
source:
  type: prometheus
  config: {baseUrl: %q}
selection: {names: ["http_server_*", "process_cpu_usage", "up"], from: "-6h", to: "now"}
run: {window: 2h, step: 60s}
%s`, promURL, chSink(chURL))
	res, rep := runJob(t, env, spec, true)
	if res.Records[migrate.Metrics] < 100 {
		t.Fatalf("%+v", res.Records)
	}
	if n := chExec(t, chURL, "SELECT count() FROM otel.migrate_test_hist WHERE length(BucketCounts) = length(ExplicitBounds) + 1 AND Count > 0"); n == "0" {
		t.Fatal("no histogram points with consistent buckets")
	}
	if n := chExec(t, chURL, "SELECT count() FROM otel.migrate_test_sum WHERE IsMonotonic AND ServiceName = 'demo'"); n == "0" {
		t.Fatalf("job label did not become service.name; verify: %+v", rep.Counts)
	}
}

// Without the operator allowance the guard blocks the dev stack (loopback): the migration cannot be pointed at it.
func TestLiveLoopbackBlockedWithoutAllowance(t *testing.T) {
	osURL, _, _, env := setup(t)
	netguard.SetPlatform(netguard.DefaultPolicy())
	j, err := migrate.ParseJob([]byte(fmt.Sprintf("source: {type: opensearch, config: {baseUrl: %q}}\nsink: {type: opensearch, config: {baseUrl: %q}}\nselection: {from: \"-1h\", to: now}\nrun: {checkpoint: %q}\n",
		osURL, osURL, filepath.Join(t.TempDir(), "cp"))))
	if err != nil {
		t.Fatal(err)
	}
	s, err := env.Open(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Plan(context.Background()); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("loopback must be refused by the guard: %v", err)
	}
}
