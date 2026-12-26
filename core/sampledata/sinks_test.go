package sampledata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func spec(signals ...Signal) Spec {
	return Spec{Signals: signals, Preset: "small", Now: time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)}
}

func TestOpenSearchInstallRefreshRemove(t *testing.T) {
	f, c := newFakeOS(t)
	s, _ := NewSink("opensearch", c)
	plan, err := BuildPlan(ctx, s, spec(AllSignals...))
	if err != nil || plan.Blocked || len(plan.Targets) != 3 {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	for _, tg := range plan.Targets {
		if tg.Action != "create" || tg.Rows == 0 || !strings.HasSuffix(tg.Name, "-nebula-sample") {
			t.Fatalf("target %+v", tg)
		}
	}
	if len(f.indices) != 0 {
		t.Fatal("plan must write nothing")
	}
	var last Progress
	res, err := Run(ctx, s, spec(AllSignals...), func(p Progress) { last = p })
	if err != nil || last.Stage != "done" || last.Done != last.Total {
		t.Fatalf("run: %v %+v", err, last)
	}
	for _, tg := range res.Targets {
		if f.indices[tg.Name] == nil || !f.indices[tg.Name].meta || int64(f.indices[tg.Name].docs) != tg.Rows {
			t.Fatalf("index %s: %+v want %d rows", tg.Name, f.indices[tg.Name], tg.Rows)
		}
	}
	// refresh: same call again resets and refills; counts do not double
	if _, err := Run(ctx, s, spec(AllSignals...), nil); err != nil {
		t.Fatal(err)
	}
	for _, tg := range res.Targets {
		if int64(f.indices[tg.Name].docs) != tg.Rows {
			t.Fatalf("refresh doubled %s: %d", tg.Name, f.indices[tg.Name].docs)
		}
	}
	ts := []Target{}
	for _, tg := range res.Targets {
		ts = append(ts, tg.Target)
	}
	if err := RemoveTargets(ctx, s, ts); err != nil || len(f.indices) != 0 {
		t.Fatalf("remove: %v %v", err, f.indices)
	}
	if err := RemoveTargets(ctx, s, ts); err != nil {
		t.Fatalf("remove must be idempotent: %v", err)
	}
}

func TestOpenSearchRefusesForeignIndexAndWritesNothing(t *testing.T) {
	f, c := newFakeOS(t)
	f.indices["otel-traces-nebula-sample"] = &fakeIdx{meta: false, docs: 7} // somebody else's
	s, _ := NewSink("opensearch", c)
	pl, _ := BuildPlan(ctx, s, spec(AllSignals...))
	if !pl.Blocked {
		t.Fatal("plan must be blocked")
	}
	_, err := Run(ctx, s, spec(AllSignals...), nil)
	if !errors.Is(err, ErrCollision) {
		t.Fatalf("want collision, got %v", err)
	}
	if len(f.indices) != 1 || f.indices["otel-traces-nebula-sample"].docs != 7 {
		t.Fatalf("nothing may change: %+v", f.indices)
	}
	if err := s.Remove(ctx, Target{Signal: Traces, Kind: "index", Name: "otel-traces-nebula-sample"}); !errors.Is(err, ErrCollision) || f.indices["otel-traces-nebula-sample"] == nil {
		t.Fatalf("remove must refuse a foreign index: %v", err)
	}
}

func TestSinkNamesAreConstrainedToSample(t *testing.T) {
	_, c := newFakeOS(t)
	s, _ := NewSink("opensearch", c)
	for _, ns := range []string{"prod", "logs-*", "../x", "nebula_sample", "Sample", "a,b-sample"} {
		if _, err := s.Targets(AllSignals, map[string]string{"namespace": ns}); err == nil {
			t.Fatalf("namespace %q must be refused", ns)
		}
	}
	// Even a hand made target for a real index is refused before any request.
	if _, err := s.Inspect(ctx, Target{Signal: Logs, Kind: "index", Name: "otel-logs-prod"}); err == nil {
		t.Fatal("non sample index name accepted")
	}
	_, c2 := newFakeCH(t)
	ch, _ := NewSink("clickhouse", c2)
	for _, db := range []string{"otel", "default", "system", "a`b_sample", "sample;drop"} {
		if _, err := ch.Targets(AllSignals, map[string]string{"database": db}); err == nil {
			t.Fatalf("database %q must be refused", db)
		}
	}
	if err := ch.Remove(ctx, Target{Signal: Logs, Kind: "table", Name: "otel.otel_logs"}); err == nil {
		t.Fatal("removing a table outside a sample database must be refused")
	}
	_, c3 := newFakeProm(t)
	pr, _ := NewSink("prometheus", c3)
	if _, err := pr.Targets(AllSignals, map[string]string{"prefix": "http_"}); err == nil {
		t.Fatal("prefix without sample accepted")
	}
}

func TestWriteCredentialErrorsMentionWriteDatasourceAndNoSecret(t *testing.T) {
	f, c := newFakeOS(t)
	f.deny = true
	c.Password = "s3cr3t-value"
	s, _ := NewSink("opensearch", c)
	_, err := Run(ctx, s, spec(Logs), nil)
	if err == nil || !strings.Contains(err.Error(), "writeDatasourceId") || strings.Contains(err.Error(), "s3cr3t-value") {
		t.Fatalf("error: %v", err)
	}
}

func TestOpenSearchSendsConfiguredAuth(t *testing.T) {
	f, c := newFakeOS(t)
	f.auth = "ApiKey k3y"
	s, _ := NewSink("opensearch", c)
	if _, err := s.Inspect(ctx, Target{Signal: Logs, Name: "otel-logs-nebula-sample"}); err == nil {
		t.Fatal("must fail without credentials")
	}
	c.APIKey = "k3y"
	s, _ = NewSink("opensearch", c)
	if st, err := s.Inspect(ctx, Target{Signal: Logs, Name: "otel-logs-nebula-sample"}); err != nil || st != Absent {
		t.Fatalf("%v %v", st, err)
	}
}

func TestClickHouseInstallRefreshRemoveAndCollision(t *testing.T) {
	f, c := newFakeCH(t)
	s, _ := NewSink("clickhouse", c)
	res, err := Run(ctx, s, spec(AllSignals...), nil)
	if err != nil || len(res.Targets) != 5 {
		t.Fatalf("run: %v %+v", err, res)
	}
	for _, tg := range res.Targets {
		if f.tables["nebula_sample"][strings.TrimPrefix(tg.Name, "nebula_sample.")] != chComment {
			t.Fatalf("table %s lacks marker", tg.Name)
		}
		if int64(f.rows[tg.Name]) != tg.Rows {
			t.Fatalf("%s rows %d want %d", tg.Name, f.rows[tg.Name], tg.Rows)
		}
	}
	if _, err := Run(ctx, s, spec(AllSignals...), nil); err != nil {
		t.Fatal(err)
	}
	for _, tg := range res.Targets {
		if int64(f.rows[tg.Name]) != tg.Rows {
			t.Fatalf("refresh doubled rows of %s", tg.Name)
		}
	}
	var ts []Target
	for _, tg := range res.Targets {
		ts = append(ts, tg.Target)
	}
	if err := RemoveTargets(ctx, s, ts); err != nil {
		t.Fatal(err)
	}
	if len(f.tables) != 0 || len(f.dbs) != 0 {
		t.Fatalf("exactly what was created must go, including our empty database: %v %v", f.tables, f.dbs)
	}
	// foreign table in the chosen database
	f.dbs["nebula_sample"] = "someone"
	f.tables["nebula_sample"] = map[string]string{"otel_logs": ""}
	if _, err := Run(ctx, s, spec(Logs), nil); !errors.Is(err, ErrCollision) {
		t.Fatalf("want collision: %v", err)
	}
	if f.rows["nebula_sample.otel_logs"] != 0 || f.tables["nebula_sample"]["otel_logs"] != "" {
		t.Fatal("foreign table touched")
	}
	if err := s.Remove(ctx, Target{Signal: Logs, Kind: "table", Name: "nebula_sample.otel_logs"}); !errors.Is(err, ErrCollision) {
		t.Fatalf("remove foreign: %v", err)
	}
	if _, ok := f.tables["nebula_sample"]["otel_logs"]; !ok {
		t.Fatal("foreign table dropped")
	}
}

func TestPrometheusRemoteWriteAndFallbacks(t *testing.T) {
	f, c := newFakeProm(t)
	s, _ := NewSink("prometheus", c)
	pl, err := BuildPlan(ctx, s, spec(AllSignals...))
	if err != nil || pl.Blocked || len(pl.Targets) != 1 || len(pl.Warnings) != 2 {
		t.Fatalf("plan: %+v %v (logs and traces are skipped with a warning)", pl, err)
	}
	if _, err := Run(ctx, s, spec(Metrics), nil); err != nil || f.writes == 0 {
		t.Fatalf("run: %v writes %d", err, f.writes)
	}
	tg := pl.Targets[0].Target
	if err := s.Remove(ctx, tg); err != nil || len(f.series) != 0 {
		t.Fatalf("remove: %v", err)
	}
	f.receiver = false
	pl, _ = BuildPlan(ctx, s, spec(Metrics))
	if !pl.Blocked || !strings.Contains(strings.Join(pl.Warnings, " "), "download") {
		t.Fatalf("without a receiver the plan must be blocked and point to the file: %+v", pl)
	}
	if _, err := Run(ctx, s, spec(Metrics), nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("want unsupported, got %v", err)
	}
	f.receiver, f.adminAPI = true, false
	f.series = []map[string]string{{"__name__": "sample_up", "job": "nebula-sample", "nebula_sample": "true"}}
	if err := s.Remove(ctx, tg); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "retention") {
		t.Fatalf("remove without admin api: %v", err)
	}
	f.adminAPI, f.series, f.foreignJobs = true, nil, true
	if _, err := Run(ctx, s, spec(Metrics), nil); !errors.Is(err, ErrCollision) {
		t.Fatalf("foreign series with our job: %v", err)
	}
}

