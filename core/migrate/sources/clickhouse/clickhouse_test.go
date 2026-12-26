package clickhouse_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/sources/clickhouse"
)

// fake ClickHouse HTTP interface: answers by recognising the statement, records them.
func fake(t *testing.T, stmts *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "nebula" || p != "pw" {
			http.Error(w, "Code: 516. Authentication failed", 403)
			return
		}
		if r.URL.Query().Get("readonly") != "2" {
			http.Error(w, "readonly must be set", 400)
			return
		}
		b, _ := io.ReadAll(r.Body)
		q := string(b)
		*stmts = append(*stmts, q)
		switch {
		case strings.Contains(q, "FROM system.tables"):
			w.Write([]byte(`{"name":"otel_logs","total_rows":"2"}` + "\n" + `{"name":"otel_metrics_histogram","total_rows":"1"}` + "\n" + `{"name":"app_events","total_rows":"1"}` + "\n" + `{"name":"unrelated","total_rows":"5"}` + "\n"))
		case strings.Contains(q, "FROM system.columns"):
			switch {
			case strings.Contains(q, "'otel_logs'"):
				w.Write([]byte(`{"name":"Timestamp"}` + "\n" + `{"name":"Body"}` + "\n"))
			case strings.Contains(q, "'otel_metrics_histogram'"):
				w.Write([]byte(`{"name":"TimeUnix"}` + "\n"))
			default:
				w.Write([]byte(`{"name":"ts"}` + "\n"))
			}
		case strings.Contains(q, "min("):
			w.Write([]byte(`{"lo":"2026-12-26 00:00:00.000","hi":"2026-12-26 00:05:00.250"}` + "\n"))
		case strings.Contains(q, "count() AS n"):
			w.Write([]byte(`{"n":"2"}` + "\n"))
		case strings.Contains(q, "FROM otel.otel_logs"):
			w.Write([]byte(`{"Timestamp":"2026-12-26 00:00:01.500123456","TraceId":"E19FF86107285CFBAE05E9C635BEF45A","SpanId":"0","SeverityText":"warning","SeverityNumber":0,"ServiceName":"checkout","Body":"slow","ResourceAttributes":{"host.name":"h1"},"LogAttributes":{"http.route":"/pay","n":5}}` + "\n" +
				`{"Timestamp":"2026-12-26 00:00:02.000000000","Body":"second","SeverityText":"","SeverityNumber":17}` + "\n"))
		case strings.Contains(q, "FROM otel.otel_metrics_histogram"):
			w.Write([]byte(`{"TimeUnix":"2026-12-26 00:00:30.000","MetricName":"lat","ServiceName":"auth","Attributes":{"a":"b"},"Count":4,"Sum":1.5,"BucketCounts":[1,2,1],"ExplicitBounds":[0.1,1]}` + "\n"))
		case strings.Contains(q, "FROM otel.app_events"):
			w.Write([]byte(`{"ts":1766707201,"msg":"hello","lvl":"ERROR","region":"eu","svc":"api"}` + "\n"))
		default:
			http.Error(w, "unexpected: "+q, 400)
		}
	}))
}

