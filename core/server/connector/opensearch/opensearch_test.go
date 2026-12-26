package opensearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/internal/cx"
	"nebula.dev/nebula/core/server/connector/netguard"
)

// Fixtures copied from real OpenSearch 2.x responses.
const rootFixture = `{"name":"node-1","cluster_name":"opensearch","cluster_uuid":"abc","version":{"distribution":"opensearch","number":"2.11.1","build_type":"tar","lucene_version":"9.7.0"},"tagline":"The OpenSearch Project: https://opensearch.org/"}`

const searchFixture = `{"took":3,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},
"hits":{"total":{"value":3,"relation":"eq"},"max_score":null,"hits":[
{"_index":"logs-2025.01.01","_id":"a1","_score":null,"_source":{"@timestamp":"2025-01-01T00:00:01.000Z","level":"error","http":{"status":500,"method":"GET"},"tags":["a","b"]},"sort":[1735689601000]},
{"_index":"logs-2025.01.01","_id":"a2","_score":null,"_source":{"@timestamp":"2025-01-01T00:00:02.000Z","level":"info","http":{"status":200}},"sort":[1735689602000]},
{"_index":"logs-2025.01.01","_id":"a3","_score":null,"_source":{"@timestamp":"2025-01-01T00:00:03.000Z","level":"info","http":{"status":201}},"sort":[1735689603000]}]}}`

const aggFixture = `{"took":5,"timed_out":false,"_shards":{"total":2,"successful":2,"skipped":0,"failed":0},
"hits":{"total":{"value":10000,"relation":"gte"},"max_score":null,"hits":[]},
"aggregations":{"by_level":{"doc_count_error_upper_bound":0,"sum_other_doc_count":0,"buckets":[
 {"key":"error","doc_count":4,"avg_status":{"value":500.0},"per_hour":{"buckets":[
    {"key_as_string":"2025-01-01T00:00:00.000Z","key":1735689600000,"doc_count":3,"p":{"values":{"50.0":10.5,"99.0":40.0}}},
    {"key_as_string":"2025-01-01T01:00:00.000Z","key":1735693200000,"doc_count":1,"p":{"values":{"50.0":null,"99.0":null}}}]}},
 {"key":"info","doc_count":9996,"avg_status":{"value":null},"per_hour":{"buckets":[]}}]},
 "total_bytes":{"value":1234.0},
 "st":{"count":3,"min":1.0,"max":5.0,"avg":3.0,"sum":9.0}}}`

const sqlFixture = `{"schema":[{"name":"level","type":"keyword"},{"name":"count()","alias":"c","type":"integer"},{"name":"ts","type":"timestamp"}],"datarows":[["error",4,"2025-01-01 00:00:01.123"],["info",9,"2025-01-01 00:00:02"]],"total":2,"size":2,"status":200}`

const mappingFixture = `{"logs-2025.01.01":{"mappings":{"properties":{"@timestamp":{"type":"date"},"http":{"properties":{"status":{"type":"integer"}}},"message":{"type":"text","fields":{"keyword":{"type":"keyword","ignore_above":256}}}}}},
"logs-2025.01.02":{"mappings":{"properties":{"level":{"type":"keyword"}}}}}`

const catFixture = `[{"index":"logs-b","health":"yellow","status":"open","pri":"1","rep":"1","docs.count":"42","store.size":"5120"},{"index":".kibana","health":"green","status":"open","pri":"1","rep":"0","docs.count":null,"store.size":null},{"index":"logs-a","health":"green","status":"open","pri":"5","rep":"1","docs.count":"7","store.size":"100"}]`

type recorded struct {
	Method, Path, RawQuery string
	Header                 http.Header
	Body                   map[string]any
}

type fake struct {
	mu   sync.Mutex
	reqs []recorded
	h    func(w http.ResponseWriter, r *http.Request, body map[string]any)
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	f.reqs = append(f.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), body})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	f.h(w, r, body)
}

func (f *fake) last() recorded { f.mu.Lock(); defer f.mu.Unlock(); return f.reqs[len(f.reqs)-1] }

func setup(t *testing.T, cfg map[string]any, sec map[string]string, h func(http.ResponseWriter, *http.Request, map[string]any)) (*Connector, connector.Instance, *fake) {
	t.Helper()
	f := &fake{h: h}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cfg["baseUrl"] = srv.URL
	raw, _ := json.Marshal(cfg)
	return New(Options{AllowLoopback: true}), connector.Instance{ID: "x", Config: raw, Secrets: sec}, f
}

