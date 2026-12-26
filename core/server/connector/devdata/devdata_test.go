// Package devdata holds integration tests that run the built-in connectors against the live local dev data
// stack (deploy/dev/datastack, seeded by cmd/nebula-devdata). They are skipped unless NEBULA_DEVDATA=1, so a
// plain `go test ./...` never needs Docker. See docs/DEVDATA.md.
package devdata

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/clickhouse"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/connector/opensearch"
	"nebula.dev/nebula/core/server/connector/prometheus"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// allowDevStack is what an operator does with connectors.allowed_address_ranges: allow exactly the dev stack's
// address, and nothing wider. The datasources themselves carry no network allowance.
func allowDevStack(t *testing.T) {
	t.Helper()
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
}

func setup(t *testing.T) {
	t.Helper()
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 and run `npm run devdata:up` to run the dev data stack integration tests")
	}
	allowDevStack(t)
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
}

func inst(t *testing.T, cfg map[string]any, secrets map[string]string) connector.Instance {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return connector.Instance{ID: "devdata", Config: b, Secrets: secrets}
}

func osInst(t *testing.T) connector.Instance {
	return inst(t, map[string]any{"baseUrl": "http://127.0.0.1:" + env("NEBULA_DEV_OS_PORT", "19200")}, nil)
}
func promInst(t *testing.T) connector.Instance {
	return inst(t, map[string]any{"baseUrl": "http://127.0.0.1:" + env("NEBULA_DEV_PROM_PORT", "19090")}, nil)
}
func chInst(t *testing.T, password string) connector.Instance {
	return inst(t, map[string]any{"url": "http://127.0.0.1:" + env("NEBULA_DEV_CH_HTTP_PORT", "18123"), "database": "otel", "username": "nebula"},
		map[string]string{"password": password})
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return c
}

func q(s string, args ...any) connector.Request {
	return connector.Request{Query: json.RawMessage(fmt.Sprintf(s, args...))}
}

func col(t *testing.T, f connector.Frame, name string) []any {
	t.Helper()
	for i, fl := range f.Fields {
		if fl.Name == name || strings.HasPrefix(fl.Name, name+"(") {
			return f.Values[i]
		}
	}
	t.Fatalf("frame has no field %q: %+v", name, f.Fields)
	return nil
}

func num(t *testing.T, v any) float64 {
	t.Helper()
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case int:
		return float64(x)
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		var f float64
		if _, err := fmt.Sscan(x, &f); err == nil {
			return f
		}
	}
	t.Fatalf("not a number: %#v", v)
	return 0
}

