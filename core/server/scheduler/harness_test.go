package scheduler

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/tenant"
	"nebula.dev/nebula/core/server/vault"
)

type fakeAudit struct {
	mu   sync.Mutex
	rows []audit.Entry
	fail bool
}

func (a *fakeAudit) Record(_ context.Context, e audit.Entry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("audit down")
	}
	a.rows = append(a.rows, e)
	return nil
}

func (a *fakeAudit) count(action string) (n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return
}

func (a *fakeAudit) total() int { a.mu.Lock(); defer a.mu.Unlock(); return len(a.rows) }

// memSecrets is an in memory vault keyed by tenant like the real one.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]map[string]string
}

func (v *memSecrets) key(ctx context.Context, name string) (string, error) {
	tn, err := tenant.ID(ctx)
	return tn + "/" + name, err
}
func (v *memSecrets) Put(ctx context.Context, name string, vals map[string]string) error {
	k, err := v.key(ctx, name)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil {
		v.m = map[string]map[string]string{}
	}
	v.m[k] = vals
	return nil
}
func (v *memSecrets) Get(ctx context.Context, name string) (map[string]string, error) {
	k, err := v.key(ctx, name)
	if err != nil {
		return nil, err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if x, ok := v.m[k]; ok {
		return x, nil
	}
	return nil, vault.ErrNotFound
}
func (v *memSecrets) Delete(ctx context.Context, name string) error {
	k, err := v.key(ctx, name)
	if err != nil {
		return err
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.m, k)
	return nil
}

type fakeWorkflows struct {
	mu     sync.Mutex
	hashes map[string]string        // tenant/id -> hash
	limits map[string]time.Duration // tenant/id -> the longest the workflow may run (R84-01)
}

func (w *fakeWorkflows) setRuntime(tn, id string, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.limits == nil {
		w.limits = map[string]time.Duration{}
	}
	w.limits[tn+"/"+id] = d
}

func (w *fakeWorkflows) ScheduleRuntime(_ context.Context, tn, id string) (time.Duration, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.limits[tn+"/"+id], nil
}

func (w *fakeWorkflows) set(tn, id, h string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.hashes == nil {
		w.hashes = map[string]string{}
	}
	w.hashes[tn+"/"+id] = h
}
func (w *fakeWorkflows) ScheduleTarget(_ context.Context, tn, id string, params map[string]any) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	h, ok := w.hashes[tn+"/"+id]
	if !ok {
		return "", ErrNotFound
	}
	if _, bad := params["bad"]; bad {
		return "", errors.New("parameter not allowed")
	}
	return h, nil
}

// people: user id -> principal; removing one makes Resolve say gone.
type fakePeople struct {
	mu sync.Mutex
	m  map[string]tenant.Principal
}

func (p *fakePeople) Resolve(_ context.Context, tn, id string) (tenant.Principal, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	x, ok := p.m[tn+"/"+id]
	return x, ok, nil
}

type testDir struct{}

func (testDir) ResolvePrincipal(_ context.Context, _ string, kind authz.Kind, name string) (string, bool, error) {
	return name, kind == authz.KindUser, nil
}

type env struct {
	t      *testing.T
	s      *Service
	eng    *authz.Engine
	aud    *fakeAudit
	sec    *memSecrets
	wf     *fakeWorkflows
	people *fakePeople
	clock  struct {
		sync.Mutex
		t time.Time
	}
	level   string
	stepUp  bool
	sources []netip.Prefix
	proxies []netip.Prefix
	lim     Limits
	limMu   sync.Mutex
	dir     string  // the data directory: a restart opens the same one (chaos suite)
	opts    Options // the options the service was opened with
}

func (e *env) now() time.Time { e.clock.Lock(); defer e.clock.Unlock(); return e.clock.t }
func (e *env) advance(d time.Duration) {
	e.clock.Lock()
	e.clock.t = e.clock.t.Add(d)
	e.clock.Unlock()
}