func static(s string) func(http.ResponseWriter, *http.Request, map[string]any) {
	return func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { _, _ = w.Write([]byte(s)) }
}

func q(s string) connector.Request { return connector.Request{Query: json.RawMessage(s)} }

func TestDSLHitsFrame(t *testing.T) {
	c, in, f := setup(t, map[string]any{}, nil, static(searchFixture))
	frames, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"logs-*","body":{"query":{"match_all":{}},"size":99999},"limit":50}`))
	if err != nil {
		t.Fatal(err)
	}
	fr := frames[0]
	names := []string{}
	for _, fl := range fr.Fields {
		names = append(names, fl.Name+":"+string(fl.Type))
	}
	want := "_id:string _index:string @timestamp:time http.method:string http.status:number level:string tags:json"
	if strings.Join(names, " ") != want {
		t.Fatalf("fields\n got %v\nwant %s", names, want)
	}
	if fr.Values[4][0] != 500.0 || fr.Values[3][1] != nil || len(fr.Values[0]) != 3 {
		t.Fatalf("values %+v", fr.Values)
	}
	if fr.Meta.Truncated {
		t.Fatal("3 of 3 is not truncated")
	}
	r := f.last()
	if r.Path != "/logs-*/_search" || r.Body["size"] != 50.0 {
		t.Fatalf("size must come from limit, not body: %+v", r)
	}
	if _, err := json.Marshal(frames); err != nil {
		t.Fatal(err)
	}
}

func TestDSLTruncationFlag(t *testing.T) {
	c, in, _ := setup(t, map[string]any{}, nil, static(strings.Replace(searchFixture, `"value":3`, `"value":500`, 1)))
	fr, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"logs","limit":3}`))
	if err != nil || !fr[0].Meta.Truncated || len(fr[0].Meta.Warnings) == 0 {
		t.Fatalf("%v %+v", err, fr[0].Meta)
	}
	// request MaxRows lowers the limit
	req := q(`{"type":"dsl","index":"logs","limit":3}`)
	req.MaxRows = 2
	fr, err = c.Query(context.Background(), in, req)
	if err != nil || len(fr[0].Values[0]) != 2 || !fr[0].Meta.Truncated || fr[0].Meta.RowLimit != 2 {
		t.Fatalf("%v rows=%d %+v", err, len(fr[0].Values[0]), fr[0].Meta)
	}
}

// pagedHandler serves total docs, honouring size and search_after (sort value = doc number).
func pagedHandler(total int) func(http.ResponseWriter, *http.Request, map[string]any) {
	return func(w http.ResponseWriter, r *http.Request, b map[string]any) {
		start := 0
		if sa, ok := b["search_after"].([]any); ok {
			start = int(sa[0].(float64)) + 1
		}
		size := int(b["size"].(float64))
		var hs []string
		for i := start; i < start+size && i < total; i++ {
			hs = append(hs, fmt.Sprintf(`{"_index":"i","_id":"%d","_source":{"n":%d},"sort":[%d]}`, i, i, i))
		}
		fmt.Fprintf(w, `{"timed_out":false,"_shards":{"total":1,"failed":0},"hits":{"total":{"value":%d,"relation":"eq"},"hits":[%s]}}`, total, strings.Join(hs, ","))
	}
}

func TestSearchAfterPagination(t *testing.T) {
	c, in, f := setup(t, map[string]any{"pageSize": 10}, nil, pagedHandler(35))
	fr, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i","body":{"sort":[{"n":"asc"}]},"limit":25}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(fr[0].Values[0]) != 25 || !fr[0].Meta.Truncated {
		t.Fatalf("rows=%d meta=%+v", len(fr[0].Values[0]), fr[0].Meta)
	}
	if len(f.reqs) != 3 || f.reqs[2].Body["size"] != 5.0 || f.reqs[1].Body["search_after"].([]any)[0] != 9.0 {
		t.Fatalf("requests: %d %+v", len(f.reqs), f.reqs[len(f.reqs)-1].Body)
	}
	// all docs, last page short, not truncated
	fr, err = c.Query(context.Background(), in, q(`{"type":"dsl","index":"i","limit":100}`))
	if err != nil || len(fr[0].Values[0]) != 35 || fr[0].Meta.Truncated {
		t.Fatalf("%v rows=%d %+v", err, len(fr[0].Values[0]), fr[0].Meta)
	}
	if got := f.last().Body["sort"]; got == nil {
		t.Fatal("default _doc sort must be added for search_after")
	}
	// body.from conflicts
	_, err = c.Query(context.Background(), in, q(`{"type":"dsl","index":"i","body":{"from":5},"limit":100}`))
	if !errors.Is(err, cx.ErrBadRequest) {
		t.Fatalf("%v", err)
	}
}

