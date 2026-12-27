package migrate_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// memSource holds n logs, one per minute from t0, in one stream.
type memSource struct {
	n       int
	failOn  map[string]int // window key -> remaining failures
	mu      sync.Mutex
	reads   int
	corrupt bool
}

func (m *memSource) Close() error { return nil }
func (m *memSource) Discover(context.Context) ([]migrate.Stream, error) {
	return []migrate.Stream{{ID: "s", Signal: migrate.Logs, Name: "mem", Est: int64(m.n), Min: t0, Max: t0.Add(time.Duration(m.n-1) * time.Minute)}}, nil
}
func (m *memSource) Read(_ context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	m.mu.Lock()
	m.reads++
	k := w.From.Format(time.RFC3339)
	if m.failOn[k] > 0 {
		m.failOn[k]--
		m.mu.Unlock()
		return errors.New("boom")
	}
	m.mu.Unlock()
	var b migrate.Batch
	for i := 0; i < m.n; i++ {
		ts := t0.Add(time.Duration(i) * time.Minute)
		if w.Contains(ts) {
			b.Logs = append(b.Logs, migrate.LogRecord{ID: migrate.ID("mem", fmt.Sprint(i)), Time: ts, Body: fmt.Sprint("line ", i),
				Resource: map[string]string{"service.name": "svc"}, Attributes: map[string]string{"http_route": "/x"}})
		}
	}
	if b.Len() == 0 {
		return nil
	}
	return emit(b)
}
func (m *memSource) Count(ctx context.Context, st migrate.Stream, w migrate.Window) (int64, error) {
	var n int64
	err := m.Read(ctx, st, w, func(b migrate.Batch) error { n += int64(len(b.Logs)); return nil })
	return n, err
}

// memSink stores logs by ID (so replays overwrite, like a real sink).
type memSink struct {
	mu       sync.Mutex
	logs     map[string]migrate.LogRecord
	writes   int
	maxBatch int
	prepared bool
}

func newSink() *memSink                          { return &memSink{logs: map[string]migrate.LogRecord{}} }
func (s *memSink) Close() error                  { return nil }
func (s *memSink) Prepare(context.Context) error { s.prepared = true; return nil }
func (s *memSink) Write(_ context.Context, b migrate.Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writes++
	s.maxBatch = max(s.maxBatch, b.Len())
	for _, r := range b.Logs {
		s.logs[r.ID] = r
	}
	return nil
}
func (s *memSink) Count(_ context.Context, q migrate.CountQuery) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, r := range s.logs {
		if q.Window.Contains(r.Time) {
			n++
		}
	}
	return n, nil
}
func (s *memSink) Fetch(_ context.Context, _ migrate.Signal, ids []string) (migrate.Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b migrate.Batch
	for _, id := range ids {
		if r, ok := s.logs[id]; ok {
			b.Logs = append(b.Logs, r)
		}
	}
	return b, nil
}