type envOpt func(*Options, *env)

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	e := &env{t: t, aud: &fakeAudit{}, sec: &memSecrets{}, wf: &fakeWorkflows{}, people: &fakePeople{m: map[string]tenant.Principal{}}, level: "standard", stepUp: true, lim: DefaultLimits()}
	e.clock.t = time.Date(2026, 12, 28, 9, 0, 30, 0, time.UTC)
	reg := authz.NewRegistry()
	for _, d := range authz.CoreTypes() {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	eng, err := authz.New(authz.Config{Dir: t.TempDir(), Types: reg, Audit: e.aud, Directory: testDir{}})
	if err != nil {
		t.Fatal(err)
	}
	e.eng = eng
	o := Options{ManualDispatch: true, Authz: eng, Audit: e.aud, Secrets: e.sec, Principals: e.people, Workflows: e.wf, Reports: stubReports{}, Now: e.now,
		Level:          func(context.Context, string) string { return e.level },
		StepUp:         func(context.Context, tenant.Principal) bool { return e.stepUp },
		Limits:         func(context.Context, string) Limits { e.limMu.Lock(); defer e.limMu.Unlock(); return e.lim },
		TriggerSources: func() []netip.Prefix { return e.sources }, TrustedProxies: func() []netip.Prefix { return e.proxies }}
	for _, f := range opts {
		f(&o, e)
	}
	e.dir, e.opts = t.TempDir(), o
	s, err := Open(e.dir, o)
	if err != nil {
		t.Fatal(err)
	}
	s.holdFor = time.Millisecond // R77-03: tests do not wait for the unattributed failure delay
	e.s = s
	t.Cleanup(func() { _ = s.Close(); _ = eng.Close() })
	return e
}

func (e *env) setLimits(f func(*Limits)) { e.limMu.Lock(); f(&e.lim); e.limMu.Unlock() }

// person registers a person with roles and returns a session context.
func (e *env) person(tn, id string, roles ...string) context.Context {
	p := tenant.Principal{TenantID: tn, UserID: id, Roles: roles, Scopes: scopesFor(roles), AuthMethod: tenant.AuthSession}
	e.people.mu.Lock()
	e.people.m[tn+"/"+id] = p
	e.people.mu.Unlock()
	return tenant.WithPrincipal(context.Background(), p)
}

func scopesFor(roles []string) []string {
	for _, r := range roles {
		if r == "admin" {
			return []string{"admin", "read", "write", "query", "run"}
		}
	}
	for _, r := range roles {
		if r == "editor" {
			return []string{"read", "write", "query"}
		}
	}
	return []string{"read"}
}

func (e *env) heartbeat(ctx context.Context, cron string) *Job {
	e.t.Helper()
	j, err := e.s.CreateJob(ctx, JobSpec{Name: "Heartbeat", Kind: KindHeartbeat, Schedules: []Schedule{{Type: TypeCron, Expr: cron, TZ: "UTC"}}}, false)
	if err != nil {
		e.t.Fatalf("create job: %v", err)
	}
	return j
}

// issue rotates a trigger key as an admin and returns kid and secret bytes.
func (e *env) issue(tn, provider string) (string, []byte) {
	e.t.Helper()
	k, err := e.s.RotateTriggerKey(e.person(tn, "root", "admin"), provider)
	if err != nil {
		e.t.Fatalf("rotate: %v", err)
	}
	sec, _ := b64.DecodeString(k.Secret)
	return k.Kid, sec
}

func (e *env) trigger(tn, kid string, sec []byte, job string, at time.Time, from string) (*TriggerResult, error) {
	en := NewEnvelope(tn, kid, sec, job, at, e.now(), 5*time.Minute)
	return e.sendEnv(en, from)
}

func (e *env) sendEnv(en Envelope, from string) (*TriggerResult, error) {
	b, _ := jsonMarshal(en)
	return e.s.Trigger(context.Background(), TriggerRequest{Body: b, RemoteAddr: from + ":4000", Header: http.Header{}})
}

// drainAll dispatches until the queue is empty: runs of one job under "queue" start one after another.
func (e *env) drainAll() {
	for i := 0; i < 20; i++ {
		e.drain()
	}
}

func ctxBG() context.Context { return context.Background() }

// stubReports stands for the report store in tests that use report.run as a plain identity kind: every report exists, anyone may read it, and its
// content hash is empty, so the job hash is the one of a kind without a target.
type stubReports struct{}

func (stubReports) ScheduleTarget(context.Context, string, string) (string, error) { return "", nil }
func (stubReports) MayRun(context.Context, string, string, string) (bool, string)  { return true, "" }