func newSrc(t *testing.T, url string, sel migrate.Selection) migrate.Source {
	s, err := clickhouse.New(context.Background(), migrate.Params{Config: map[string]any{"url": url, "database": "otel", "username": "nebula"}, HTTP: http.DefaultClient,
		Selection: sel, Secret: func(string) (string, bool) { return "pw", true }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDiscoverAndOTelExporterMapping(t *testing.T) {
	var stmts []string
	srv := fake(t, &stmts)
	defer srv.Close()
	src := newSrc(t, srv.URL, migrate.Selection{Names: []string{"otel_*"}, Filter: "ServiceName = 'checkout'"})
	st, err := src.Discover(context.Background())
	if err != nil || len(st) != 2 || st[0].Signal != migrate.Logs || st[1].Meta["kind"] != "histogram" || st[0].Est != 2 || st[0].Max.IsZero() {
		t.Fatalf("%+v %v", st, err)
	}
	w := migrate.Window{From: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)}
	var logs []migrate.LogRecord
	if err := src.Read(context.Background(), st[0], w, func(b migrate.Batch) error { logs = append(logs, b.Logs...); return nil }); err != nil {
		t.Fatal(err)
	}
	last := stmts[len(stmts)-1]
	if !strings.Contains(last, "Timestamp >= parseDateTime64BestEffort('2026-12-26T00:00:00Z'") || !strings.Contains(last, "AND (ServiceName = 'checkout')") || !strings.Contains(last, "ORDER BY Timestamp") {
		t.Fatalf("window or filter missing in %q", last)
	}
	l := logs[0]
	if len(logs) != 2 || l.SeverityText != "WARN" || l.SeverityNumber != 13 || l.TraceID != "e19ff86107285cfbae05e9c635bef45a" || l.SpanID != "" ||
		l.Resource["service.name"] != "checkout" || l.Resource["host.name"] != "h1" || l.Attributes["n"] != "5" || l.Time.Nanosecond() != 500123456 {
		t.Fatalf("log mapping: %+v", l)
	}
	if logs[1].SeverityText != "ERROR" || logs[1].SeverityNumber != 17 || logs[1].ID == l.ID {
		t.Fatalf("number only severity: %+v", logs[1])
	}
	var pts []migrate.MetricPoint
	if err := src.Read(context.Background(), st[1], w, func(b migrate.Batch) error { pts = append(pts, b.Points...); return nil }); err != nil {
		t.Fatal(err)
	}
	p := pts[0]
	if p.Type != migrate.MetricHistogram || p.Count != 4 || p.Sum != 1.5 || len(p.BucketCounts) != 3 || len(p.Bounds) != 2 || p.Resource["service.name"] != "auth" {
		t.Fatalf("histogram: %+v", p)
	}
	if n, err := src.Count(context.Background(), st[0], w); err != nil || n != 2 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestGenericMapping(t *testing.T) {
	var stmts []string
	srv := fake(t, &stmts)
	defer srv.Close()
	src := newSrc(t, srv.URL, migrate.Selection{Names: []string{"app_events"}, Options: map[string]any{"mapping": map[string]any{"tables": map[string]any{
		"app_events": map[string]any{"signal": "logs", "restAsAttributes": true, "columns": map[string]any{"time": "ts", "body": "msg", "severityText": "lvl", "service": "svc"}}}}}})
	st, err := src.Discover(context.Background())
	if err != nil || len(st) != 1 || st[0].Meta["timeColumn"] != "ts" {
		t.Fatalf("%+v %v", st, err)
	}
	var logs []migrate.LogRecord
	_ = src.Read(context.Background(), st[0], migrate.Window{From: time.Unix(0, 0), To: time.Now()}, func(b migrate.Batch) error { logs = append(logs, b.Logs...); return nil })
	if len(logs) != 1 || logs[0].Body != "hello" || logs[0].Attributes["region"] != "eu" || logs[0].Resource["service.name"] != "api" || logs[0].Time.Unix() != 1766707201 || logs[0].SeverityNumber != 17 {
		t.Fatalf("%+v", logs)
	}
	if _, ok := logs[0].Attributes["msg"]; ok {
		t.Fatal("mapped column leaked into attributes")
	}
}

func TestGuards(t *testing.T) {
	var stmts []string
	srv := fake(t, &stmts)
	defer srv.Close()
	if _, err := clickhouse.New(context.Background(), migrate.Params{Config: map[string]any{"url": srv.URL}, HTTP: http.DefaultClient,
		Selection: migrate.Selection{Filter: "1=1; DROP TABLE x"}, Secret: func(string) (string, bool) { return "", false }}); err == nil {
		t.Fatal("multi statement filter accepted")
	}
	src := newSrc(t, srv.URL, migrate.Selection{})
	err := src.Read(context.Background(), migrate.Stream{Name: "x; DROP TABLE y", Signal: migrate.Logs, Meta: map[string]string{"timeColumn": "ts"}}, migrate.Window{}, func(migrate.Batch) error { return nil })
	if err == nil || len(stmts) != 0 {
		t.Fatalf("hostile table name reached the server: %v %v", err, stmts)
	}
	bad, _ := clickhouse.New(context.Background(), migrate.Params{Config: map[string]any{"url": srv.URL, "username": "nebula"}, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "nope", true }})
	if _, err := bad.Discover(context.Background()); err == nil || strings.Contains(err.Error(), "nope") {
		t.Fatalf("auth failure: %v", err)
	}
}
