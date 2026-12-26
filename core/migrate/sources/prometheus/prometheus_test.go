package prometheus_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	"nebula.dev/nebula/core/migrate/sources/prometheus"
)

type fakeProm struct {
	mu     sync.Mutex
	ranges []url.Values
}

func (f *fakeProm) handler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer t" {
		http.Error(w, `{"status":"error","errorType":"unauthorized","error":"no"}`, 401)
		return
	}
	_ = r.ParseForm()
	ok := func(data string) { fmt.Fprintf(w, `{"status":"success","data":%s}`, data) }
	switch r.URL.Path {
	case "/api/v1/label/__name__/values":
		ok(`["reqs_total","temp","lat_bucket","lat_sum","lat_count","process_cpu_usage"]`)
	case "/api/v1/metadata":
		ok(`{"reqs_total":[{"type":"counter","help":"requests","unit":""}],"temp":[{"type":"gauge","help":"temperature","unit":"celsius"}]}`)
	case "/api/v1/query":
		ok(`{"resultType":"vector","result":[{"metric":{},"value":[1766707200,"3"]}]}`)
	case "/api/v1/query_range":
		f.mu.Lock()
		f.ranges = append(f.ranges, r.Form)
		f.mu.Unlock()
		q := r.Form.Get("query")
		v := func(ts float64, val string) string { return fmt.Sprintf(`[%v,"%s"]`, ts, val) }
		switch {
		case strings.Contains(q, `"lat_bucket"`):
			ok(`{"resultType":"matrix","result":[
 {"metric":{"__name__":"lat_bucket","le":"0.1","job":"api","instance":"h:1","route":"/a"},"values":[` + v(1766707200, "1") + `,` + v(1766707260, "2") + `]},
 {"metric":{"__name__":"lat_bucket","le":"1","job":"api","instance":"h:1","route":"/a"},"values":[` + v(1766707200, "3") + `,` + v(1766707260, "5") + `]},
 {"metric":{"__name__":"lat_bucket","le":"+Inf","job":"api","instance":"h:1","route":"/a"},"values":[` + v(1766707200, "4") + `,` + v(1766707260, "7") + `]}]}`)
		case strings.Contains(q, `"lat_sum"`):
			ok(`{"resultType":"matrix","result":[{"metric":{"__name__":"lat_sum","job":"api","instance":"h:1","route":"/a"},"values":[` + v(1766707200, "1.5") + `,` + v(1766707260, "2.5") + `]}]}`)
		case strings.Contains(q, `"lat_count"`):
			ok(`{"resultType":"matrix","result":[{"metric":{"__name__":"lat_count","job":"api","instance":"h:1","route":"/a"},"values":[` + v(1766707200, "4") + `,` + v(1766707260, "7") + `]}]}`)
		case strings.Contains(q, `"reqs_total"`):
			ok(`{"resultType":"matrix","result":[{"metric":{"__name__":"reqs_total","job":"api","instance":"h:1","code":"200"},"values":[` + v(1766707200, "10") + `,` + v(1766707260, "NaN") + `,` + v(1766707320, "12") + `]}]}`)
		default:
			ok(`{"resultType":"matrix","result":[{"metric":{"__name__":"temp","site":"x"},"values":[` + v(1766707200, "21.5") + `]}]}`)
		}
	default:
		http.NotFound(w, r)
	}
}

