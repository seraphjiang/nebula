package opensearch_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/sources/opensearch"
)

// fake OpenSearch with three indices (otel logs, ECS logs, otel spans) and a two page scroll.
func fake(t *testing.T, bodies *[]map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "pw" {
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		var body map[string]any
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		*bodies = append(*bodies, body)
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, "/_cat/indices"):
			w.Write([]byte(`[{"index":"otel-logs-a","docs.count":"3"},{"index":"ecs-app","docs.count":"1"},{"index":"otel-traces-a","docs.count":"1"},{"index":".kibana","docs.count":"9"}]`))
		case strings.HasSuffix(p, "/_mapping"):
			switch {
			case strings.Contains(p, "ecs-app"):
				w.Write([]byte(`{"ecs-app":{"mappings":{"properties":{"@timestamp":{"type":"date"},"message":{"type":"text"},"log":{"properties":{"level":{"type":"keyword"}}},"ecs":{"properties":{"version":{"type":"keyword"}}}}}}}`))
			case strings.Contains(p, "traces"):
				w.Write([]byte(`{"otel-traces-a":{"mappings":{"properties":{"@timestamp":{"type":"date"},"span_id":{"type":"keyword"},"parent_span_id":{"type":"keyword"},"trace_id":{"type":"keyword"},"name":{"type":"keyword"}}}}}`))
			default:
				w.Write([]byte(`{"otel-logs-a":{"mappings":{"properties":{"@timestamp":{"type":"date"},"body":{"type":"text"},"trace_id":{"type":"keyword"},"severity_text":{"type":"keyword"}}}}}`))
			}
		case strings.HasSuffix(p, "/_search") && r.URL.Query().Get("size") == "0":
			w.Write([]byte(`{"aggregations":{"lo":{"value":1766707200000},"hi":{"value":1766707500000}}}`))
		case strings.HasSuffix(p, "/_count"):
			w.Write([]byte(`{"count":3}`))
		case strings.HasSuffix(p, "/_search") && r.URL.Query().Get("scroll") != "":
			switch {
			case strings.Contains(p, "ecs-app"):
				w.Write([]byte(`{"_scroll_id":"s1","hits":{"hits":[{"_id":"e1","_source":{"@timestamp":"2026-12-26T00:00:03Z","message":"disk full","log":{"level":"critical"},"trace":{"id":"0af7651916cd43dd8448eb211c80319c"},"service":{"name":"billing","version":"1.2"},"host":{"name":"h9"},"labels":{"team":"x"},"ecs":{"version":"8.0"}}}]}}`))
			case strings.Contains(p, "traces"):
				w.Write([]byte(`{"_scroll_id":"s2","hits":{"hits":[{"_id":"sp1","_source":{"@timestamp":"2026-12-26T00:00:00.000000100Z","end_time":"2026-12-26T00:00:00.250Z","trace_id":"0af7651916cd43dd8448eb211c80319c","span_id":"b7ad6b7169203331","parent_span_id":"","name":"GET /x","kind":"SERVER","status_code":"ERROR","service":"web","attributes":{"http_route":"/x"}}}]}}`))
			default:
				w.Write([]byte(`{"_scroll_id":"s3","hits":{"hits":[{"_id":"a","_source":{"@timestamp":"2026-12-26T00:00:01Z","body":"one","severity_text":"INFO","service":"web","host":"h1","attributes":{"k":1,"nested":{"x":true}},"resource":{"cloud.region":"eu"}}},{"_id":"b","_source":{"@timestamp":"2026-12-26T00:00:02Z","body":"two","severity_text":"ERROR","severity_number":17}}]}}`))
			}
		case p == "/_search/scroll" && r.Method == "POST":
			w.Write([]byte(`{"_scroll_id":"s3","hits":{"hits":[]}}`))
		case p == "/_search/scroll" && r.Method == "DELETE":
			w.Write([]byte(`{"succeeded":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestDiscoverDetectsSchemasAndMapsDocuments(t *testing.T) {
	var bodies []map[string]any
	srv := fake(t, &bodies)
	defer srv.Close()
	src, err := opensearch.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": srv.URL, "username": "u"}, HTTP: http.DefaultClient,
		Selection: migrate.Selection{Filter: "level:error"}, Secret: secretOnly("pw")})
	if err != nil {
		t.Fatal(err)
	}
	st, err := src.Discover(context.Background())
	if err != nil || len(st) != 3 {
		t.Fatalf("%+v %v (dot indices must be skipped)", st, err)
	}
	by := map[string]migrate.Stream{}
	for _, s := range st {
		by[s.Name] = s
	}
	if by["otel-logs-a"].Signal != migrate.Logs || by["otel-logs-a"].Meta["schema"] != "otel" || by["ecs-app"].Meta["schema"] != "ecs" ||
		by["otel-traces-a"].Signal != migrate.Traces || by["otel-logs-a"].Est != 3 || by["otel-logs-a"].Min.IsZero() {
		t.Fatalf("detection: %+v", by)
	}
	w := migrate.Window{From: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)}
	read := func(name string) migrate.Batch {
		var out migrate.Batch
		if err := src.Read(context.Background(), by[name], w, func(b migrate.Batch) error {
			out.Logs, out.Spans = append(out.Logs, b.Logs...), append(out.Spans, b.Spans...)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	l := read("otel-logs-a").Logs
	if len(l) != 2 || l[0].Body != "one" || l[0].Resource["service.name"] != "web" || l[0].Resource["host.name"] != "h1" || l[0].Resource["cloud.region"] != "eu" ||
		l[0].Attributes["k"] != "1" || l[0].Attributes["nested.x"] != "true" || l[1].SeverityNumber != 17 || l[0].ID == l[1].ID {
		t.Fatalf("otel logs: %+v", l)
	}
	e := read("ecs-app").Logs[0]
	if e.SeverityText != "FATAL" || e.SeverityNumber != 21 || e.TraceID != "0af7651916cd43dd8448eb211c80319c" || e.Resource["service.name"] != "billing" ||
		e.Resource["service.version"] != "1.2" || e.Resource["host.name"] != "h9" || e.Attributes["team"] != "x" || e.Body != "disk full" || e.Attributes["ecs.version"] != "" {
		t.Fatalf("ecs log: %+v", e)
	}
	sp := read("otel-traces-a").Spans[0]
	if sp.Name != "GET /x" || sp.Kind != "SERVER" || sp.StatusCode != "ERROR" || sp.ParentSpanID != "" || sp.End.Sub(sp.Start) != 250*time.Millisecond-100*time.Nanosecond ||
		sp.Attributes["http_route"] != "/x" || sp.Resource["service.name"] != "web" {
		t.Fatalf("span: %+v", sp)
	}
	// the query carries the window and the Lucene filter; scroll contexts are released
	var q map[string]any
	for _, b := range bodies {
		if b["size"] == float64(1000) {
			q = b
		}
	}
	js, _ := json.Marshal(q)
	if !strings.Contains(string(js), `"gte":"2026-12-26T00:00:00Z"`) || !strings.Contains(string(js), `"lt":"2026-12-26T01:00:00Z"`) || !strings.Contains(string(js), `"query":"level:error"`) {
		t.Fatalf("query: %s", js)
	}
	cleared := false
	for _, b := range bodies {
		cleared = cleared || b["scroll_id"] == "s3"
	}
	if !cleared {
		t.Fatal("scroll was not cleared")
	}
	if n, err := src.Count(context.Background(), by["otel-logs-a"], w); err != nil || n != 3 {
		t.Fatalf("%d %v", n, err)
	}
}

func TestGenericNeedsTimeFieldAndAuth(t *testing.T) {
	var bodies []map[string]any
	srv := fake(t, &bodies)
	defer srv.Close()
	bad, _ := opensearch.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": srv.URL, "username": "u"}, HTTP: http.DefaultClient, Secret: secretOnly("wrong")})
	if _, err := bad.Discover(context.Background()); err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("%v", err)
	}
	if _, err := opensearch.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": "ftp://x"}, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "", false }}); err == nil {
		t.Fatal("non http url accepted")
	}
}

func secretOnly(v string) func(string) (string, bool) {
	return func(n string) (string, bool) {
		if n == "password" {
			return v, true
		}
		return "", false
	}
}