func TestSearchAfterNeedsSortValues(t *testing.T) {
	h := func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		fmt.Fprint(w, `{"hits":{"total":{"value":99},"hits":[{"_id":"1","_index":"i","_source":{}},{"_id":"2","_index":"i","_source":{}}]}}`)
	}
	c, in, _ := setup(t, map[string]any{"pageSize": 10}, nil, h)
	_, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i","limit":20,"pagination":"searchAfter"}`))
	_ = err // 2 < size(10) stops early: no error expected
	h2 := func(w http.ResponseWriter, _ *http.Request, b map[string]any) {
		var hs []string
		for i := 0; i < int(b["size"].(float64)); i++ {
			hs = append(hs, `{"_id":"1","_index":"i","_source":{}}`)
		}
		fmt.Fprintf(w, `{"hits":{"total":{"value":99},"hits":[%s]}}`, strings.Join(hs, ","))
	}
	c, in, _ = setup(t, map[string]any{"pageSize": 10}, nil, h2)
	if _, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i","limit":20,"pagination":"searchAfter"}`)); !errors.Is(err, cx.ErrBadRequest) {
		t.Fatalf("%v", err)
	}
}

func TestScrollPagination(t *testing.T) {
	calls := 0
	h := func(w http.ResponseWriter, r *http.Request, b map[string]any) {
		switch {
		case r.URL.Path == "/idx/_search":
			fmt.Fprint(w, `{"_scroll_id":"S1","hits":{"total":{"value":5,"relation":"eq"},"hits":[{"_id":"1","_index":"idx","_source":{"n":1}},{"_id":"2","_index":"idx","_source":{"n":2}}]}}`)
		case r.URL.Path == "/_search/scroll" && r.Method == "POST":
			calls++
			if b["scroll_id"] != "S1" && b["scroll_id"] != "S2" {
				t.Errorf("scroll id %v", b["scroll_id"])
			}
			if calls == 1 {
				fmt.Fprint(w, `{"_scroll_id":"S2","hits":{"total":{"value":5},"hits":[{"_id":"3","_index":"idx","_source":{"n":3}},{"_id":"4","_index":"idx","_source":{"n":4}}]}}`)
			} else {
				fmt.Fprint(w, `{"_scroll_id":"S2","hits":{"total":{"value":5},"hits":[{"_id":"5","_index":"idx","_source":{"n":5}}]}}`)
			}
		case r.URL.Path == "/_search/scroll" && r.Method == "DELETE":
			fmt.Fprint(w, `{"succeeded":true,"num_freed":1}`)
		default:
			http.NotFound(w, r)
		}
	}
	c, in, f := setup(t, map[string]any{"pageSize": 10}, nil, h)
	fr, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"idx","limit":4,"pagination":"scroll"}`))
	if err != nil || len(fr[0].Values[0]) != 4 || !fr[0].Meta.Truncated {
		t.Fatalf("%v %+v", err, fr)
	}
	lr := f.last()
	if lr.Method != "DELETE" || lr.Body["scroll_id"].([]any)[0] != "S2" {
		t.Fatalf("scroll context must be cleared with the latest id: %+v", lr)
	}
}

func TestAggregationsFlattened(t *testing.T) {
	c, in, f := setup(t, map[string]any{}, nil, static(aggFixture))
	fr, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"logs","body":{"size":5,"aggs":{"by_level":{"terms":{"field":"level"}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(fr) != 1 || fr[0].Name != "aggregations" {
		t.Fatalf("with aggs and no explicit limit only the aggregation frame is returned: %d", len(fr))
	}
	if f.last().Body["size"] != 0.0 {
		t.Fatalf("size must be 0: %v", f.last().Body["size"])
	}
	a := fr[0]
	var cols []string
	for _, fl := range a.Fields {
		cols = append(cols, fl.Name+":"+string(fl.Type))
	}
	wantCols := "by_level:string by_level_doc_count:number per_hour:time per_hour_doc_count:number st.avg:number st.count:number st.max:number st.min:number st.sum:number total_bytes:number avg_status:number p.50.0:number p.99.0:number"
	if strings.Join(cols, " ") != wantCols {
		t.Fatalf("cols\n got %s\nwant %s", strings.Join(cols, " "), wantCols)
	}
	// rows: error/00:00, error/01:00, info (empty sub-aggregation keeps its parent row)
	if len(a.Values[0]) != 3 || a.Values[0][2] != "info" || a.Values[2][2] != nil || a.Values[1][2] != 9996.0 {
		t.Fatalf("rows=%d %+v", len(a.Values[0]), a.Values)
	}
	if a.Values[0][0] != "error" || a.Values[2][1] != "2025-01-01T01:00:00.000Z" || a.Values[3][0] != 3.0 || a.Values[10][0] != 500.0 || a.Values[11][0] != 10.5 || a.Values[11][1] != nil || a.Values[9][0] != 1234.0 {
		t.Fatalf("values %+v", a.Values)
	}
	if _, err := json.Marshal(fr); err != nil {
		t.Fatal(err)
	}
}

func TestAggregationsRowCapAndHitsWithLimit(t *testing.T) {
	buckets := make([]string, 50)
	for i := range buckets {
		buckets[i] = fmt.Sprintf(`{"key":"k%d","doc_count":%d}`, i, i)
	}
	body := `{"hits":{"total":{"value":1},"hits":[{"_id":"1","_index":"i","_source":{"a":1}}]},"aggregations":{"t":{"buckets":[` + strings.Join(buckets, ",") + `]}}}`
	c, in, _ := setup(t, map[string]any{}, nil, static(body))
	req := q(`{"type":"dsl","index":"i","body":{"aggs":{"t":{"terms":{"field":"k"}}}},"limit":5}`)
	req.MaxRows = 10
	fr, err := c.Query(context.Background(), in, req)
	if err != nil || len(fr) != 2 || fr[0].Name != "hits" {
		t.Fatalf("%v %d", err, len(fr))
	}
	if len(fr[1].Values[0]) != 10 || !fr[1].Meta.Truncated {
		t.Fatalf("agg rows=%d meta=%+v", len(fr[1].Values[0]), fr[1].Meta)
	}
}

func TestPartialShardWarnings(t *testing.T) {
	c, in, _ := setup(t, map[string]any{}, nil, static(`{"timed_out":true,"_shards":{"total":5,"failed":2},"hits":{"total":{"value":0},"hits":[]}}`))
	fr, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i"}`))
	if err != nil || len(fr[0].Meta.Warnings) != 2 {
		t.Fatalf("%v %+v", err, fr[0].Meta)
	}
}