func newSrc(t *testing.T, url string, sel migrate.Selection) migrate.Source {
	s, err := prometheus.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": url}, HTTP: http.DefaultClient, Selection: sel,
		Secret: func(n string) (string, bool) { return "t", n == "token" }})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestFamiliesTypesAndMapping(t *testing.T) {
	f := &fakeProm{}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	src := newSrc(t, srv.URL, migrate.Selection{Filter: `job="api"`, Options: map[string]any{"step": "60s"}})
	st, err := src.Discover(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range st {
		got[s.Name] = s.Meta["type"]
	}
	want := map[string]string{"reqs_total": "counter", "temp": "gauge", "lat": "histogram", "process_cpu_usage": "gauge"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("families %v want %v (bucket, sum and count series must fold into the histogram)", got, want)
	}
	w := migrate.Window{From: time.Unix(1766707200, 0), To: time.Unix(1766707380, 0)}
	read := func(name string) []migrate.MetricPoint {
		var out []migrate.MetricPoint
		for _, s := range st {
			if s.Name == name {
				if err := src.Read(context.Background(), s, w, func(b migrate.Batch) error { out = append(out, b.Points...); return nil }); err != nil {
					t.Fatal(err)
				}
			}
		}
		return out
	}
	c := read("reqs_total")
	if len(c) != 2 || c[0].Type != migrate.MetricSum || !c[0].Monotonic || c[0].Resource["service.name"] != "api" || c[0].Resource["service.instance.id"] != "h:1" ||
		c[0].Attributes["code"] != "200" || c[0].Attributes["__name__"] != "" || c[0].Description != "requests" || c[1].Value != 12 {
		t.Fatalf("counter (NaN must be skipped): %+v", c)
	}
	g := read("temp")
	if len(g) != 1 || g[0].Type != migrate.MetricGauge || g[0].Unit != "celsius" || g[0].Value != 21.5 {
		t.Fatalf("gauge: %+v", g)
	}
	h := read("lat")
	if len(h) != 2 || h[0].Type != migrate.MetricHistogram || fmt.Sprint(h[0].Bounds) != "[0.1 1]" || fmt.Sprint(h[0].BucketCounts) != "[1 2 1]" || h[0].Count != 4 || h[0].Sum != 1.5 ||
		fmt.Sprint(h[1].BucketCounts) != "[2 3 2]" || h[0].Attributes["route"] != "/a" || h[0].Attributes["le"] != "" {
		t.Fatalf("histogram (cumulative -> per bucket): %+v", h)
	}
	if h[0].ID == h[1].ID || h[0].ID != migrate.ID("prometheus", "lat", "instance=h:1\xffjob=api\xffroute=/a\xff", fmt.Sprint(time.Unix(1766707200, 0).UnixNano())) {
		t.Fatal("ids must be deterministic over series and timestamp")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.ranges[0].Get("query"), `{__name__="reqs_total",job="api"}`) || f.ranges[0].Get("step") != "60" {
		t.Fatalf("selector or step: %v", f.ranges[0])
	}
}

func TestStepAlignmentAndChunking(t *testing.T) {
	f := &fakeProm{}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	src := newSrc(t, srv.URL, migrate.Selection{Options: map[string]any{"step": "30s"}})
	st := migrate.Stream{Name: "temp", Meta: map[string]string{"type": "gauge"}}
	// 100000 steps of 30s do not fit one request (limit 10000): expect 10 requests, contiguous and non overlapping
	from := time.Unix(1766707200+7, 0) // not aligned: first step is the next multiple of 30s
	to := from.Add(100000 * 30 * time.Second)
	if err := src.Read(context.Background(), st, migrate.Window{From: from, To: to}, func(migrate.Batch) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(f.ranges) != 10 {
		t.Fatalf("%d requests", len(f.ranges))
	}
	if f.ranges[0].Get("start") != "1766707230.000" {
		t.Fatalf("start not aligned up: %s", f.ranges[0].Get("start"))
	}
	for i := 1; i < len(f.ranges); i++ {
		var prevEnd, start float64
		fmt.Sscan(f.ranges[i-1].Get("end"), &prevEnd)
		fmt.Sscan(f.ranges[i].Get("start"), &start)
		if start != prevEnd+30 {
			t.Fatalf("gap or overlap between chunks %d: %v -> %v", i, prevEnd, start)
		}
	}
	// window shorter than a step and containing no aligned timestamp: nothing to read
	f.ranges = nil
	if err := src.Read(context.Background(), st, migrate.Window{From: time.Unix(1766707201, 0), To: time.Unix(1766707210, 0)}, func(migrate.Batch) error { return nil }); err != nil || len(f.ranges) != 0 {
		t.Fatalf("%v %d", err, len(f.ranges))
	}
}

func TestErrorsAndGuards(t *testing.T) {
	f := &fakeProm{}
	srv := httptest.NewServer(http.HandlerFunc(f.handler))
	defer srv.Close()
	bad, _ := prometheus.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": srv.URL}, HTTP: http.DefaultClient, Secret: func(string) (string, bool) { return "", false }})
	if _, err := bad.Discover(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("%v", err)
	}
	if _, err := prometheus.New(context.Background(), migrate.Params{Config: map[string]any{"baseUrl": srv.URL}, HTTP: http.DefaultClient, Selection: migrate.Selection{Filter: "}or{"}, Secret: func(string) (string, bool) { return "", false }}); err == nil {
		t.Fatal("braces in filter accepted")
	}
}
