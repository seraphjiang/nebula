package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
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

type fakeOS struct {
	mu       sync.Mutex
	docs     map[string]map[string]any // _id -> doc
	attempts map[string]int            // _id -> times seen in bulk
	bulks    int
	reject   map[string]int // _id -> status (429 succeeds on the third try, others stay rejected)
	reqFail  int            // fail this many bulk requests with 503 first
	ops      []string
}

func (f *fakeOS) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	switch {
	case r.URL.Path == "/_bulk":
		f.bulks++
		if f.reqFail > 0 {
			f.reqFail--
			http.Error(w, "busy", 503)
			return
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		var items []string
		errs := false
		for i := 0; i+1 < len(lines); i += 2 {
			var meta map[string]map[string]string
			_ = json.Unmarshal([]byte(lines[i]), &meta)
			var op string
			var m map[string]string
			for op, m = range meta {
			}
			f.ops = append(f.ops, op)
			id := m["_id"]
			f.attempts[id]++
			if st, bad := f.reject[id]; bad {
				if st == 429 && f.attempts[id] >= 3 {
					delete(f.reject, id)
				} else {
					errs = true
					items = append(items, fmt.Sprintf(`{"%s":{"status":%d,"error":{"type":"mapper_parsing_exception","reason":"bad doc %s"}}}`, op, st, id))
					continue
				}
			}
			var d map[string]any
			_ = json.Unmarshal([]byte(lines[i+1]), &d)
			if _, dup := f.docs[id]; dup && op == "create" {
				errs = true
				items = append(items, `{"create":{"status":409,"error":{"type":"version_conflict_engine_exception","reason":"exists"}}}`)
				continue
			}
			f.docs[id] = d
			items = append(items, fmt.Sprintf(`{"%s":{"status":200}}`, op))
		}
		fmt.Fprintf(w, `{"errors":%v,"items":[%s]}`, errs, strings.Join(items, ","))
	case r.URL.Path == "/":
		w.Write([]byte(`{"version":{"number":"2.17.0"}}`))
	case r.Method == "PUT":
		w.Write([]byte(`{"acknowledged":true}`))
	default:
		http.NotFound(w, r)
	}
}

func newSink(t *testing.T, f *fakeOS, cfg map[string]any) migrate.Sink {
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	cfg["baseUrl"] = srv.URL
	s, err := New(context.Background(), migrate.Params{Config: cfg, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "", false }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newFake() *fakeOS { return &fakeOS{docs: map[string]map[string]any{}, attempts: map[string]int{}} }

func batch(ids ...string) migrate.Batch {
	var b migrate.Batch
	for _, id := range ids {
		b.Logs = append(b.Logs, migrate.LogRecord{ID: id, Time: time.Unix(1766707200, 5).UTC(), Body: "b" + id, Resource: map[string]string{"service.name": "svc", "host.name": "h"}})
	}
	return b
}

func TestWriteShapeAndIdempotentIDs(t *testing.T) {
	f := newFake()
	s := newSink(t, f, map[string]any{"namespace": "x"})
	if err := s.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	b := batch("1", "2")
	b.Spans = []migrate.Span{{ID: "s1", TraceID: "t", SpanID: "p", Name: "n", Start: time.Unix(10, 0), End: time.Unix(10, int64(250*time.Millisecond))}}
	if err := s.Write(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(context.Background(), batch("1")); err != nil { // replay overwrites by _id
		t.Fatal(err)
	}
	if len(f.docs) != 3 || f.docs["1"]["service"] != "svc" || f.docs["1"]["host"] != "h" || f.docs["s1"]["duration_ms"] != float64(250) || f.docs["1"]["@timestamp"] != "2025-12-26T00:00:00.000000005Z" {
		t.Fatalf("%+v", f.docs)
	}
	if f.ops[0] != "index" {
		t.Fatalf("plain indices use the idempotent index op: %v", f.ops)
	}
}

func TestPartialFailureRetriesOnlyRetryableAndReportsPermanent(t *testing.T) {
	f := newFake()
	f.reject = map[string]int{"2": 429, "3": 400}
	s := newSink(t, f, map[string]any{})
	err := s.Write(context.Background(), batch("1", "2", "3", "4"))
	if err == nil || !strings.Contains(err.Error(), "1 documents were not stored") || !strings.Contains(err.Error(), "bad doc 3") {
		t.Fatalf("permanent failure must be reported with its reason: %v", err)
	}
	if _, ok := f.docs["2"]; !ok {
		t.Fatal("the 429 document was not retried to success")
	}
	if f.attempts["1"] != 1 || f.attempts["4"] != 1 || f.attempts["3"] != 1 || f.attempts["2"] != 3 {
		t.Fatalf("only the 429 document may be resent: %v", f.attempts)
	}
}

func TestRequestLevelRetryAndGiveUp(t *testing.T) {
	f := newFake()
	f.reqFail = 2
	s := newSink(t, f, map[string]any{})
	if err := s.Write(context.Background(), batch("1")); err != nil || f.bulks != 3 {
		t.Fatalf("%v bulks %d", err, f.bulks)
	}
	f = newFake()
	f.reqFail = 100
	s = newSink(t, f, map[string]any{})
	if err := s.Write(context.Background(), batch("1")); err == nil || !strings.Contains(err.Error(), "giving up") || f.bulks != maxAttempts {
		t.Fatalf("%v bulks %d", err, f.bulks)
	}
}

func TestDataStreamUsesCreateAndTreatsConflictAsSuccess(t *testing.T) {
	f := newFake()
	s := newSink(t, f, map[string]any{"dataStream": true})
	if err := s.Write(context.Background(), batch("1")); err != nil {
		t.Fatal(err)
	}
	if err := s.Write(context.Background(), batch("1")); err != nil { // replay: 409 is fine
		t.Fatalf("replay into data stream failed: %v", err)
	}
	if f.ops[0] != "create" {
		t.Fatal(f.ops)
	}
}

func TestConfigValidation(t *testing.T) {
	for _, cfg := range []map[string]any{{"baseUrl": "file:///x"}, {"baseUrl": "http://x", "namespace": "Bad Name"}, {"baseUrl": "http://x", "indices": map[string]any{"nope": "a"}}} {
		if _, err := New(context.Background(), migrate.Params{Config: cfg, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "", false }}); err == nil {
			t.Errorf("%v accepted", cfg)
		}
	}
}