func TestSQLAndPPL(t *testing.T) {
	c, in, f := setup(t, map[string]any{}, nil, static(sqlFixture))
	fr, err := c.Query(context.Background(), in, q(`{"type":"sql","query":"SELECT level, count(*) c, ts FROM logs GROUP BY level"}`))
	if err != nil {
		t.Fatal(err)
	}
	r := f.last()
	if r.Path != "/_plugins/_sql" || r.Body["query"] == nil || r.Body["fetch_size"] != 100.0 {
		t.Fatalf("%+v", r)
	}
	fl := fr[0].Fields
	if fl[1].Name != "c" || fl[1].Type != connector.TypeNumber || fl[2].Type != connector.TypeTime || fl[0].Type != connector.TypeString {
		t.Fatalf("%+v", fl)
	}
	if fr[0].Values[2][0] != "2025-01-01T00:00:01.123Z" || fr[0].Values[2][1] != "2025-01-01T00:00:02Z" {
		t.Fatalf("time normalisation: %v", fr[0].Values[2])
	}
	if _, err = c.Query(context.Background(), in, q(`{"type":"ppl","query":"source=logs | stats count() by level"}`)); err != nil || f.last().Path != "/_plugins/_ppl" {
		t.Fatalf("%v %s", err, f.last().Path)
	}
	// Elasticsearch dialect
	esBody := `{"columns":[{"name":"level","type":"keyword"},{"name":"n","type":"long"}],"rows":[["error",4]]}`
	c, in, f = setup(t, map[string]any{"flavor": "elasticsearch"}, nil, static(esBody))
	fr, err = c.Query(context.Background(), in, q(`{"type":"sql","query":"SELECT 1"}`))
	if err != nil || f.last().Path != "/_sql" || f.last().RawQuery != "format=json" || fr[0].Values[1][0] != 4.0 {
		t.Fatalf("%v %+v", err, f.last())
	}
	if _, err = c.Query(context.Background(), in, q(`{"type":"ppl","query":"source=x"}`)); !errors.Is(err, cx.ErrUnsupported) {
		t.Fatalf("%v", err)
	}
}