func TestOpenMetricsExport(t *testing.T) {
	d := Generate(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC), time.Hour, 50, SampleSeed)
	var b bytes.Buffer
	if err := WriteOpenMetrics(&b, d.Metrics, "sample_"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.HasSuffix(out, "# EOF\n") || !strings.Contains(out, `sample_up{`) || !strings.Contains(out, `nebula_sample="true"`) || !strings.Contains(out, `job="nebula-sample"`) {
		t.Fatalf("unexpected export: %.300s", out)
	}
	if strings.Contains(out, "http_server_requests_total{") && !strings.Contains(out, "sample_http_server_requests_total{") {
		t.Fatal("prefix missing")
	}
}

func TestSpecBuildIsRelativeToNow(t *testing.T) {
	a, _, _ := spec(Logs).Build()
	later := spec(Logs)
	later.Now = later.Now.Add(2 * time.Hour)
	b, _, _ := later.Build()
	if !b.To.After(a.To) || b.To.Sub(a.To) != 2*time.Hour || b.To.Sub(b.From) != 3*time.Hour {
		t.Fatalf("window did not move: %v..%v vs %v..%v", a.From, a.To, b.From, b.To)
	}
	if _, _, err := (Spec{Preset: "huge"}).Build(); err == nil {
		t.Fatal("unknown preset accepted")
	}
}

