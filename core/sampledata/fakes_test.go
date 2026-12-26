package sampledata

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeOS emulates the few OpenSearch endpoints the sink uses.
type fakeOS struct {
	mu      sync.Mutex
	indices map[string]*fakeIdx
	auth    string // expected Authorization header, "" for none
	deny    bool   // answer 403 to writes
}
type fakeIdx struct {
	meta bool
	docs int
}

func newFakeOS(t *testing.T) (*fakeOS, Conn) {
	f := &fakeOS{indices: map[string]*fakeIdx{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, Conn{BaseURL: srv.URL, HTTP: srv.Client()}
}

func (f *fakeOS) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.auth != "" && r.Header.Get("Authorization") != f.auth {
		http.Error(w, "unauthorized", 401)
		return
	}
	body, _ := io.ReadAll(r.Body)
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.URL.Path == "/_bulk":
		if f.deny {
			http.Error(w, "forbidden", 403)
			return
		}
		lines := strings.Split(strings.TrimSpace(string(body)), "\n")
		for i := 0; i < len(lines); i += 2 {
			var a struct {
				Index struct {
					Index string `json:"_index"`
				}
			}
			json.Unmarshal([]byte(lines[i]), &a)
			if ix := f.indices[a.Index.Index]; ix != nil {
				ix.docs++
			}
		}
		io.WriteString(w, `{"errors":false}`)
	case r.Method == "GET" && len(p) == 2 && p[1] == "_mapping":
		ix := f.indices[p[0]]
		if ix == nil {
			http.Error(w, `{"error":"index_not_found_exception"}`, 404)
			return
		}
		meta := `{}`
		if ix.meta {
			meta = `{"nebula-sample":{"x":1}}`
		}
		io.WriteString(w, `{"`+p[0]+`":{"mappings":{"_meta":`+meta+`}}}`)
	case r.Method == "GET" && len(p) == 2 && p[1] == "_count":
		ix := f.indices[p[0]]
		if ix == nil {
			http.Error(w, "nf", 404)
			return
		}
		io.WriteString(w, `{"count":`+itoa(ix.docs)+`}`)
	case r.Method == "PUT" && len(p) == 1:
		if f.deny {
			http.Error(w, "forbidden", 403)
			return
		}
		f.indices[p[0]] = &fakeIdx{meta: strings.Contains(string(body), `"_meta"`) && strings.Contains(string(body), "nebula-sample")}
		io.WriteString(w, `{"acknowledged":true}`)
	case r.Method == "DELETE" && len(p) == 1:
		delete(f.indices, p[0])
		io.WriteString(w, `{"acknowledged":true}`)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 400)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// fakeCH emulates ClickHouse over HTTP just enough for the sink.
type fakeCH struct {
	mu     sync.Mutex
	dbs    map[string]string            // database -> comment
	tables map[string]map[string]string // db -> table -> comment
	rows   map[string]int
	user   string
}

func newFakeCH(t *testing.T) (*fakeCH, Conn) {
	f := &fakeCH{dbs: map[string]string{}, tables: map[string]map[string]string{}, rows: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, Conn{BaseURL: srv.URL, HTTP: srv.Client()}
}

func (f *fakeCH) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	q := r.URL.Query()
	sql := string(body)
	if qq := q.Get("query"); qq != "" {
		sql = qq
	}
	bt := func(s string) []string { // names between backticks
		var out []string
		for i := strings.Index(s, "`"); i >= 0; i = strings.Index(s, "`") {
			j := strings.Index(s[i+1:], "`")
			out = append(out, s[i+1:i+1+j])
			s = s[i+j+2:]
		}
		return out
	}
	switch {
	case strings.HasPrefix(sql, "CREATE DATABASE"):
		n := bt(sql)[0]
		if _, ok := f.dbs[n]; !ok {
			f.dbs[n] = "nebula-sample:nebula.sample-data"
			f.tables[n] = map[string]string{}
		}
	case strings.HasPrefix(sql, "CREATE TABLE"):
		n := bt(sql)
		c := ""
		if i := strings.Index(sql, "COMMENT '"); i >= 0 {
			c = strings.Trim(sql[i+9:], "'")
		}
		f.tables[n[0]][n[1]] = c
	case strings.HasPrefix(sql, "TRUNCATE"):
		n := bt(sql)
		f.rows[n[0]+"."+n[1]] = 0
	case strings.HasPrefix(sql, "DROP TABLE"):
		n := bt(sql)
		delete(f.tables[n[0]], n[1])
		delete(f.rows, n[0]+"."+n[1])
	case strings.HasPrefix(sql, "DROP DATABASE"):
		n := bt(sql)[0]
		delete(f.dbs, n)
		delete(f.tables, n)
	case strings.HasPrefix(sql, "INSERT INTO"):
		n := bt(sql)
		f.rows[n[0]+"."+n[1]] += strings.Count(strings.TrimSpace(string(body)), "\n") + 1
	case strings.HasPrefix(sql, "SELECT comment FROM system.tables"):
		c, ok := f.tables[q.Get("param_db")][q.Get("param_t")]
		if _, dbok := f.tables[q.Get("param_db")]; !dbok || !ok {
			return
		}
		b, _ := json.Marshal(map[string]string{"comment": c})
		w.Write(b)
	case strings.HasPrefix(sql, "SELECT comment FROM system.databases"):
		c, ok := f.dbs[q.Get("param_db")]
		if ok {
			b, _ := json.Marshal(map[string]string{"comment": c})
			w.Write(b)
		}
	case strings.HasPrefix(sql, "SELECT count() FROM system.tables"):
		io.WriteString(w, itoa(len(f.tables[q.Get("param_db")]))+"\n")
	case strings.HasPrefix(sql, "SELECT count() FROM"):
		n := bt(sql)
		io.WriteString(w, itoa(f.rows[n[0]+"."+n[1]])+"\n")
	default:
		http.Error(w, "unexpected: "+sql, 400)
	}
}

// fakeProm emulates series lookup, remote write and delete_series.
type fakeProm struct {
	mu          sync.Mutex
	series      []map[string]string
	writes      int
	receiver    bool
	adminAPI    bool
	foreignJobs bool
}

func newFakeProm(t *testing.T) (*fakeProm, Conn) {
	f := &fakeProm{receiver: true, adminAPI: true}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, Conn{BaseURL: srv.URL, HTTP: srv.Client()}
}

func (f *fakeProm) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.URL.Path {
	case "/api/v1/series":
		out := append([]map[string]string{}, f.series...)
		if f.foreignJobs {
			out = append(out, map[string]string{"__name__": "x", "job": "nebula-sample"})
		}
		b, _ := json.Marshal(map[string]any{"status": "success", "data": out})
		w.Write(b)
	case "/api/v1/query":
		io.WriteString(w, `{"status":"success","data":{"result":[]}}`)
	case "/api/v1/write":
		if !f.receiver {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if len(body) > 1 {
			f.writes++
			f.series = append(f.series, map[string]string{"__name__": "sample_up", "job": "nebula-sample", "nebula_sample": "true"})
		}
		w.WriteHeader(204)
	case "/api/v1/admin/tsdb/delete_series":
		if !f.adminAPI {
			http.NotFound(w, r)
			return
		}
		f.series = nil
		w.WriteHeader(204)
	default:
		http.Error(w, "unexpected "+r.URL.Path, 400)
	}
}

var _ = testing.Short