func TestSQLCursorPagination(t *testing.T) {
	page := 0
	h := func(w http.ResponseWriter, r *http.Request, b map[string]any) {
		if r.URL.Path == "/_plugins/_sql/close" {
			fmt.Fprint(w, `{"succeeded":true}`)
			return
		}
		page++
		if b["cursor"] == nil {
			fmt.Fprint(w, `{"schema":[{"name":"n","type":"long"}],"datarows":[[1],[2]],"cursor":"c1"}`)
		} else {
			fmt.Fprintf(w, `{"datarows":[[%d],[%d]],"cursor":"c%d"}`, page*10, page*10+1, page)
		}
	}
	c, in, f := setup(t, map[string]any{"pageSize": 10}, nil, h)
	fr, err := c.Query(context.Background(), in, q(`{"type":"sql","query":"select n from t","limit":5}`))
	if err != nil || len(fr[0].Values[0]) != 5 || !fr[0].Meta.Truncated {
		t.Fatalf("%v %+v", err, fr)
	}
	if lr := f.last(); lr.Path != "/_plugins/_sql/close" || lr.Body["cursor"] == nil {
		t.Fatalf("cursor must be closed: %+v", lr)
	}
}

func TestSQLErrorShape(t *testing.T) {
	h := func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"reason":"Invalid SQL query","details":"Failed to parse query: line 1:7 no viable alternative","type":"SqlParseException"},"status":400}`)
	}
	c, in, _ := setup(t, map[string]any{}, nil, h)
	_, err := c.Query(context.Background(), in, q(`{"type":"sql","query":"selec"}`))
	if !errors.Is(err, cx.ErrBadRequest) || !strings.Contains(err.Error(), "no viable alternative") {
		t.Fatalf("%v", err)
	}
}

func TestIndicesAndMapping(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		if strings.HasPrefix(r.URL.Path, "/_cat/indices/") {
			_, _ = w.Write([]byte(catFixture))
		} else {
			_, _ = w.Write([]byte(mappingFixture))
		}
	}
	c, in, f := setup(t, map[string]any{}, nil, h)
	fr, err := c.Query(context.Background(), in, q(`{"type":"indices","pattern":"logs-*"}`))
	if err != nil {
		t.Fatal(err)
	}
	if f.last().Path != "/_cat/indices/logs-*" || !strings.Contains(f.last().RawQuery, "format=json") {
		t.Fatalf("%+v", f.last())
	}
	v := fr[0].Values
	if v[0][0] != ".kibana" || v[0][2] != "logs-b" || v[5][0] != nil || v[5][1] != 7.0 || v[6][2] != 5120.0 {
		t.Fatalf("%+v", v)
	}
	fr, err = c.Query(context.Background(), in, q(`{"type":"mapping","index":"logs-*"}`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range fr[0].Values[0] {
		got = append(got, fmt.Sprintf("%s/%s=%s", fr[0].Values[0][i], fr[0].Values[1][i], fr[0].Values[2][i]))
	}
	want := "logs-2025.01.01/@timestamp=date logs-2025.01.01/http=object logs-2025.01.01/http.status=integer logs-2025.01.01/message=text logs-2025.01.01/message.keyword=keyword logs-2025.01.02/level=keyword"
	if strings.Join(got, " ") != want {
		t.Fatalf("\n got %s\nwant %s", strings.Join(got, " "), want)
	}
	req := q(`{"type":"mapping","index":"logs-*"}`)
	req.MaxRows = 2
	if fr, _ = c.Query(context.Background(), in, req); len(fr[0].Values[0]) != 2 || !fr[0].Meta.Truncated {
		t.Fatalf("mapping cap: %+v", fr[0].Meta)
	}
}

func TestQueryValidation(t *testing.T) {
	c, in, _ := setup(t, map[string]any{}, nil, static(searchFixture))
	for _, bad := range []string{
		`{}`, `{"type":"dsl"}`, `{"type":"dsl","index":"a/../_cluster"}`, `{"type":"dsl","index":"a b"}`, `{"type":"dsl","index":"a?pretty"}`,
		`{"type":"sql"}`, `{"type":"mapping"}`, `{"type":"dsl","index":"a","limit":-1}`, `{"type":"dsl","index":"a","limit":1000000}`,
		`{"type":"dsl","index":"a","pagination":"cursor"}`, `{"type":"dsl","index":"a","body":[]}`, `{"type":"indices","pattern":"../_all"}`,
		`{"type":"dsl","index":"a","extra":1}`,
	} {
		if _, err := c.Query(context.Background(), in, q(bad)); !errors.Is(err, cx.ErrBadRequest) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestConfigValidation(t *testing.T) {
	c := New(Options{AllowLoopback: true})
	for name, tc := range map[string]struct {
		cfg string
		sec map[string]string
	}{
		"missing url":       {`{}`, nil},
		"unknown":           {`{"baseUrl":"http://x","nope":1}`, nil},
		"basic no user":     {`{"baseUrl":"http://x","authType":"basic"}`, nil},
		"basic no password": {`{"baseUrl":"http://x","authType":"basic","username":"u"}`, nil},
		"apikey no secret":  {`{"baseUrl":"http://x","authType":"apiKey"}`, nil},
		"sigv4 no region":   {`{"baseUrl":"http://x","authType":"sigv4"}`, map[string]string{"awsAccessKeyId": "a", "awsSecretAccessKey": "b"}},
		"sigv4 no keys":     {`{"baseUrl":"http://x","authType":"sigv4","region":"us-east-1"}`, nil},
		"bad flavor":        {`{"baseUrl":"http://x","flavor":"solr"}`, nil},
		"page too big":      {`{"baseUrl":"http://x","pageSize":99999}`, nil},
		"unknown secret":    {`{"baseUrl":"http://x"}`, map[string]string{"zzz": "1"}},
	} {
		err := c.Test(context.Background(), connector.Instance{Config: json.RawMessage(tc.cfg), Secrets: tc.sec})
		if !errors.Is(err, cx.ErrBadRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAuthModes(t *testing.T) {
	var hdr http.Header
	h := func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		hdr = r.Header.Clone()
		_, _ = w.Write([]byte(rootFixture))
	}
	c, in, _ := setup(t, map[string]any{"authType": "basic", "username": "admin"}, map[string]string{"password": "pw"}, h)
	if err := c.Test(context.Background(), in); err != nil || hdr.Get("Authorization") != "Basic YWRtaW46cHc=" {
		t.Fatalf("%v %q", err, hdr.Get("Authorization"))
	}
	c, in, _ = setup(t, map[string]any{"authType": "apiKey"}, map[string]string{"apiKey": "VnVhQ2ZHY0JD"}, h)
	if err := c.Test(context.Background(), in); err != nil || hdr.Get("Authorization") != "ApiKey VnVhQ2ZHY0JD" {
		t.Fatalf("%v %q", err, hdr.Get("Authorization"))
	}
	c, in, _ = setup(t, map[string]any{"authType": "sigv4", "region": "eu-west-1", "service": "aoss"}, map[string]string{"awsAccessKeyId": "AKIDEXAMPLE", "awsSecretAccessKey": "secret", "awsSessionToken": "tok"}, h)
	if err := c.Test(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	a := hdr.Get("Authorization")
	if !strings.HasPrefix(a, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") || !strings.Contains(a, "/eu-west-1/aoss/aws4_request") ||
		!strings.Contains(a, "SignedHeaders=host;x-amz-content-sha256;x-amz-date;x-amz-security-token") || hdr.Get("X-Amz-Security-Token") != "tok" {
		t.Fatalf("%q %v", a, hdr)
	}
}

// AWS Signature V4 test suite, case "get-vanilla".
func TestSigV4KnownVector(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://example.amazonaws.com/", nil)
	signV4(req, nil, "service", "us-east-1", awsCreds{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}, time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}

func TestSigV4QueryAndPathEncoding(t *testing.T) {
	// AWS suite "get-vanilla-query-order-key-case": params sorted by key then value.
	req, _ := http.NewRequest("GET", "https://example.amazonaws.com/?Param2=value2&Param1=value1", nil)
	signV4(req, nil, "service", "us-east-1", awsCreds{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}, time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	if !strings.HasSuffix(req.Header.Get("Authorization"), "Signature=b97d918cfa904a5beff61c982a1b6f458b799221646efd99d3219ec94cdf2500") {
		t.Fatalf("%s", req.Header.Get("Authorization"))
	}
	if awsEscape("logs-*,a:b") != "logs-%2A%2Ca%3Ab" {
		t.Fatal(awsEscape("logs-*,a:b"))
	}
}

func TestErrorMapping(t *testing.T) {
	code := func(c int, body string, hdr ...string) func(http.ResponseWriter, *http.Request, map[string]any) {
		return func(w http.ResponseWriter, _ *http.Request, _ map[string]any) {
			for i := 0; i+1 < len(hdr); i += 2 {
				w.Header().Set(hdr[i], hdr[i+1])
			}
			w.WriteHeader(c)
			_, _ = w.Write([]byte(body))
		}
	}
	cases := []struct {
		name string
		h    func(http.ResponseWriter, *http.Request, map[string]any)
		want error
		sub  string
	}{
		{"401", code(401, `{"error":{"root_cause":[{"type":"security_exception","reason":"missing authentication credentials"}],"type":"security_exception","reason":"missing authentication credentials"},"status":401}`), cx.ErrUnauthorized, "missing authentication"},
		{"401 plain", code(401, "Unauthorized"), cx.ErrUnauthorized, ""},
		{"403", code(403, `{"error":{"type":"security_exception","reason":"no permissions for [indices:data/read/search]"},"status":403}`), cx.ErrForbidden, "no permissions"},
		{"404", code(404, `{"error":{"type":"index_not_found_exception","reason":"no such index [zzz]"},"status":404}`), cx.ErrNotFound, "no such index"},
		{"429", code(429, `{"error":{"type":"es_rejected_execution_exception","reason":"rejected execution of search"},"status":429}`, "Retry-After", "3"), cx.ErrRateLimited, "rejected"},
		{"400 parse", code(400, `{"error":{"type":"parsing_exception","reason":"unknown query [bogus]"},"status":400}`), cx.ErrBadRequest, "unknown query"},
		{"string error", code(400, `{"error":"Incorrect HTTP method for uri [/] and method [DELETE]","status":405}`), cx.ErrBadRequest, "Incorrect HTTP"},
		{"503", code(503, `{"error":{"type":"search_phase_execution_exception","reason":"all shards failed"},"status":503}`), cx.ErrUpstream, "all shards failed"},
		{"504", code(504, ""), cx.ErrTimeout, ""},
		{"truncated JSON", code(200, `{"took":3,"hits":{"total":{"value":3},"hits":[{"_id":"1","_so`), cx.ErrTruncated, ""},
		{"html login page", code(200, `<html>sign in</html>`), cx.ErrUpstream, "not valid JSON"},
	}
	for _, tc := range cases {
		c, in, _ := setup(t, map[string]any{}, nil, tc.h)
		_, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i"}`))
		if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.sub) {
			t.Errorf("%s: got %v", tc.name, err)
		}
		if tc.name == "401" && c.Test(context.Background(), in) == nil {
			t.Error("Test must fail on 401")
		}
	}
	c, in, _ := setup(t, map[string]any{}, nil, code(429, "", "Retry-After", "3"))
	_, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i"}`))
	var ce *cx.Error
	if !errors.As(err, &ce) || ce.RetryAfter != 3*time.Second {
		t.Fatalf("%v", err)
	}
}

func TestTruncatedStreamAndTimeoutAndSize(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		w.Header().Set("Content-Length", "900")
		_, _ = w.Write([]byte(`{"took":1,"hi`))
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}
	c, in, _ := setup(t, map[string]any{}, nil, h)
	if _, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i"}`)); !errors.Is(err, cx.ErrTruncated) {
		t.Fatalf("stream: %v", err)
	}
	block := make(chan struct{})
	defer close(block)
	c, in, _ = setup(t, map[string]any{}, nil, func(w http.ResponseWriter, r *http.Request, _ map[string]any) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := c.Query(ctx, in, q(`{"type":"dsl","index":"i"}`)); !errors.Is(err, cx.ErrTimeout) {
		t.Fatalf("timeout: %v", err)
	}
	c, in, _ = setup(t, map[string]any{"maxResponseBytes": 1024}, nil, static(`{"x":"`+strings.Repeat("a", 5000)+`"}`))
	if _, err := c.Query(context.Background(), in, q(`{"type":"dsl","index":"i"}`)); !errors.Is(err, cx.ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
}

func TestSSRF(t *testing.T) {
	srv := httptest.NewServer(&fake{h: static(rootFixture)})
	defer srv.Close()
	in := connector.Instance{Config: json.RawMessage(`{"baseUrl":"` + srv.URL + `"}`)}
	prod := New(Options{})
	if err := prod.Test(context.Background(), in); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("loopback blocked by default: %v", err)
	}
	// A datasource listing the range does not open it: only the operator can.
	in.Config = json.RawMessage(`{"baseUrl":"` + srv.URL + `","allowedAddressRanges":["127.0.0.1"]}`)
	if err := prod.Test(context.Background(), in); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("a datasource must not open loopback for itself: %v", err)
	}
	old := netguard.Platform()
	t.Cleanup(func() { netguard.SetPlatform(old) })
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
	if err := prod.Test(context.Background(), in); err != nil {
		t.Fatalf("operator allowance: %v", err)
	}
	// ... and the datasource list narrows what the operator opened
	in.Config = json.RawMessage(`{"baseUrl":"` + srv.URL + `","allowedAddressRanges":["203.0.113.0/24"]}`)
	if err := prod.Test(context.Background(), in); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("narrowing: %v", err)
	}
	// TLS verification cannot be turned off by the datasource
	in.Config = json.RawMessage(`{"baseUrl":"` + srv.URL + `","tlsInsecureSkipVerify":true}`)
	if err := prod.Test(context.Background(), in); err == nil || !strings.Contains(err.Error(), "allow_insecure_tls") {
		t.Fatalf("insecure TLS: %v", err)
	}
	meta := connector.Instance{Config: json.RawMessage(`{"baseUrl":"http://169.254.169.254","allowedAddressRanges":["169.254.0.0/16"],"timeoutSeconds":2}`)}
	if err := New(Options{AllowLoopback: true}).Test(context.Background(), meta); !errors.Is(err, cx.ErrBlocked) {
		t.Fatalf("metadata: %v", err)
	}
}

