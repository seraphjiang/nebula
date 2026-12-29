package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/sampledata"
)

func TestIncidentNamesNeverTouchDemoData(t *testing.T) {
	n := drillNames
	for _, demo := range []string{osLogs, osSpans} {
		if n.OSLogs == demo || n.OSSpans == demo {
			t.Fatalf("drill index collides with demo index %q", demo)
		}
	}
	if n.OSLogs != "otel-logs-drill" || n.OSSpans != "otel-traces-drill" || n.PromJob != "drill" || n.PromJob == demoNames.PromJob {
		t.Fatalf("unexpected namespace %+v", n)
	}
	if n.CHDB != "drill" {
		t.Fatalf("db %q", n.CHDB)
	}
	setup, err := chSetup(n)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range setup {
		switch {
		case strings.HasPrefix(st, "CREATE DATABASE"):
			if !strings.HasSuffix(st, " drill") {
				t.Errorf("bad statement %q", st)
			}
		case strings.HasPrefix(st, "TRUNCATE TABLE "):
			if !strings.HasPrefix(strings.TrimPrefix(st, "TRUNCATE TABLE "), "drill.") {
				t.Errorf("truncate outside drill: %q", st)
			}
		case strings.HasPrefix(st, "CREATE TABLE IF NOT EXISTS drill."):
		default:
			t.Errorf("unexpected statement %q", st)
		}
	}
	demoSetup, err := chSetup(demoNames)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range demoSetup {
		if strings.Contains(st, "drill") {
			t.Errorf("demo setup mentions drill: %q", st)
		}
	}
	// the demo constants are unchanged
	if osLogs != "otel-logs-demo" || osSpans != "otel-traces-demo" || chLogs != "otel_logs" || chTraces != "otel_traces" {
		t.Fatal("demo names changed")
	}
}

func TestKeyFileMode0600AndShape(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	k := sampledata.IncidentKey{Service: "payment", FirstBad: now, CauseWords: []string{"deploy"}, AlertFiredAt: now.Add(time.Minute)}
	b, err := encodeIncidentKey(k)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "sub", "key.json")
	if err := writeKeyFile(p, b); err != nil {
		t.Fatal(err)
	}
	// rewriting over a looser file tightens it
	os.Chmod(p, 0o644)
	if err := writeKeyFile(p, b); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	raw, _ := os.ReadFile(p)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["service"] != "payment" || m["firstBad"] != "2026-12-29T10:00:00Z" || m["alertFiredAt"] != "2026-12-29T10:01:00Z" || len(m["causeWords"].([]any)) != 1 || len(m) != 4 {
		t.Fatalf("shape %v", m)
	}
}

func TestNoiseFlagAndTheKeyDecoys(t *testing.T) {
	// --noise is a known flag: it gets as far as the demo Prometheus refusal, not "flag provided but not defined"
	err := runSeedIncident(context.Background(), endpoints{Prom: "http://127.0.0.1:19090"}, []string{"--noise", "--key-out", filepath.Join(t.TempDir(), "k.json"), "--prom", "http://127.0.0.1:19090"})
	if err == nil || !strings.Contains(err.Error(), "demo Prometheus") {
		t.Fatalf("%v", err)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	_, plain := sampledata.GenerateIncidentOpts(now, incidentSeed, sampledata.IncidentOptions{})
	_, noisy := sampledata.GenerateIncidentOpts(now, incidentSeed, sampledata.IncidentOptions{Noise: true})
	pb, _ := encodeIncidentKey(plain)
	nb, _ := encodeIncidentKey(noisy)
	var pm, nm map[string]any
	json.Unmarshal(pb, &pm)
	json.Unmarshal(nb, &nm)
	if _, has := pm["decoys"]; has || len(pm) != 4 {
		t.Fatalf("a plain key keeps its old shape: %v", pm)
	}
	ds, _ := nm["decoys"].([]any)
	if len(ds) != 4 {
		t.Fatalf("decoys in the key: %v", nm["decoys"])
	}
	for _, k := range []string{"service", "firstBad", "causeWords", "alertFiredAt"} {
		if fmt.Sprint(pm[k]) != fmt.Sprint(nm[k]) {
			t.Fatalf("%s differs with noise: %v vs %v", k, pm[k], nm[k])
		}
	}
	d0 := ds[0].(map[string]any)
	for _, f := range []string{"kind", "service", "at", "until", "text", "words"} {
		if d0[f] == nil {
			t.Fatalf("decoy field %s missing: %v", f, d0)
		}
	}
}

// Live check against the running dev stack; needs the stack up and NEBULA_DEVDATA_LIVE=1.
func TestSeedIncidentLive(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA_LIVE") != "1" {
		t.Skip("set NEBULA_DEVDATA_LIVE=1 to seed the live dev stack")
	}
	key := filepath.Join(t.TempDir(), "key.json")
	e := endpointsFromEnv()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := runSeedIncident(ctx, e, []string{"--key-out", key}); err != nil {
		t.Fatal(err)
	}
	if n, err := e.osCount(ctx, drillNames.OSLogs); err != nil || n == 0 {
		t.Fatalf("drill logs %d %v", n, err)
	}
	if st, err := os.Stat(key); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", st, err)
	}
}