func dump(t *testing.T, d *Dataset) []byte {
	var b bytes.Buffer
	for i, l := range d.Logs {
		j, _ := json.Marshal(OSLogDoc(l, true))
		fmt.Fprintf(&b, "l%d %s\n", i, j)
	}
	for _, s := range d.Spans {
		j, _ := json.Marshal(OSSpanDoc(s, true))
		fmt.Fprintf(&b, "%s %s\n", s.SpanID, j)
	}
	for i, m := range d.Metrics {
		OSMetricDocs(m, i, true, func(id string, doc map[string]any) error {
			j, _ := json.Marshal(doc)
			fmt.Fprintf(&b, "%s %s\n", id, j)
			return nil
		})
	}
	return b.Bytes()
}

func TestDeterministicModeIsByteIdenticalApartFromTheTimeBase(t *testing.T) {
	a := spec(AllSignals...)
	b := spec(AllSignals...)
	da, _, _ := a.Build()
	db, _, _ := b.Build()
	if !bytes.Equal(dump(t, da), dump(t, db)) {
		t.Fatal("two runs with the same time base must be byte identical")
	}
	later := spec(AllSignals...)
	later.Now = later.Now.Add(26*time.Hour + 90*time.Second)
	dl, _, _ := later.Build()
	delta := dl.To.Sub(da.To)
	if delta != 26*time.Hour+90*time.Second {
		t.Fatalf("shift %v", delta)
	}
	dl.Shift(-delta)
	if !reflect.DeepEqual(da, dl) {
		t.Fatal("after undoing the shift the data must be identical: only the time base may differ")
	}
	r, _ := a.Resolved()
	if r.Mode != Deterministic || r.Seed != SampleSeed {
		t.Fatalf("defaults: %+v", r)
	}
}

func TestRandomModeDiffersButReplaysFromTheSeed(t *testing.T) {
	s1, s2 := spec(AllSignals...), spec(AllSignals...)
	s1.Mode, s2.Mode = Random, Random
	r1, _ := s1.Resolved()
	r2, _ := s2.Resolved()
	if r1.Seed == r2.Seed || r1.Seed <= 0 {
		t.Fatalf("random seeds must differ: %d %d", r1.Seed, r2.Seed)
	}
	d1, _, _ := r1.Build()
	d2, _, _ := r2.Build()
	if bytes.Equal(dump(t, d1), dump(t, d2)) {
		t.Fatal("random runs must produce different data")
	}
	replay := spec(AllSignals...)
	replay.Mode, replay.Seed = Random, r1.Seed
	d3, _, _ := replay.Build()
	if !bytes.Equal(dump(t, d1), dump(t, d3)) {
		t.Fatal("the reported seed must reproduce the run")
	}
	// a pinned seed in deterministic mode is honoured too, and differs from the default data
	pin := spec(AllSignals...)
	pin.Seed = 7
	d4, _, _ := pin.Build()
	d0, _, _ := spec(AllSignals...).Build()
	if bytes.Equal(dump(t, d4), dump(t, d0)) {
		t.Fatal("seed ignored")
	}
	if _, err := (Spec{Mode: "chaos"}).Resolved(); err == nil {
		t.Fatal("unknown mode accepted")
	}
}