func TestTestEndpointRejectsNonSearchServer(t *testing.T) {
	c, in, _ := setup(t, map[string]any{}, nil, static(`{"hello":"world"}`))
	if err := c.Test(context.Background(), in); !errors.Is(err, cx.ErrUpstream) {
		t.Fatalf("%v", err)
	}
	c, in, _ = setup(t, map[string]any{}, nil, static(rootFixture))
	if err := c.Test(context.Background(), in); err != nil {
		t.Fatal(err)
	}
}

func TestNoSecretLeak(t *testing.T) {
	c, in, _ := setup(t, map[string]any{"authType": "apiKey"}, map[string]string{"apiKey": "TOPSECRETKEY"},
		func(w http.ResponseWriter, _ *http.Request, _ map[string]any) { w.WriteHeader(401) })
	err := c.Test(context.Background(), in)
	if err == nil || strings.Contains(err.Error(), "TOPSECRETKEY") {
		t.Fatalf("%v", err)
	}
}

func TestRegistered(t *testing.T) {
	got, ok := connector.Default.Get("opensearch")
	if !ok {
		t.Fatal("not registered")
	}
	for _, raw := range []json.RawMessage{got.ConfigSchema(), got.SecretsSchema(), got.QuerySchema()} {
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil || m["additionalProperties"] != false {
			t.Fatal("schema must be strict")
		}
	}
	c := New(Options{})
	if err := c.cfgS.Validate("c", []byte(`{"baseUrl":"https://x"}`)); err != nil {
		t.Fatal(err)
	}
	if err := c.qryS.Validate("q", []byte(`{"type":"dsl","index":"a"}`)); err != nil {
		t.Fatal(err)
	}
}
