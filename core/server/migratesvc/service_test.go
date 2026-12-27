package migratesvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/migrate"
	_ "nebula.dev/nebula/core/migrate/dashboards/all"
	_ "nebula.dev/nebula/core/migrate/translate/all"
	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/extkv"
	"nebula.dev/nebula/core/server/tenant"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// memSource has n logs, one per minute from t0. While gate is non nil, Read waits for it (or the context).
type memSource struct {
	n    int
	gate chan struct{}
	pw   string
}

func (m *memSource) Close() error { return nil }
func (m *memSource) Discover(context.Context) ([]migrate.Stream, error) {
	return []migrate.Stream{{ID: "s", Signal: migrate.Logs, Name: "mem", Est: int64(m.n), Min: t0, Max: t0.Add(time.Duration(m.n-1) * time.Minute)}}, nil
}
func (m *memSource) Read(ctx context.Context, st migrate.Stream, w migrate.Window, emit func(migrate.Batch) error) error {
	if m.gate != nil {
		select {
		case <-m.gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	var b migrate.Batch
	for i := 0; i < m.n; i++ {
		ts := t0.Add(time.Duration(i) * time.Minute)
		if w.Contains(ts) {
			b.Logs = append(b.Logs, migrate.LogRecord{ID: migrate.ID("mem", fmt.Sprint(i)), Time: ts, Body: fmt.Sprint("line ", i)})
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

type memSink struct {
	mu   sync.Mutex
	logs map[string]migrate.LogRecord
	pw   string
}

func (s *memSink) Close() error                  { return nil }
func (s *memSink) Prepare(context.Context) error { return nil }
func (s *memSink) Write(_ context.Context, b migrate.Batch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range b.Logs {
		s.logs[l.ID] = l
	}
	return nil
}
func (s *memSink) Count(_ context.Context, q migrate.CountQuery) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(len(s.logs)), nil
}
func (s *memSink) Fetch(_ context.Context, sig migrate.Signal, ids []string) (migrate.Batch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var b migrate.Batch
	for _, id := range ids {
		if l, ok := s.logs[id]; ok {
			b.Logs = append(b.Logs, l)
		}
	}
	return b, nil
}

type fakeVault struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func key(ctx context.Context, name string) string {
	tn, _ := tenant.ID(ctx)
	return tn + "/" + name
}
func (v *fakeVault) Put(ctx context.Context, name string, vals map[string]string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.m[key(ctx, name)] = vals
	return nil
}
func (v *fakeVault) Get(ctx context.Context, name string) (map[string]string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if x, ok := v.m[key(ctx, name)]; ok {
		return x, nil
	}
	return nil, errors.New("not found")
}
func (v *fakeVault) Delete(ctx context.Context, name string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, key(ctx, name))
	return nil
}

type fakeKV struct {
	mu sync.Mutex
	m  map[string]json.RawMessage
}

func (k *fakeKV) Get(_ context.Context, p tenant.Principal, ext, scope, kk string) (*extkv.Item, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if v, ok := k.m[p.TenantID+"/"+p.UserID+"/"+ext+"/"+scope+"/"+kk]; ok {
		return &extkv.Item{Key: kk, Value: v}, nil
	}
	return nil, nil
}
func (k *fakeKV) Put(_ context.Context, p tenant.Principal, ext, scope, kk string, v json.RawMessage) (*extkv.Item, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[p.TenantID+"/"+p.UserID+"/"+ext+"/"+scope+"/"+kk] = v
	return &extkv.Item{Key: kk, Value: v}, nil
}

type recAudit struct {
	mu sync.Mutex
	e  []audit.Entry
}

func (a *recAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.e = append(a.e, e)
	return nil
}
func (a *recAudit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.e {
		out = append(out, e.Action+":"+e.Outcome)
	}
	return out
}

type fakeDS map[string]*datasource.Resolved

func (f fakeDS) Resolve(ctx context.Context, id string) (*datasource.Resolved, error) {
	tn, _ := tenant.ID(ctx)
	if r, ok := f[tn+"/"+id]; ok {
		return r, nil
	}
	return nil, apierr.NotFound("data source not found", "")
}

type env struct {
	svc   *Service
	src   *memSource
	snk   *memSink
	vault *fakeVault
	kv    *fakeKV
	aud   *recAudit
	dir   string
}

const secretPW = "s3cr3t-p4ss-VALUE"

func setup(t *testing.T) *env {
	e := &env{src: &memSource{n: 180}, snk: &memSink{logs: map[string]migrate.LogRecord{}}, vault: &fakeVault{m: map[string]map[string]string{}},
		kv: &fakeKV{m: map[string]json.RawMessage{}}, aud: &recAudit{}, dir: t.TempDir()}
	reg := migrate.NewRegistry()
	_ = reg.RegisterSource(migrate.SourceType{Descriptor: migrate.Descriptor{ID: "mem", Label: "Memory", Owner: "t", Signals: []migrate.Signal{migrate.Logs}, QueryLanguage: "spl",
		ConfigSchema:     json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"url":{"type":"string"}}}`),
		CredentialSchema: json.RawMessage(`{"type":"object","properties":{"password":{"type":"string"}}}`)},
		New: func(_ context.Context, p migrate.Params) (migrate.Source, error) {
			pw, _ := p.Secret("password")
			e.src.pw = pw
			return e.src, nil
		}})
	_ = reg.RegisterSink(migrate.SinkType{Descriptor: migrate.Descriptor{ID: "mem", Label: "Memory", Owner: "t", Signals: []migrate.Signal{migrate.Logs}},
		New: func(context.Context, migrate.Params) (migrate.Sink, error) { return e.snk, nil }})
	for _, tr := range migrate.Default.Translators(nil) {
		x, _ := migrate.Default.Translator(tr.From, tr.To, nil)
		_ = reg.RegisterTranslator("builtin", x)
	}
	for _, im := range migrate.Default.Importers(nil) {
		x, _ := migrate.Default.Importer(im.ID, nil)
		_ = reg.RegisterImporter("builtin", x)
	}
	// the real adapters, to see the network guard work
	if err := registerBuiltin(reg); err != nil {
		t.Fatal(err)
	}
	ds := fakeDS{
		"t1/os":  {ID: "os", Name: "src-os", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"http://127.0.0.1:1","authType":"basic","username":"u"}`), Secrets: map[string]string{"password": secretPW}},
		"t1/s3":  {ID: "s3", Name: "bucket", Type: "s3", Config: json.RawMessage(`{}`)},
		"t2/os":  {ID: "os", Name: "t2", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"http://127.0.0.1:1"}`)},
		"t1/bad": {ID: "bad", Name: "ca", Type: "opensearch", Config: json.RawMessage(`{"baseUrl":"https://x.example","tlsCaPem":"-----BEGIN"}`)},
	}
	svc, err := Open("", Options{Registry: reg, Datasources: ds, CheckpointDir: filepath.Join(e.dir, "cp"), Backoff: time.Millisecond,
		Secrets: func() Secrets { return e.vault }, KV: func() KV { return e.kv }, DashboardsOwner: func(context.Context) (string, error) { return testDashboardsOwner, nil }, Audit: func() Auditor { return e.aud },
		HTTP: func(narrow []string) (*http.Client, error) {
			r, err := netguard.ParseRanges(narrow)
			if err != nil {
				return nil, err
			}
			return netguard.NewClient(netguard.Options{Narrow: r, Timeout: time.Minute}), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	e.svc = svc
	return e
}

func as(tn string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tn, UserID: "u-" + tn, Scopes: scopes})
}

func code(err error) string {
	var ae *apierr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func memReq() JobRequest {
	return JobRequest{Name: "mem to mem", Scope: Scope{Data: true},
		Source:    Endpoint{Type: "mem", Credentials: map[string]string{"password": secretPW}},
		Sink:      Endpoint{Type: "mem"},
		Selection: migrate.SelectionSpec{From: "2026-01-01T00:00:00Z", To: "2026-01-01T03:00:00Z"},
		Run:       RunSettings{Window: "1h", Concurrency: 2, BatchSize: 50}}
}

func waitState(t *testing.T, e *env, ctx context.Context, id string, states ...string) *Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j, err := e.svc.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range states {
			if j.State == s {
				return j
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("job stuck in %s (%s), wanted %v", j.State, j.Error, states)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestLifecyclePlanRunVerifyReport(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin", "read")
	j, err := e.svc.Create(admin, memReq())
	if err != nil || j.State != "draft" || j.Spec.Source.CredentialRef == "" || j.Spec.Source.Credentials != nil {
		t.Fatalf("create: %+v %v", j, err)
	}
	// run before plan, and without confirm, are refused
	if _, err := e.svc.Run(admin, j.ID, RunRequest{Confirm: true}); code(err) != "plan_required" {
		t.Fatalf("run without plan: %v", err)
	}
	pl, err := e.svc.Plan(admin, j.ID)
	if err != nil || pl.State != "planned" || pl.Plan.Tasks != 3 || pl.Plan.TotalEst != 180 || len(e.snk.logs) != 0 {
		t.Fatalf("plan: %+v %v (sink must be untouched)", pl, err)
	}
	if _, err := e.svc.Run(admin, j.ID, RunRequest{}); code(err) != "confirmation_required" {
		t.Fatalf("run without confirm: %v", err)
	}
	if _, err := e.svc.Run(admin, j.ID, RunRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	done := waitState(t, e, admin, j.ID, "completed", "failed")
	if done.State != "completed" || done.Result == nil || done.Result.Records[migrate.Logs] != 180 || done.Progress.Done != 3 || len(e.snk.logs) != 180 {
		t.Fatalf("run: %+v", done)
	}
	if e.src.pw != secretPW {
		t.Fatalf("the vault credential did not reach the adapter: %q", e.src.pw)
	}
	if _, err := e.svc.Verify(admin, j.ID, VerifyRequest{Sample: 5}); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	v, _ := e.svc.Get(admin, j.ID)
	if v.Verify == nil || v.Verify.State != "done" || !v.Verify.Report.OK || v.Verify.Report.Samples[0].Checked != 5 {
		t.Fatalf("verify: %+v", v.Verify)
	}
	rep, err := e.svc.Report(admin, j.ID)
	if err != nil || rep.Summary.Verified != "passed" || rep.Summary.Records["logs"] != 180 || rep.Kind != "nebula.migration-report" {
		t.Fatalf("report: %+v %v", rep, err)
	}
	// audit rows exist for every step, none carries the credential
	want := []string{"migrate.job.create:ok", "migrate.job.plan:ok", "migrate.job.run:ok", "migrate.job.finish:ok", "migrate.job.verify:ok", "migrate.job.verify.finish:ok"}
	got := strings.Join(e.aud.actions(), " ")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("audit lacks %s: %s", w, got)
		}
	}
	// redaction: the secret is nowhere a client or a log can see it
	for name, v := range map[string]any{"job": done, "report": rep, "audit": e.aud.e} {
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), secretPW) {
			t.Errorf("%s leaks the credential: %s", name, b)
		}
	}
	// a second run of a completed job moves nothing twice (idempotent by record ID)
	if _, err := e.svc.Run(admin, j.ID, RunRequest{Confirm: true, Restart: true}); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	if len(e.snk.logs) != 180 {
		t.Fatalf("re-run duplicated data: %d", len(e.snk.logs))
	}
	// delete removes the stored credentials and the checkpoint
	if err := e.svc.Delete(admin, j.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.vault.m) != 0 {
		t.Fatalf("credentials left in the vault: %v", e.vault.m)
	}
}

func TestPauseResumeAndCancel(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	e.src.gate = make(chan struct{})
	j, _ := e.svc.Create(admin, memReq())
	if _, err := e.svc.Plan(admin, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Run(admin, j.ID, RunRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	waitState(t, e, admin, j.ID, "running")
	if _, err := e.svc.Pause(admin, j.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	p := waitState(t, e, admin, j.ID, "paused")
	if p.Result == nil || p.Result.Done != 0 {
		t.Fatalf("paused: %+v", p)
	}
	// resume: the gate opens and the job completes from its checkpoint
	close(e.src.gate)
	e.src.gate = nil
	if _, err := e.svc.Run(admin, j.ID, RunRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	if c := waitState(t, e, admin, j.ID, "completed", "failed"); c.State != "completed" || len(e.snk.logs) != 180 {
		t.Fatalf("resumed: %+v", c)
	}
	// cancel a running job: ends for good, checkpoint removed, cannot run again
	e.src.gate = make(chan struct{})
	k, _ := e.svc.Create(admin, memReq())
	_, _ = e.svc.Plan(admin, k.ID)
	_, _ = e.svc.Run(admin, k.ID, RunRequest{Confirm: true})
	waitState(t, e, admin, k.ID, "running")
	if err := e.svc.Delete(admin, k.ID); code(err) != "migration_running" {
		t.Fatalf("delete while running: %v", err)
	}
	if _, err := e.svc.Cancel(admin, k.ID); err != nil {
		t.Fatal(err)
	}
	e.svc.Wait()
	waitState(t, e, admin, k.ID, "cancelled")
	if _, err := os.Stat(e.svc.checkpointPath("t1", k.ID)); !os.IsNotExist(err) {
		t.Fatalf("checkpoint left: %v", err)
	}
	if _, err := e.svc.Run(admin, k.ID, RunRequest{Confirm: true}); code(err) != "migration_cancelled" {
		t.Fatalf("run after cancel: %v", err)
	}
}

// R21-01 at the API: a tenant cannot name env or file secret references or a checkpoint path, however the request is
// shaped. Layer one is the strict decoder (and the OpenAPI schema); layer two is the engine guard on the job the server
// builds. The first two checks fail without the strict decoder, the third fails without migrate.Job.CheckOrigin.
func TestR2101TenantCannotUseEnvFileSecretsOrCheckpointPaths(t *testing.T) {
	for name, body := range map[string]string{
		"env secret":     `{"name":"x","scope":{"data":true},"source":{"type":"mem","secrets":{"password":{"env":"NEBULA_MASTER_KEY"}}},"sink":{"type":"mem"}}`,
		"file secret":    `{"name":"x","scope":{"data":true},"source":{"type":"mem"},"sink":{"type":"mem","secrets":{"password":{"file":"/proc/self/environ"}}}}`,
		"checkpoint":     `{"name":"x","scope":{"data":true},"source":{"type":"mem"},"sink":{"type":"mem"},"run":{"checkpoint":"/etc/cron.d/x"}}`,
		"resolved field": `{"name":"x","scope":{"data":true},"source":{"type":"mem","Resolved":{"password":"x"}},"sink":{"type":"mem"}}`,
	} {
		if _, err := decodeStrict[JobRequest](json.RawMessage(body)); err == nil {
			t.Errorf("%s accepted by the decoder", name)
		}
	}
	e := setup(t)
	// even a spec that reaches buildJob with those fields set (as a future code path or a bug could) is refused by the engine
	spec := memReq()
	j, _, err := e.svc.buildJob(as("t1", "admin"), &spec, "mj_test00")
	if err != nil || j.Origin != migrate.OriginTenant || j.Run.Checkpoint != "" || len(j.Source.Secrets) != 0 {
		t.Fatalf("server built job is not a tenant job without refs: %+v %v", j, err)
	}
	j.Source.Secrets = map[string]migrate.SecretRef{"password": {Env: "NEBULA_MASTER_KEY"}}
	if _, err := e.svc.env().Open(as("t1", "admin"), j); err == nil || !strings.Contains(err.Error(), "operator") {
		t.Fatalf("engine opened a tenant job with an env secret reference: %v", err)
	}
	j.Source.Secrets = nil
	j.Run.Checkpoint = "/tmp/anywhere.json"
	if _, err := e.svc.env().Open(as("t1", "admin"), j); err == nil {
		t.Fatal("engine accepted a tenant checkpoint path")
	}
	// checkpoints live in the server directory, named by tenant and job
	if p := e.svc.checkpointPath("t1", "mj_abcdef"); filepath.Dir(p) != filepath.Join(e.dir, "cp") {
		t.Fatalf("checkpoint outside the server directory: %s", p)
	}
}

func TestSSRFGuardAndDatasourceMapping(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	old := netguard.Platform()
	netguard.SetPlatform(netguard.DefaultPolicy())
	t.Cleanup(func() { netguard.SetPlatform(old) })
	// a datasource and a new connection that point at loopback and at the metadata address are refused by netguard at plan
	for name, rq := range map[string]JobRequest{
		"datasource": {Name: "d", Scope: Scope{Data: true}, Source: Endpoint{DatasourceID: "os"}, Sink: Endpoint{Type: "opensearch", Config: map[string]any{"baseUrl": "http://127.0.0.1:9200"}}},
		"metadata":   {Name: "m", Scope: Scope{Data: true}, Source: Endpoint{Type: "prometheus", Config: map[string]any{"baseUrl": "http://169.254.169.254/latest"}}, Sink: Endpoint{Type: "opensearch", Config: map[string]any{"baseUrl": "http://localhost:9200"}}},
	} {
		rq.Selection = migrate.SelectionSpec{From: "-1h", To: "now"}
		j, err := e.svc.Create(admin, rq)
		if err != nil {
			t.Fatalf("%s create: %v", name, err)
		}
		_, err = e.svc.Plan(admin, j.ID)
		if err == nil || strings.Contains(err.Error(), secretPW) || !strings.Contains(strings.ToLower(err.Error()), "not allowed") && !strings.Contains(strings.ToLower(err.Error()), "blocked") && !strings.Contains(strings.ToLower(err.Error()), "address") {
			t.Fatalf("%s plan was not blocked by the network guard: %v", name, err)
		}
	}
	// unsupported datasource types and custom CAs are refused with advice
	for id, want := range map[string]string{"s3": "cannot be migrated", "bad": "custom CA"} {
		_, err := e.svc.Create(admin, JobRequest{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{DatasourceID: id}, Sink: Endpoint{Type: "mem"}})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", id, err)
		}
	}
	// a datasource of another tenant does not exist for this one
	if _, err := e.svc.Create(as("t2", "admin"), JobRequest{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{DatasourceID: "s3"}, Sink: Endpoint{Type: "mem"}}); err == nil {
		t.Error("t2 used a datasource of t1")
	}
	// credential names must belong to the type
	rq := memReq()
	rq.Source.Credentials = map[string]string{"apiKey": "x"}
	if _, err := e.svc.Create(admin, rq); err == nil {
		t.Error("unknown credential name accepted")
	}
	if len(e.vault.m) != 0 {
		t.Errorf("credentials stored for refused jobs: %v", e.vault.m)
	}
}

func TestTenantOwnershipAndAdminOnly(t *testing.T) {
	e := setup(t)
	a1, a2 := as("t1", "admin"), as("t2", "admin")
	j, err := e.svc.Create(a1, memReq())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Get(a2, j.ID); code(err) != "not_found" {
		t.Fatalf("t2 read a t1 job: %v", err)
	}
	for name, f := range map[string]func() error{
		"plan":   func() error { _, err := e.svc.Plan(a2, j.ID); return err },
		"run":    func() error { _, err := e.svc.Run(a2, j.ID, RunRequest{Confirm: true}); return err },
		"pause":  func() error { _, err := e.svc.Pause(a2, j.ID); return err },
		"cancel": func() error { _, err := e.svc.Cancel(a2, j.ID); return err },
		"verify": func() error { _, err := e.svc.Verify(a2, j.ID, VerifyRequest{}); return err },
		"delete": func() error { return e.svc.Delete(a2, j.ID) },
		"report": func() error { _, err := e.svc.Report(a2, j.ID); return err },
	} {
		if err := f(); code(err) != "not_found" {
			t.Errorf("t2 %s on a t1 job: %v", name, err)
		}
	}
	if l, _ := e.svc.List(a2); len(l) != 0 {
		t.Fatalf("t2 sees %d jobs", len(l))
	}
	reader := as("t1", "read")
	if _, err := e.svc.List(reader); code(err) != "insufficient_scope" {
		t.Fatalf("non admin: %v", err)
	}
	if _, err := e.svc.Create(reader, memReq()); code(err) != "insufficient_scope" {
		t.Fatalf("non admin create: %v", err)
	}
	if _, err := e.svc.Create(context.Background(), memReq()); err == nil {
		t.Fatal("unauthenticated create")
	}
}

func TestRestartMarksRunningJobsPaused(t *testing.T) {
	dir := t.TempDir()
	o := Options{CheckpointDir: filepath.Join(dir, "cp"), Registry: migrate.NewRegistry()}
	s, err := Open(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	ctx := as("t1", "admin")
	_, _ = s.db.Exec(`INSERT INTO jobs(tenant,id,name,state,spec,actor,created_at,updated_at) VALUES('t1','mj_aaaaaa','x','running','{}','u','n','n')`)
	s.Close()
	s, err = Open(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	j, err := s.Get(ctx, "mj_aaaaaa")
	if err != nil || j.State != "paused" || !strings.Contains(j.Error, "restart") {
		t.Fatalf("%+v %v", j, err)
	}
}

func TestQueriesAndDashboards(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	j, _ := e.svc.Create(admin, JobRequest{Name: "content", Scope: Scope{Queries: true, Dashboards: true}})
	tr, err := e.svc.Translate(admin, TranslateRequest{From: "spl", To: "ppl", Text: `index=web status=500 | stats count by host`, JobID: j.ID})
	if err != nil || tr.Text == "" || tr.Status == "" {
		t.Fatalf("%+v %v", tr, err)
	}
	if _, err := e.svc.Translate(admin, TranslateRequest{From: "cobol", To: "ppl", Text: "x"}); code(err) != "no_translator" {
		t.Fatalf("%v", err)
	}
	content, err := os.ReadFile("../../migrate/dashboards/testdata/grafana-service-overview.json")
	if err != nil {
		t.Fatal(err)
	}
	prev, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), JobID: j.ID})
	if err != nil || len(prev.Dashboards) != 1 || prev.Dashboards[0].Panels == 0 || len(prev.Unbound) == 0 || prev.Dashboards[0].Saved || len(e.kv.m) != 0 {
		t.Fatalf("preview: %+v %v", prev, err)
	}
	if _, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), Save: true}); code(err) != "bind_required" {
		t.Fatalf("save without bindings: %v", err)
	}
	bind := map[string]string{}
	for _, n := range prev.Unbound {
		bind[n] = "os"
	}
	saved, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), Bindings: bind, Save: true, JobID: j.ID})
	if err != nil || !saved.Dashboards[0].Saved || !strings.HasPrefix(saved.Dashboards[0].Open, "/dashboards/") {
		t.Fatalf("save: %+v %v", saved, err)
	}
	if len(e.kv.m) != 1 {
		t.Fatalf("stored %d", len(e.kv.m))
	}
	for k, v := range e.kv.m {
		if !strings.Contains(k, "/test.dashboards/user/dashboards:") || strings.Contains(string(v), "placeholder:") || !strings.Contains(string(v), `"datasourceId":"os"`) {
			t.Fatalf("stored dashboard %s: %s", k, v)
		}
		// X28.8: a v2 document, the data source bound inside queries[] and the viz type a registered id
		if !strings.Contains(string(v), `"schemaVersion":2`) || !strings.Contains(string(v), `"queries":[{"datasourceId":"os"`) || !strings.Contains(string(v), `"type":"nebula.viz.timeseries"`) {
			t.Fatalf("not a v2 dashboard: %s", v)
		}
	}
	// the registry decides the type id of an alias (here a pack that claims osd:line is not the default one)
	e.svc.o.VizTypes = func(context.Context) (map[string]string, error) {
		return map[string]string{"grafana:timeseries": "acme.viz.lines"}, nil
	}
	if _, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), Bindings: bind, Save: true}); err != nil {
		t.Fatal(err)
	}
	var acme, placeholder bool
	for _, v := range e.kv.m {
		acme = acme || strings.Contains(string(v), `"type":"acme.viz.lines"`)
		placeholder = placeholder || strings.Contains(string(v), `"type":"grafana:stat"`) // this registry does not know the stat alias
	}
	if !acme || !placeholder {
		t.Fatalf("registry aliases: acme %v placeholder %v", acme, placeholder)
	}
	e.svc.o.VizTypes = nil
	// importing the same file again never overwrites the earlier dashboard
	if _, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), Bindings: bind, Save: true}); err != nil || len(e.kv.m) != 3 { // the registry import above stored one more
		t.Fatalf("second import: %v keys %d", err, len(e.kv.m))
	}
	// a binding to a datasource the tenant cannot use is refused, and nothing is written
	if _, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "grafana", Content: string(content), Bindings: map[string]string{prev.Unbound[0]: "nope"}, Save: true}); err == nil {
		t.Fatal("binding to a missing datasource accepted")
	}
	got, _ := e.svc.Get(admin, j.ID)
	if got.State != "completed" || len(got.Artifacts.Queries) != 1 || len(got.Artifacts.Dashboards) == 0 {
		t.Fatalf("artifacts: %+v", got)
	}
	rep, _ := e.svc.Report(admin, j.ID)
	if rep.Summary.QueriesTotal != 1 || rep.Summary.Dashboards == 0 {
		t.Fatalf("%+v", rep.Summary)
	}
	if _, err := e.svc.ImportDashboards(admin, ImportRequest{Importer: "nope", Content: "x"}); code(err) != "no_importer" {
		t.Fatalf("%v", err)
	}
}

func TestValidation(t *testing.T) {
	e := setup(t)
	admin := as("t1", "admin")
	bad := []JobRequest{
		{Name: "", Scope: Scope{Data: true}},
		{Name: "x", Scope: Scope{}},
		{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{DatasourceID: "os", Type: "mem"}, Sink: Endpoint{Type: "mem"}},
		{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{Type: "mem"}},
		{Name: "x", Scope: Scope{Queries: true}, Source: Endpoint{Type: "mem"}},
		{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{Type: "nope"}, Sink: Endpoint{Type: "mem"}},
		{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{Type: "mem", Config: map[string]any{"password": "hunter2"}}, Sink: Endpoint{Type: "mem"}},
		{Name: "x", Scope: Scope{Data: true}, Source: Endpoint{Type: "mem"}, Sink: Endpoint{Type: "mem"}, Run: RunSettings{Concurrency: 99}},
	}
	for i, rq := range bad {
		if _, err := e.svc.Create(admin, rq); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
	if l, _ := e.svc.List(admin); len(l) != 0 {
		t.Errorf("%d jobs stored from refused requests", len(l))
	}
}

var _ = netip.Prefix{}

// A checkpoint belongs to one absolute range: a relative range must be fixed at creation, or resuming an hour later would be refused.
func TestRelativeRangeIsFixedAtCreation(t *testing.T) {
	e := setup(t)
	rq := memReq()
	rq.Selection = migrate.SelectionSpec{From: "-3h", To: "now"}
	j, err := e.svc.Create(as("t1", "admin"), rq)
	if err != nil {
		t.Fatal(err)
	}
	from, to := j.Spec.Selection.From, j.Spec.Selection.To
	if _, err := time.Parse(time.RFC3339, from); err != nil || strings.Contains(to, "now") {
		t.Fatalf("range not fixed: %q %q", from, to)
	}
}

// testDashboardsOwner stands for the extension that owns the dashboards.importer point.
const testDashboardsOwner = "test.dashboards"
