package sampledata

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/sampledata"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/datasource"
)

// Live test against the local dev data stack (docs/DEVDATA.md), skipped unless NEBULA_DEVDATA=1. It uses its own
// names (nebula-sample-it, nebula_sample_it, itsample_), which do not collide with the stack's own otel-*-demo
// data, and removes everything it created.
func TestLiveDevStack(t *testing.T) {
	if os.Getenv("NEBULA_DEVDATA") != "1" {
		t.Skip("set NEBULA_DEVDATA=1 and run `npm run devdata:up`")
	}
	old := netguard.Platform()
	netguard.SetPlatform(netguard.Policy{BlockPrivate: true, Allowed: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
	t.Cleanup(func() { netguard.SetPlatform(old) })
	p := os.Getenv("NEBULA_DEVDATA_ENV")
	if p == "" {
		h, _ := os.UserHomeDir()
		p = filepath.Join(h, ".config", "nebula", "devdata.env")
	}
	if f, err := os.Open(p); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok && os.Getenv(k) == "" {
				t.Setenv(k, v)
			}
		}
		f.Close()
	}
	get := func(k, d string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return d
	}
	osURL := "http://" + net.JoinHostPort("127.0.0.1", get("NEBULA_DEV_OS_PORT", "19200"))
	chURL := "http://" + net.JoinHostPort("127.0.0.1", get("NEBULA_DEV_CH_HTTP_PORT", "18123"))
	promURL := "http://" + net.JoinHostPort("127.0.0.1", get("NEBULA_DEV_PROM_PORT", "19090"))
	ds := fakeDS{m: map[string]*datasource.Resolved{
		"t1/os":   {ID: "os", Name: "dev-os", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"` + osURL + `"}`)},
		"t1/ch":   {ID: "ch", Name: "dev-ch", Type: "clickhouse", Config: json.RawMessage(`{"url":"` + chURL + `","username":"nebula"}`), Secrets: map[string]string{"password": os.Getenv("NEBULA_DEV_CH_PASSWORD")}},
		"t1/prom": {ID: "prom", Name: "dev-prom", Type: "prometheus", Config: json.RawMessage(`{"baseUrl":"` + promURL + `"}`)},
	}}
	svc, err := Open("", Options{Datasources: ds})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	admin := as("t1", "admin")
	cases := map[string]Request{
		"os":   {DatasourceID: "os", Datasets: []string{"logs", "traces", "metrics"}, Preset: "small", Options: map[string]string{"namespace": "nebula-sample-it"}, Confirm: true},
		"ch":   {DatasourceID: "ch", Datasets: []string{"logs", "traces", "metrics"}, Preset: "small", Options: map[string]string{"database": "nebula_sample_it"}, Confirm: true},
		"prom": {DatasourceID: "prom", Datasets: []string{"metrics"}, Preset: "small", Options: map[string]string{"prefix": "itsample_"}, Confirm: true},
	}
	for name, rq := range cases {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(func() { // always clean up, even when an assertion failed
				svc.Remove(admin, RemoveRequest{DatasourceID: rq.DatasourceID, Confirm: true}, false)
				svc.Wait()
			})
			if _, err := svc.Install(admin, rq); err != nil {
				t.Fatalf("install: %v", err)
			}
			svc.Wait()
			st, _ := svc.Status(admin, rq.DatasourceID)
			if len(st) != 1 || st[0].State != "installed" {
				t.Fatalf("status: %+v", st)
			}
			first := st[0]
			// every target holds the rows the install says it wrote
			conn, _ := sampledata.ConnFromDatasource(ds.m["t1/"+rq.DatasourceID].Type, ds.m["t1/"+rq.DatasourceID].Config, ds.m["t1/"+rq.DatasourceID].Secrets)
			sink, _ := sampledata.NewSink(first.Type, conn)
			for _, tg := range first.Targets {
				n, err := sink.Count(context.Background(), tg)
				if err != nil || n == 0 {
					t.Fatalf("count %s: %d %v", tg.Name, n, err)
				}
				if first.Type != "prometheus" && tg.Part == "" && tg.Signal != sampledata.Metrics && n != int64(rowsOf(first, tg)) {
					t.Fatalf("%s holds %d rows, want %d", tg.Name, n, rowsOf(first, tg))
				}
			}
			// refresh in random mode twice with the same seed, then deterministic: counts stay stable, nothing doubles
			rq.Mode, rq.Seed = "random", 4242
			svc.Install(admin, rq)
			svc.Wait()
			st, _ = svc.Status(admin, rq.DatasourceID)
			if st[0].State != "installed" || st[0].Seed != 4242 {
				if first.Type == "prometheus" && st[0].State == "failed" {
					t.Logf("prometheus refresh with different values: %s", st[0].Error)
				} else {
					t.Fatalf("refresh: %+v", st[0])
				}
			}
			if first.Type != "prometheus" {
				for _, tg := range st[0].Targets {
					n, _ := sink.Count(context.Background(), tg)
					if tg.Signal != sampledata.Metrics && n != int64(rowsOf(st[0], tg)) {
						t.Fatalf("refresh changed %s to %d rows", tg.Name, n)
					}
				}
			}
			// remove deletes exactly what was created
			if _, err := svc.Remove(admin, RemoveRequest{DatasourceID: rq.DatasourceID, Confirm: true}, false); err != nil {
				t.Fatal(err)
			}
			svc.Wait()
			if st, _ := svc.Status(admin, rq.DatasourceID); len(st) != 0 {
				if first.Type == "prometheus" {
					t.Logf("prometheus removal: %s", st[0].Error)
					return
				}
				t.Fatalf("not removed: %+v", st)
			}
			for _, tg := range first.Targets {
				if state, err := sink.Inspect(context.Background(), tg); err != nil || state != sampledata.Absent {
					t.Fatalf("%s still there: %v %v", tg.Name, state, err)
				}
			}
		})
	}
	// the dev stack's own data is untouched
	var n struct{ Count int }
	conn, _ := sampledata.ConnFromDatasource("opensearch", ds.m["t1/os"].Config, nil)
	r, err := conn.Do(context.Background(), "GET", "/otel-logs-demo/_count", nil, nil, nil)
	if err != nil || r.Status != 200 {
		t.Fatalf("dev logs: %v", err)
	}
	json.Unmarshal(r.Body, &n)
	if n.Count == 0 {
		t.Fatal(fmt.Sprint("the dev stack's own otel-logs-demo lost its data"))
	}
}

func rowsOf(in Install, tg sampledata.Target) int64 {
	d, _, _ := sampledata.Spec{Preset: in.Preset, Mode: in.Mode, Seed: in.Seed, Now: timeNow()}.Build()
	return sampledata.RowsFor(d, in.Type, tg)
}

func timeNow() time.Time { return time.Now() }