func TestOpenSearch(t *testing.T) {
	setup(t)
	c := opensearch.New(opensearch.Options{})
	in := osInst(t)
	if err := c.Test(ctx(t), in); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	t.Run("ppl stats by service", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"ppl","query":"source=otel-logs-demo | stats count() by service","limit":100}`))
		if err != nil || len(fr) == 0 {
			t.Fatalf("ppl: %v %v", err, fr)
		}
		svc, cnt := col(t, fr[0], "service"), col(t, fr[0], "count()")
		got := map[string]float64{}
		for i := range svc {
			got[fmt.Sprint(svc[i])] = num(t, cnt[i])
		}
		for _, s := range []string{"frontend", "checkout", "payment", "inventory", "auth"} {
			if got[s] < 100 {
				t.Errorf("service %s has %v logs, want a realistic count", s, got[s])
			}
		}
	})
	t.Run("ppl error spans", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"ppl","query":"source=otel-traces-demo | where status_code = 'ERROR' | stats count() as n, avg(duration_ms) as avg_ms by service"}`))
		if err != nil || len(fr) == 0 || len(fr[0].Values[0]) == 0 {
			t.Fatalf("ppl: %v %v", err, fr)
		}
	})
	t.Run("sql", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"sql","query":"SELECT severity_text, COUNT(*) AS n FROM otel-logs-demo GROUP BY severity_text"}`))
		if err != nil || len(fr) == 0 || len(col(t, fr[0], "severity_text")) < 3 {
			t.Fatalf("sql: %v %v", err, fr)
		}
	})
	t.Run("an error log's trace id resolves to several spans", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"dsl","index":"otel-logs-demo","body":{"query":{"bool":{"filter":[{"term":{"severity_text":"ERROR"}},{"exists":{"field":"trace_id"}}]}}},"limit":1}`))
		if err != nil || len(fr) == 0 || len(col(t, fr[0], "trace_id")) != 1 {
			t.Fatalf("dsl: %v %v", err, fr)
		}
		tid := fmt.Sprint(col(t, fr[0], "trace_id")[0])
		sp, err := c.Query(ctx(t), in, q(`{"type":"dsl","index":"otel-traces-demo","body":{"query":{"term":{"trace_id":%q}}},"limit":50}`, tid))
		if err != nil || len(sp) == 0 || len(col(t, sp[0], "span_id")) < 2 {
			t.Fatalf("spans of trace %s: %v %v", tid, err, sp)
		}
	})
	t.Run("indices and mapping discovery", func(t *testing.T) {
		if fr, err := c.Query(ctx(t), in, q(`{"type":"indices","pattern":"otel-*"}`)); err != nil || len(fr) == 0 {
			t.Fatalf("indices: %v", err)
		}
		if _, err := c.Query(ctx(t), in, q(`{"type":"mapping","index":"otel-logs-demo"}`)); err != nil {
			t.Fatalf("mapping: %v", err)
		}
	})
	t.Run("unreachable endpoint fails the connection test", func(t *testing.T) {
		if err := c.Test(ctx(t), inst(t, map[string]any{"baseUrl": "http://127.0.0.1:1"}, nil)); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("loopback without the operator allowance is blocked, and the datasource cannot allow it itself", func(t *testing.T) {
		netguard.SetPlatform(netguard.DefaultPolicy())
		defer allowDevStack(t)
		in := osInst(t)
		in.Config = json.RawMessage(strings.Replace(string(in.Config), `}`, `,"allowedAddressRanges":["127.0.0.1/32"]}`, 1))
		if err := c.Test(ctx(t), in); err == nil {
			t.Fatal("loopback must need the operator's connectors.allowed_address_ranges")
		}
	})
}

func TestPrometheus(t *testing.T) {
	setup(t)
	c := prometheus.New(prometheus.Options{})
	in := promInst(t)
	if err := c.Test(ctx(t), in); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	t.Run("instant sum by service", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"instant","expr":"sum by (service) (increase(http_server_requests_total[24h]))"}`))
		if err != nil || len(fr) == 0 {
			t.Fatalf("instant: %v", err)
		}
		if len(fr) != 5 || fr[0].Fields[1].Labels["service"] == "" {
			t.Fatalf("want one frame per service, got %d: %+v", len(fr), fr[0].Fields)
		}
	})
	t.Run("range returns a multi-point time series", func(t *testing.T) {
		now := time.Now()
		req := q(`{"type":"range","expr":"sum by (service) (rate(http_server_requests_total[5m]))","step":"5m"}`)
		req.From, req.To = now.Add(-6*time.Hour), now
		fr, err := c.Query(ctx(t), in, req)
		if err != nil || len(fr) == 0 {
			t.Fatalf("range: %v, %d frames", err, len(fr))
		}
		if n := len(fr[0].Values[0]); n < 60 {
			t.Errorf("6h at 5m should give about 72 points, got %d", n)
		}
		if fr[0].Fields[0].Type != connector.TypeTime {
			t.Errorf("first field is %q, want time", fr[0].Fields[0].Type)
		}
	})
	t.Run("histogram quantile", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"type":"instant","expr":"histogram_quantile(0.95, sum by (le, service) (rate(http_server_request_duration_seconds_bucket[1h])))"}`))
		if err != nil || len(fr) == 0 {
			t.Fatalf("quantile: %v", err)
		}
	})
	t.Run("label values discovery", func(t *testing.T) {
		if fr, err := c.Query(ctx(t), in, q(`{"type":"labelValues","label":"service"}`)); err != nil || len(fr) == 0 {
			t.Fatalf("labelValues: %v", err)
		}
	})
	t.Run("bad PromQL is an error", func(t *testing.T) {
		if _, err := c.Query(ctx(t), in, q(`{"type":"instant","expr":"sum by ("}`)); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestClickHouse(t *testing.T) {
	setup(t)
	c := clickhouse.New()
	pw := os.Getenv("NEBULA_DEV_CH_PASSWORD")
	if pw == "" {
		t.Fatal("NEBULA_DEV_CH_PASSWORD is not set; run npm run devdata:up")
	}
	in := chInst(t, pw)
	if err := c.Test(ctx(t), in); err != nil {
		t.Fatalf("test connection: %v", err)
	}
	t.Run("wrong password fails", func(t *testing.T) {
		if err := c.Test(ctx(t), chInst(t, pw+"x")); err == nil {
			t.Fatal("expected an authentication error")
		}
	})
	t.Run("sql group by with time range params", func(t *testing.T) {
		req := q(`{"sql":"SELECT ServiceName, count() AS n FROM otel_logs WHERE Timestamp >= {from:DateTime64(3)} AND Timestamp <= {to:DateTime64(3)} GROUP BY ServiceName ORDER BY n DESC"}`)
		req.From, req.To = time.Now().Add(-25*time.Hour), time.Now().Add(time.Hour)
		fr, err := c.Query(ctx(t), in, req)
		if err != nil || len(fr) == 0 {
			t.Fatalf("sql: %v", err)
		}
		if got := len(col(t, fr[0], "ServiceName")); got != 5 {
			t.Errorf("want 5 services, got %d", got)
		}
	})
	t.Run("logs join spans on trace and span id", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"sql":"SELECT count() AS n FROM otel_logs l INNER JOIN otel_traces t ON l.TraceId = t.TraceId AND l.SpanId = t.SpanId"}`))
		if err != nil || len(fr) == 0 || num(t, col(t, fr[0], "n")[0]) < 1000 {
			t.Fatalf("join: %v %v", err, fr)
		}
	})
	t.Run("metrics tables", func(t *testing.T) {
		for _, tb := range []string{"otel_metrics_gauge", "otel_metrics_sum", "otel_metrics_histogram"} {
			fr, err := c.Query(ctx(t), in, q(`{"sql":"SELECT count() AS n FROM %s"}`, tb))
			if err != nil || len(fr) == 0 || num(t, col(t, fr[0], "n")[0]) == 0 {
				t.Errorf("%s empty or failing: %v", tb, err)
			}
		}
	})
	t.Run("discover tables and columns", func(t *testing.T) {
		fr, err := c.Query(ctx(t), in, q(`{"discover":"tables","database":"otel"}`))
		if err != nil || len(fr) == 0 || len(fr[0].Values[0]) < 5 {
			t.Fatalf("tables: %v %v", err, fr)
		}
		if _, err := c.Query(ctx(t), in, q(`{"discover":"columns","database":"otel","table":"otel_traces"}`)); err != nil {
			t.Fatalf("columns: %v", err)
		}
	})
	t.Run("writes are refused", func(t *testing.T) {
		if _, err := c.Query(ctx(t), in, q(`{"sql":"DROP TABLE otel_logs"}`)); err == nil {
			t.Fatal("DROP must be rejected")
		}
	})
}