func TestOpenSearchDeletesExactlyTheDrillIndices(t *testing.T) {
	var mu sync.Mutex
	var deletes, other []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "DELETE" {
			deletes = append(deletes, r.URL.Path)
		} else {
			other = append(other, r.Method+" "+r.URL.Path)
		}
		w.Write([]byte(`{"errors":false}`))
	}))
	defer srv.Close()
	e := endpoints{OS: srv.URL}
	d, _ := sampledata.GenerateIncident(time.Now(), incidentSeed)
	if err := e.seedOpenSearch(context.Background(), d, drillNames); err != nil {
		t.Fatal(err)
	}
	sort.Strings(deletes)
	if strings.Join(deletes, ",") != "/otel-logs-drill,/otel-traces-drill" {
		t.Fatalf("deletes %v", deletes)
	}
	for _, o := range other {
		if strings.Contains(o, "demo") {
			t.Fatalf("touched demo: %s", o)
		}
	}
}

func TestBadNameSetsAreRefusedBeforeAnyRequest(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()
	e := endpoints{OS: srv.URL, Prom: srv.URL, CH: srv.URL}
	d := &sampledata.Dataset{}
	bad := []nameSet{
		{OSLogs: "", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "otel-logs-drill", OSSpans: "", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "otel-*", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "otel-logs-drill,otel-logs-demo", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "_all", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "otel-logs", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "drill"},
		{OSLogs: "otel-logs-drill", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: ""},
		{OSLogs: "otel-logs-drill", OSSpans: "otel-traces-drill", CHDB: "otel", PromJob: "drill"},
		{OSLogs: "otel-logs-drill", OSSpans: "otel-traces-drill", CHDB: "", PromJob: "drill"},
		{OSLogs: "otel-logs-drill", OSSpans: "otel-traces-drill", CHDB: "drill", PromJob: "demo"},
	}
	for _, n := range bad {
		if n.validate() == nil {
			t.Errorf("accepted %+v", n)
		}
		if e.seedOpenSearch(context.Background(), d, n) == nil || e.seedClickHouse(context.Background(), d, n) == nil || e.seedPrometheus(context.Background(), d, n) == nil {
			t.Errorf("a seeder accepted %+v", n)
		}
	}
	if hit {
		t.Fatal("a request was sent for a refused name set")
	}
	if drillNames.validate() != nil || demoNames.validate() != nil {
		t.Fatal("the real name sets must validate")
	}
}

func TestSeedIncidentRefusesTheDemoPrometheus(t *testing.T) {
	e := endpoints{Prom: "http://127.0.0.1:19090"}
	for _, u := range []string{"http://127.0.0.1:19090", "http://127.0.0.1:19090/", "HTTP://localhost:19090", "http://127.0.0.1:19090//"} {
		err := runSeedIncident(context.Background(), e, []string{"--key-out", filepath.Join(t.TempDir(), "k.json"), "--prom", u})
		if err == nil || !strings.Contains(err.Error(), "demo Prometheus") {
			t.Errorf("%s: %v", u, err)
		}
	}
	if sameEndpoint("http://127.0.0.1:19091", "http://127.0.0.1:19090") {
		t.Error("different ports compared equal")
	}
}

func TestResetDrillPrometheusDeletesOnlyTheDrillJob(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		w.WriteHeader(204)
	}))
	defer srv.Close()
	if err := resetDrillPrometheus(context.Background(), srv.URL+"/", "http://127.0.0.1:1", drillNames); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /api/v1/admin/tsdb/delete_series?match%5B%5D=%7Bjob%3D%22drill%22%7D", "POST /api/v1/admin/tsdb/clean_tombstones?"}
	if len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("calls = %v", calls)
	}
}

func TestResetDrillPrometheusRefusals(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()
	// the demo Prometheus is never touched, whatever the name set says
	if resetDrillPrometheus(context.Background(), srv.URL, srv.URL, drillNames) == nil {
		t.Fatal("accepted the demo Prometheus")
	}
	// only the drill job is ever deleted
	for _, job := range []string{"demo", "", "drill|demo", `drill"}`} {
		n := drillNames
		n.PromJob = job
		if resetDrillPrometheus(context.Background(), srv.URL, "http://127.0.0.1:1", n) == nil {
			t.Fatalf("accepted job %q", job)
		}
	}
	if hit {
		t.Fatal("a request was sent for a refused delete")
	}
}

func TestResetDrillPrometheusAdminAPIOffIsActionable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(405) }))
	defer srv.Close()
	err := resetDrillPrometheus(context.Background(), srv.URL, "http://127.0.0.1:1", drillNames)
	if err == nil || !strings.Contains(err.Error(), "enable-admin-api") || !strings.Contains(err.Error(), "force-recreate drill-prometheus") {
		t.Fatalf("err = %v", err)
	}
}
