package splunk_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/sources/splunk"
)

// fake Splunk built from the documented REST shapes: GET /services/data/indexes, POST /services/search/jobs/export.
func fake(t *testing.T, gotForm *map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			http.Error(w, `{"messages":[{"type":"WARN","text":"Unauthorized"}]}`, 401)
			return
		}
		switch r.URL.Path {
		case "/services/data/indexes":
			w.Write([]byte(`{"entry":[
 {"name":"main","content":{"totalEventCount":"3","minTime":"2026-12-26T00:00:00+0000","maxTime":"2026-12-26T00:10:00+0000","disabled":false}},
 {"name":"_internal","content":{"totalEventCount":"9"}},
 {"name":"old","content":{"totalEventCount":"1","disabled":true}}]}`))
		case "/services/search/jobs/export":
			_ = r.ParseForm()
			if gotForm != nil {
				*gotForm = map[string]string{}
				for k := range r.Form {
					(*gotForm)[k] = r.Form.Get(k)
				}
			}
			if strings.Contains(r.Form.Get("search"), "stats count") {
				w.Write([]byte(`{"preview":false,"offset":0,"result":{"count":"3"}}` + "\n"))
				return
			}
			if strings.Contains(r.Form.Get("search"), "FATALTEST") {
				w.Write([]byte(`{"messages":[{"type":"FATAL","text":"Error in 'search' command"}]}` + "\n"))
				return
			}
			w.Write([]byte(`{"preview":true,"offset":0,"result":{"_raw":"preview row"}}
{"preview":false,"offset":0,"result":{"_cd":"3:100","_time":"2026-12-26T00:00:01.250+00:00","_raw":"2026-12-26 00:00:01 ERROR payment failed trace_id=e19ff86107285cfbae05e9c635bef45a span_id=294ca940c9ec123e","host":"web-1","index":"main","source":"/var/log/app.log","sourcetype":"app","_indextime":"1766707201","user":"bob","punct":"--_::_","linecount":"1"}}
{"preview":false,"offset":1,"result":{"_cd":"3:101","_time":"2026-12-26T00:00:02.000+00:00","_raw":"{\"msg\":\"hello\"}","host":"web-2","index":"main","sourcetype":"json","log_level":"warning","traceId":"ABCDEF0123456789ABCDEF0123456789"}}
{"preview":false,"offset":2,"result":{"_time":"1766707203","_raw":"no level here","host":"web-2","index":"main","sourcetype":"app","source":"s"}}
`))
		default:
			http.NotFound(w, r)
		}
	}))
}

func newSrc(t *testing.T, url string, sel migrate.Selection, secrets map[string]string, cfg map[string]any) (migrate.Source, error) {
	if cfg == nil {
		cfg = map[string]any{}
	}
	cfg["baseUrl"] = url
	return splunk.New(context.Background(), migrate.Params{Config: cfg, HTTP: http.DefaultClient, Selection: sel,
		Secret: func(n string) (string, bool) { v, ok := secrets[n]; return v, ok }})
}

func TestDiscoverReadMapCount(t *testing.T) {
	var form map[string]string
	srv := fake(t, &form)
	defer srv.Close()
	src, err := newSrc(t, srv.URL, migrate.Selection{Filter: `status=500`}, map[string]string{"token": "tok123"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	st, err := src.Discover(context.Background())
	if err != nil || len(st) != 1 || st[0].Name != "main" || st[0].Est != 3 || st[0].Min.IsZero() || st[0].Max.Before(st[0].Min) {
		t.Fatalf("%+v %v (internal and disabled indexes must be skipped)", st, err)
	}
	w := migrate.Window{From: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)}
	var logs []migrate.LogRecord
	if err := src.Read(context.Background(), st[0], w, func(b migrate.Batch) error { logs = append(logs, b.Logs...); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(logs) != 3 {
		t.Fatalf("preview rows must be dropped, got %d", len(logs))
	}
	if form["search"] != `search index="main" status=500` || form["earliest_time"] != "1798243200.000" || form["latest_time"] != "1798246800.000" || form["output_mode"] != "json" {
		t.Fatalf("request: %v", form)
	}
	a := logs[0]
	if a.SeverityText != "ERROR" || a.SeverityNumber != 17 || a.TraceID != "e19ff86107285cfbae05e9c635bef45a" || a.SpanID != "294ca940c9ec123e" ||
		a.Resource["host.name"] != "web-1" || a.Resource["service.name"] != "app" || a.Attributes["log.file.path"] != "/var/log/app.log" ||
		a.Attributes["user"] != "bob" || a.Attributes["punct"] != "" || a.Time.Format(time.RFC3339Nano) != "2026-12-26T00:00:01.25Z" {
		t.Fatalf("mapping: %+v", a)
	}
	b := logs[1]
	if b.SeverityNumber != 13 || b.TraceID != "abcdef0123456789abcdef0123456789" || b.Attributes["log_level"] != "" {
		t.Fatalf("field level / traceId: %+v", b)
	}
	if logs[2].SeverityNumber != 0 || logs[2].Time.Unix() != 1766707203 {
		t.Fatalf("epoch time or unknown level: %+v", logs[2])
	}
	if logs[0].ID == logs[1].ID || logs[0].ID != migrate.ID("splunk", "main", "3:100") {
		t.Fatal("ids must derive from _cd")
	}
	if n, err := src.Count(context.Background(), st[0], w); err != nil || n != 3 {
		t.Fatalf("count %d %v", n, err)
	}
}

func TestAuthAndErrors(t *testing.T) {
	srv := fake(t, nil)
	defer srv.Close()
	bad, _ := newSrc(t, srv.URL, migrate.Selection{}, map[string]string{"token": "wrong"}, nil)
	if _, err := bad.Discover(context.Background()); err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("bad token: %v", err)
	}
	if _, err := newSrc(t, srv.URL, migrate.Selection{}, nil, nil); err == nil {
		t.Fatal("no credentials accepted")
	}
	if _, err := newSrc(t, srv.URL, migrate.Selection{Filter: `x=1 | delete`}, map[string]string{"token": "tok123"}, nil); err == nil {
		t.Fatal("pipe in filter accepted (SPL injection of commands)")
	}
	ok, _ := newSrc(t, srv.URL, migrate.Selection{Filter: "FATALTEST"}, map[string]string{"token": "tok123"}, nil)
	err := ok.Read(context.Background(), migrate.Stream{Name: "main"}, migrate.Window{From: time.Now().Add(-time.Hour), To: time.Now()}, func(migrate.Batch) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "Error in 'search'") {
		t.Fatalf("FATAL message not surfaced: %v", err)
	}
	hostile := migrate.Stream{Name: `main" | delete | search index="x`}
	if err := ok.Read(context.Background(), hostile, migrate.Window{From: time.Now().Add(-time.Hour), To: time.Now()}, func(migrate.Batch) error { return nil }); err == nil {
		t.Fatal("hostile index name reached the search")
	}
}

func TestBasicAuthAndServiceFieldOverride(t *testing.T) {
	var gotUser, gotPass string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, gotPass, _ = r.BasicAuth()
		json.NewEncoder(w).Encode(map[string]any{"entry": []any{}})
	}))
	defer srv.Close()
	src, err := newSrc(t, srv.URL, migrate.Selection{Options: map[string]any{"mapping": map[string]any{"serviceField": "app"}}},
		map[string]string{"password": "pw"}, map[string]any{"username": "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Discover(context.Background()); err != nil || gotUser != "admin" || gotPass != "pw" {
		t.Fatalf("%v %q %q", err, gotUser, gotPass)
	}
}
