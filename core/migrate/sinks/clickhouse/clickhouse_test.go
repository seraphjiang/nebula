package clickhouse

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
)

func init() { retryBase = time.Millisecond }

type fakeCH struct {
	mu      sync.Mutex
	inserts map[string][]string // table -> NDJSON lines
	status  []int               // statuses to answer the next requests with
	calls   int
	queries []string
}

func (f *fakeCH) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	b, _ := io.ReadAll(r.Body)
	q := r.URL.Query().Get("query")
	if q == "" {
		q = string(b)
	}
	f.queries = append(f.queries, q)
	if len(f.status) > 0 {
		st := f.status[0]
		f.status = f.status[1:]
		if st != 200 {
			http.Error(w, "Code: 62. DB::Exception: Syntax error (pw)", st)
			return
		}
	}
	if strings.HasPrefix(q, "INSERT INTO") {
		tbl := strings.Fields(q)[2]
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			f.inserts[tbl] = append(f.inserts[tbl], l)
		}
		return
	}
	if strings.Contains(q, "system.columns") {
		w.Write([]byte("1\n"))
	}
}

func newSink(t *testing.T, f *fakeCH) *sink {
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	s, err := New(context.Background(), migrate.Params{Config: map[string]any{"url": srv.URL, "database": "otel", "username": "u"}, HTTP: http.DefaultClient,
		Secret: func(n string) (string, bool) { return "pw", n == "password" }})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*sink)
}

func TestPrepareCreatesReplacingTablesAndDetectsRecordID(t *testing.T) {
	f := &fakeCH{inserts: map[string][]string{}}
	s := newSink(t, f)
	if err := s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(f.queries, "\n")
	for _, want := range []string{"CREATE TABLE IF NOT EXISTS otel.otel_logs", "ReplacingMergeTree", "otel.otel_metrics_histogram", "otel.otel_traces"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q", want)
		}
	}
	if !s.hasRID["logs"] {
		t.Fatal("RecordId not detected")
	}
}

func TestWriteMapsRecordsToExporterColumns(t *testing.T) {
	f := &fakeCH{inserts: map[string][]string{}}
	s := newSink(t, f)
	b := migrate.Batch{
		Logs:  []migrate.LogRecord{{ID: "l1", Time: time.Unix(1766707200, 123456789).UTC(), TraceID: "t", Body: "hi", SeverityText: "INFO", SeverityNumber: 9, Resource: map[string]string{"service.name": "svc"}}},
		Spans: []migrate.Span{{ID: "s1", Start: time.Unix(10, 0).UTC(), End: time.Unix(10, 5000).UTC(), Name: "op", StatusCode: "OK"}},
		Points: []migrate.MetricPoint{{ID: "g", Name: "m", Type: migrate.MetricGauge, Time: time.Unix(1, 0).UTC(), Value: 2},
			{ID: "h", Name: "h", Type: migrate.MetricHistogram, Time: time.Unix(1, 0).UTC(), Count: 3, Bounds: []float64{1}, BucketCounts: []uint64{1, 2}},
			{ID: "c", Name: "c", Type: migrate.MetricSum, Monotonic: true, Time: time.Unix(1, 0).UTC()}},
	}
	if err := s.Write(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if got := f.inserts["otel.otel_logs"][0]; !strings.Contains(got, `"Timestamp":"2025-12-26 00:00:00.123456789"`) || !strings.Contains(got, `"ServiceName":"svc"`) || !strings.Contains(got, `"RecordId":"l1"`) {
		t.Fatalf("log row: %s", got)
	}
	if got := f.inserts["otel.otel_traces"][0]; !strings.Contains(got, `"Duration":5000`) || !strings.Contains(got, `"SpanName":"op"`) {
		t.Fatalf("span row: %s", got)
	}
	if len(f.inserts["otel.otel_metrics_gauge"]) != 1 || len(f.inserts["otel.otel_metrics_sum"]) != 1 || !strings.Contains(f.inserts["otel.otel_metrics_histogram"][0], `"BucketCounts":[1,2]`) {
		t.Fatalf("%v", f.inserts)
	}
}

func TestTransientRetriedPermanentNotAndNoSecretInError(t *testing.T) {
	one := migrate.Batch{Logs: []migrate.LogRecord{{ID: "1", Time: time.Now()}}}
	f := &fakeCH{inserts: map[string][]string{}, status: []int{503, 500}}
	if err := newSink(t, f).Write(context.Background(), one); err != nil || f.calls != 3 {
		t.Fatalf("%v calls %d", err, f.calls)
	}
	f = &fakeCH{inserts: map[string][]string{}, status: []int{400, 200}}
	err := newSink(t, f).Write(context.Background(), one)
	if err == nil || f.calls != 1 || strings.Contains(err.Error(), "(pw)") || !strings.Contains(err.Error(), "***") {
		t.Fatalf("permanent error must not retry and must scrub the password: %v calls %d", err, f.calls)
	}
	f = &fakeCH{inserts: map[string][]string{}, status: []int{503, 503, 503, 503, 503, 503}}
	if err := newSink(t, f).Write(context.Background(), one); err == nil || f.calls != maxAttempts {
		t.Fatalf("%v calls %d", err, f.calls)
	}
}

func TestIdentifiersValidated(t *testing.T) {
	for _, cfg := range []map[string]any{{"url": "http://x", "database": "a;b"}, {"url": "http://x", "tables": map[string]any{"logs": "t; DROP"}}, {"url": "http://x", "tables": map[string]any{"bogus": "t"}}} {
		if _, err := New(context.Background(), migrate.Params{Config: cfg, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "", false }}); err == nil {
			t.Errorf("%v accepted", cfg)
		}
	}
}