func newEnv(src *memSource, snk *memSink) *migrate.Env {
	reg := migrate.NewRegistry()
	_ = reg.RegisterSource(migrate.SourceType{Descriptor: migrate.Descriptor{ID: "mem", Label: "m", Owner: "t", Signals: []migrate.Signal{migrate.Logs}, QueryLanguage: "spl"},
		New: func(context.Context, migrate.Params) (migrate.Source, error) { return src, nil }})
	_ = reg.RegisterSink(migrate.SinkType{Descriptor: migrate.Descriptor{ID: "mem", Label: "m", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(context.Context, migrate.Params) (migrate.Sink, error) { return snk, nil }})
	return &migrate.Env{Registry: reg, Backoff: time.Millisecond, HTTP: func([]string) (*http.Client, error) { return http.DefaultClient, nil }}
}

func job(t *testing.T, cp string, extra string) *migrate.Job {
	t.Helper()
	j, err := migrate.ParseJob([]byte(fmt.Sprintf(`
version: 1
name: t
source: {type: mem}
sink: {type: mem}
selection: {from: "2026-01-01T00:00:00Z", to: "2026-01-01T03:00:00Z"}
run: {window: 1h, concurrency: 3, batchSize: 7, retries: 2, checkpoint: %q}
%s
`, cp, extra)))
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestRunMovesEverythingInBatchesAndAppliesMapping(t *testing.T) {
	src, snk := &memSource{n: 180}, newSink()
	cp := filepath.Join(t.TempDir(), "cp.json")
	j := job(t, cp, "mapping: {resource: {env: prod}, attributeRename: {http_route: http.route}}")
	sess, err := newEnv(src, snk).Open(context.Background(), j)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sess.Run(context.Background(), migrate.RunOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Records[migrate.Logs] != 180 || len(snk.logs) != 180 || res.Done != 3 || !snk.prepared {
		t.Fatalf("result %+v stored %d", res, len(snk.logs))
	}
	if snk.maxBatch > 7 {
		t.Fatalf("batch size not honoured: %d", snk.maxBatch)
	}
	for _, r := range snk.logs {
		if r.Resource["env"] != "prod" || r.Attributes["http.route"] != "/x" || r.Attributes["http_route"] != "" {
			t.Fatalf("mapping not applied: %+v", r)
		}
		break
	}
	rep, err := sess.Verify(context.Background(), 5)
	if err != nil || !rep.OK || rep.Counts[0].Source != 180 || rep.Samples[0].Checked != 5 {
		t.Fatalf("verify %+v %v", rep, err)
	}
}

func TestResumeSkipsDoneAndRetriesFailed(t *testing.T) {
	src, snk := &memSource{n: 180, failOn: map[string]int{"2026-01-01T01:00:00Z": 100}}, newSink()
	cp := filepath.Join(t.TempDir(), "cp.json")
	j := job(t, cp, "")
	sess, _ := newEnv(src, snk).Open(context.Background(), j)
	res, err := sess.Run(context.Background(), migrate.RunOptions{})
	if err == nil || res.Failed != 1 || res.Done != 2 || len(snk.logs) != 120 {
		t.Fatalf("first run: %+v %v stored %d", res, err, len(snk.logs))
	}
	if !strings.Contains(strings.Join(res.Errors, ";"), "boom") {
		t.Fatalf("error lost: %v", res.Errors)
	}
	// a plain run must refuse to overwrite the checkpoint
	if _, err := sess.Run(context.Background(), migrate.RunOptions{}); err == nil || !strings.Contains(err.Error(), "resume") {
		t.Fatalf("run over checkpoint accepted: %v", err)
	}
	src.mu.Lock()
	src.failOn = nil
	src.reads = 0
	src.mu.Unlock()
	res, err = sess.Run(context.Background(), migrate.RunOptions{Resume: true})
	if err != nil || res.Skipped != 2 || res.Done != 1 || len(snk.logs) != 180 || src.reads != 1 {
		t.Fatalf("resume: %+v %v reads %d", res, err, src.reads)
	}
}

func TestTransientFailureRetries(t *testing.T) {
	src, snk := &memSource{n: 60, failOn: map[string]int{"2026-01-01T00:00:00Z": 2}}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	if res, err := sess.Run(context.Background(), migrate.RunOptions{}); err != nil || len(snk.logs) != 60 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestCheckpointRefusesChangedJob(t *testing.T) {
	cp := filepath.Join(t.TempDir(), "cp.json")
	src, snk := &memSource{n: 60}, newSink()
	s1, _ := newEnv(src, snk).Open(context.Background(), job(t, cp, ""))
	if _, err := s1.Run(context.Background(), migrate.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	other := job(t, cp, "mapping: {resource: {a: b}}")
	s2, _ := newEnv(src, snk).Open(context.Background(), other)
	if _, err := s2.Run(context.Background(), migrate.RunOptions{Resume: true}); err == nil || !strings.Contains(err.Error(), "different job") {
		t.Fatalf("changed job resumed: %v", err)
	}
	if _, err := s2.Run(context.Background(), migrate.RunOptions{Restart: true}); err != nil {
		t.Fatalf("restart: %v", err)
	}
}

func TestPlanWritesNothing(t *testing.T) {
	src, snk := &memSource{n: 180}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	p, err := sess.Plan(context.Background())
	if err != nil || p.Tasks != 3 || p.TotalEst != 180 || snk.prepared || snk.writes != 0 || src.reads != 0 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestVerifyDetectsMissingAndChanged(t *testing.T) {
	src, snk := &memSource{n: 60}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	if _, err := sess.Run(context.Background(), migrate.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	for id, r := range snk.logs { // change one record, delete another
		if r.Body == "line 3" {
			r.Body = "tampered"
			snk.logs[id] = r
		}
		if r.Body == "line 4" {
			delete(snk.logs, id)
		}
	}
	rep, err := sess.Verify(context.Background(), 20)
	if err != nil || rep.OK || rep.Counts[0].OK || rep.Samples[0].Missing != 1 || rep.Samples[0].NDiffs != 1 {
		t.Fatalf("verify missed damage: %+v %v", rep, err)
	}
}

func TestRateLimitPaces(t *testing.T) {
	src, snk := &memSource{n: 60}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	sess.Job.Run.RecordsPerSecond = 200 // 60 records need about 0.3s
	sess.Job.Run.Concurrency = 1
	start := time.Now()
	if _, err := sess.Run(context.Background(), migrate.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Fatalf("not rate limited: %v", d)
	}
}

func TestCancelKeepsCheckpointResumable(t *testing.T) {
	src, snk := &memSource{n: 180}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := sess.Run(ctx, migrate.RunOptions{}); err == nil {
		t.Fatal("cancelled run reported success")
	}
	if res, err := sess.Run(context.Background(), migrate.RunOptions{Resume: true}); err != nil || res.Done+res.Skipped != 3 {
		t.Fatalf("%+v %v", res, err)
	}
}

type recTr struct {
	out    string
	status string
	calls  atomic.Int32
}

func (r *recTr) Info() migrate.TranslatorInfo {
	return migrate.TranslatorInfo{ID: "rec", From: "lucene", To: "spl"}
}
func (r *recTr) Translate(_ context.Context, q migrate.TranslateRequest) (migrate.TranslateResult, error) {
	r.calls.Add(1)
	res := migrate.TranslateResult{Text: r.out}
	res.Report.Add("filter", r.status, "note")
	return res, nil
}

func TestFilterTranslationHook(t *testing.T) {
	src, snk := &memSource{n: 10}, newSink()
	env := newEnv(src, snk)
	j := job(t, filepath.Join(t.TempDir(), "cp.json"), "")
	j.Selection.Filter, j.Selection.FilterLanguage = "level:ERROR", "lucene"
	if _, err := env.Open(context.Background(), j); err == nil || !strings.Contains(err.Error(), "no translator") {
		t.Fatalf("missing translator not reported: %v", err)
	}
	tr := &recTr{out: "level=ERROR", status: migrate.StatusApproximate}
	_ = env.Registry.RegisterTranslator("x", tr)
	sess, err := env.Open(context.Background(), j)
	if err != nil || tr.calls.Load() != 1 || len(sess.Warnings) != 1 {
		t.Fatalf("%v calls %d warnings %v", err, tr.calls.Load(), sess.Warnings)
	}
	tr.status = migrate.StatusUnsupported
	if _, err := env.Open(context.Background(), j); err == nil {
		t.Fatal("unsupported translation accepted")
	}
}

func TestSecretsFromEnvAndFileNeverLiteral(t *testing.T) {
	if _, err := migrate.ParseJob([]byte("source: {type: a, config: {url: x, password: hunter2}}\nsink: {type: b}\n")); err == nil || !strings.Contains(err.Error(), "literal secret") {
		t.Fatalf("literal secret accepted: %v", err)
	}
	if _, err := migrate.ParseJob([]byte("source: {type: a, secrets: {p: {env: A, file: /x}}}\nsink: {type: b}\n")); err == nil {
		t.Fatal("two secret refs accepted")
	}
	if _, err := migrate.ParseJob([]byte("source: {type: a, bogus: 1}\nsink: {type: b}\n")); err == nil {
		t.Fatal("unknown key accepted")
	}
	dir := t.TempDir()
	good, bad := filepath.Join(dir, "good"), filepath.Join(dir, "bad")
	_ = os.WriteFile(good, []byte("s3cret\n"), 0o600)
	_ = os.WriteFile(bad, []byte("s3cret\n"), 0o644)
	var got string
	reg := migrate.NewRegistry()
	_ = reg.RegisterSource(migrate.SourceType{Descriptor: migrate.Descriptor{ID: "a", Label: "a", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(_ context.Context, p migrate.Params) (migrate.Source, error) {
			a, _ := p.Secret("a")
			b, _ := p.Secret("b")
			got = a + "/" + b
			return &memSource{}, nil
		}})
	_ = reg.RegisterSink(migrate.SinkType{Descriptor: migrate.Descriptor{ID: "b", Label: "b", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(context.Context, migrate.Params) (migrate.Sink, error) { return newSink(), nil }})
	env := &migrate.Env{Registry: reg, HTTP: func([]string) (*http.Client, error) { return http.DefaultClient, nil }, LookupEnv: func(k string) (string, bool) { v := map[string]string{"E": "envval"}[k]; return v, v != "" }}
	mk := func(file string) *migrate.Job {
		j, err := migrate.ParseJob([]byte(fmt.Sprintf("source: {type: a, secrets: {a: {env: E}, b: {file: %s}}}\nsink: {type: b}\n", file)))
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	if _, err := env.Open(context.Background(), mk(good)); err != nil || got != "envval/s3cret" {
		t.Fatalf("%v %q", err, got)
	}
	_, err := env.Open(context.Background(), mk(bad))
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("group readable secret file accepted or leaked: %v", err)
	}
	if _, err := env.Open(context.Background(), mk(filepath.Join(dir, "missing"))); err == nil {
		t.Fatal("missing file accepted")
	}
}

func TestChunkAlignsToWindow(t *testing.T) {
	ws := migrate.Chunk(t0.Add(30*time.Minute), t0.Add(150*time.Minute), time.Hour)
	if len(ws) != 3 || !ws[0].To.Equal(t0.Add(time.Hour)) || !ws[2].To.Equal(t0.Add(150*time.Minute)) {
		t.Fatalf("%v", ws)
	}
}

func TestSeverityAndIDs(t *testing.T) {
	for in, want := range map[string]int{"warning": 13, "ERR": 17, "Fatal": 21, "3": 17, "7": 5, "bogus": 0, "17": 17} {
		if _, n := migrate.NormSeverity(in); n != want {
			t.Errorf("%s -> %d want %d", in, n, want)
		}
	}
	if migrate.NormTraceID("ABC") != strings.Repeat("0", 29)+"abc" || migrate.NormTraceID("0000") != "" || migrate.NormTraceID("zz") != "" ||
		migrate.NormTraceID("e19ff861-0728-5cfb-aeaf-c9e05635bef4") != "e19ff86107285cfbaeafc9e05635bef4" {
		t.Fatal("trace id normalisation")
	}
	if migrate.NormKind("SPAN_KIND_SERVER") != "SERVER" || migrate.NormStatus("STATUS_CODE_ERROR") != "ERROR" {
		t.Fatal("kind/status")
	}
}

// R21-01: a job that does not come from the operator CLI (a tenant, the API, the agent) must not name env or file
// secret references (arbitrary read primitive) or its own checkpoint path (arbitrary write location). These tests fail
// when the guard in Job.CheckOrigin / Env.Open / Session.Run is removed.
func TestR2101TenantJobsRefuseEnvFileSecretsAndCheckpointPath(t *testing.T) {
	env := newEnv(&memSource{n: 10}, newSink())
	tenant := func(mod func(j *migrate.Job)) *migrate.Job {
		j := job(t, "", "")
		j.Origin = migrate.OriginTenant
		mod(j)
		return j
	}
	for name, mod := range map[string]func(*migrate.Job){
		"env ref": func(j *migrate.Job) {
			j.Source.Secrets = map[string]migrate.SecretRef{"password": {Env: "NEBULA_MASTER_KEY"}}
		},
		"file ref": func(j *migrate.Job) {
			j.Sink.Secrets = map[string]migrate.SecretRef{"password": {File: "/proc/self/environ"}}
		},
		"checkpoint": func(j *migrate.Job) { j.Run.Checkpoint = "/etc/cron.d/x" },
	} {
		if _, err := env.Open(context.Background(), tenant(mod)); err == nil || !strings.Contains(err.Error(), "operator") {
			t.Errorf("%s: tenant job accepted: %v", name, err)
		}
	}
	// the zero value of Job is a tenant job: forgetting to set the origin is safe
	var j migrate.Job
	j.Source.Secrets = map[string]migrate.SecretRef{"p": {Env: "X"}}
	if j.CheckOrigin() == nil {
		t.Error("zero origin must be restrictive")
	}
	// host resolved credentials are fine and reach the factory
	var got string
	reg := migrate.NewRegistry()
	_ = reg.RegisterSource(migrate.SourceType{Descriptor: migrate.Descriptor{ID: "mem", Label: "m", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(_ context.Context, p migrate.Params) (migrate.Source, error) {
			got, _ = p.Secret("password")
			return &memSource{n: 3}, nil
		}})
	_ = reg.RegisterSink(migrate.SinkType{Descriptor: migrate.Descriptor{ID: "mem", Label: "m", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(context.Context, migrate.Params) (migrate.Sink, error) { return newSink(), nil }})
	env2 := &migrate.Env{Registry: reg, HTTP: func([]string) (*http.Client, error) { return http.DefaultClient, nil }}
	ok := tenant(func(j *migrate.Job) { j.Source.Resolved = map[string]string{"password": "from-vault"} })
	sess, err := env2.Open(context.Background(), ok)
	if err != nil || got != "from-vault" {
		t.Fatalf("%v %q", err, got)
	}
	// Run: a tenant job must be given the host's checkpoint path, and one set on the job is refused even past Open.
	sess.Job.Run.Checkpoint = "/tmp/evil.json"
	if _, err := sess.Run(context.Background(), migrate.RunOptions{CheckpointPath: filepath.Join(t.TempDir(), "cp.json")}); err == nil {
		t.Error("Run accepted a tenant checkpoint path")
	}
	if b, _ := json.Marshal(ok); strings.Contains(string(b), "from-vault") {
		t.Error("resolved credential serialised")
	}
}

func TestRunReportsProgress(t *testing.T) {
	src, snk := &memSource{n: 180}, newSink()
	sess, _ := newEnv(src, snk).Open(context.Background(), job(t, filepath.Join(t.TempDir(), "cp.json"), ""))
	var last migrate.Progress
	n := 0
	if _, err := sess.Run(context.Background(), migrate.RunOptions{OnProgress: func(p migrate.Progress) { last = p; n++ }}); err != nil {
		t.Fatal(err)
	}
	if n < 4 || last.Done != 3 || last.Tasks != 3 || last.Records[migrate.Logs] != 180 {
		t.Fatalf("%d %+v", n, last)
	}
}
