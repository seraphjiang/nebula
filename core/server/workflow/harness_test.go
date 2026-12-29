package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/authz"
	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
	"nebula.dev/nebula/core/server/tenant"
)

// fakeAudit collects rows and can be made to fail.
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

func (a *fakeAudit) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, r := range a.rows {
		out = append(out, r.Action+":"+r.Outcome)
	}
	return out
}

func (a *fakeAudit) count(action string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, r := range a.rows {
		if r.Action == action {
			n++
		}
	}
	return n
}

// fakeBackend is a programmable data plane; it records the principal each call ran as.
type fakeBackend struct {
	mu        sync.Mutex
	queryFn   func(ctx context.Context, r query.Request) (*query.Result, error)
	writeFn   func(ctx context.Context, w WriteCall) (int64, error)
	actionFn  func(ctx context.Context, kind, res string, args map[string]any) (any, error)
	queries   []query.Request
	principal []tenant.Principal
	writes    []WriteCall
}

func (b *fakeBackend) Query(ctx context.Context, r query.Request) (*query.Result, error) {
	b.mu.Lock()
	b.queries = append(b.queries, r)
	p, _ := tenant.PrincipalFrom(ctx)
	b.principal = append(b.principal, p)
	fn := b.queryFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, r)
	}
	return &query.Result{Frames: []connector.Frame{series("v", 1, 2, 3)}}, nil
}

func (b *fakeBackend) Write(ctx context.Context, w WriteCall) (int64, error) {
	b.mu.Lock()
	b.writes = append(b.writes, w)
	fn := b.writeFn
	b.mu.Unlock()
	if fn != nil {
		return fn(ctx, w)
	}
	var fr []map[string]any
	_ = json.Unmarshal(w.Frames, &fr)
	n := 0
	for _, f := range fr {
		if v, _ := f["values"].([]any); len(v) > 0 {
			c, _ := v[0].([]any)
			n += len(c)
		}
	}
	return int64(n), nil
}

func (b *fakeBackend) Refresh(ctx context.Context, kind, res string, args map[string]any) (any, error) {
	if b.actionFn != nil {
		return b.actionFn(ctx, kind, res, args)
	}
	return map[string]any{"refreshed": res}, nil
}

func (b *fakeBackend) Action(ctx context.Context, ext, action string, args map[string]any) (any, error) {
	if b.actionFn != nil {
		return b.actionFn(ctx, "action:"+ext, action, args)
	}
	return map[string]any{"called": action}, nil
}

func (b *fakeBackend) writeCount() int { b.mu.Lock(); defer b.mu.Unlock(); return len(b.writes) }

func series(name string, vals ...float64) connector.Frame {
	col := make([]any, len(vals))
	for i, v := range vals {
		col[i] = v
	}
	return connector.Frame{Name: name, Fields: []connector.Field{{Name: name, Type: connector.TypeNumber}}, Values: [][]any{col}}
}

type env struct {
	t     *testing.T
	s     *Service
	eng   *authz.Engine
	aud   *fakeAudit
	be    *fakeBackend
	lim   Limits
	limMu sync.Mutex
	now   func() time.Time
	exec  Executor
}

type envOpt func(*Options, *env)

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	e := &env{t: t, aud: &fakeAudit{}, be: &fakeBackend{}, lim: DefaultLimits(), now: time.Now}
	e.lim.Heartbeat = 20 * time.Millisecond
	// A goroutine worker under -race on a loaded box can miss several 20 ms beats in a row (X25.flake-5: no_heartbeat in tests that only wait for a
	// result). The beat stays fast, the window before a worker counts as lost is 2 s; tests that want a lost worker (FaultDie) still get it, 2 s later.
	e.lim.MissedBeats = 100
	e.lim.StepGrace = 100 * time.Millisecond
	e.lim.CancelGrace = 100 * time.Millisecond
	e.lim.QueueTimeout = 2 * time.Second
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
	o := Options{Authz: eng, Audit: e.aud, Backends: e.be, Now: func() time.Time { return e.now() },
		Limits: func(context.Context) Limits { e.limMu.Lock(); defer e.limMu.Unlock(); return e.lim }}
	for _, f := range opts {
		f(&o, e)
	}
	s, err := Open(t.TempDir(), o)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	t.Cleanup(func() { _ = s.Close(); _ = eng.Close() })
	return e
}

func (e *env) setLimits(f func(l *Limits)) { e.limMu.Lock(); f(&e.lim); e.limMu.Unlock() }

func sess(tenantID, user string, scopes ...string) context.Context {
	if len(scopes) == 0 {
		scopes = []string{"read", "write", "query"}
	}
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: user, Scopes: scopes, AuthMethod: tenant.AuthSession, Roles: []string{"editor"}})
}

func token(tenantID, user string, scopes ...string) context.Context {
	return tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: tenantID, UserID: user, Scopes: scopes, AuthMethod: tenant.AuthToken, TokenID: "t1"})
}

// def builds a definition document from a steps JSON array.
func def(id, steps string, run string) []byte {
	if run == "" {
		run = `{"as":{"kind":"user"},"maxRuntimeMs":30000}`
	}
	return []byte(fmt.Sprintf(`{"format":1,"id":%q,"title":"Test %s","run":%s,"steps":%s}`, id, id, run, steps))
}

func (e *env) create(ctx context.Context, raw []byte) *Workflow {
	e.t.Helper()
	w, err := e.s.Create(ctx, raw, false)
	if err != nil {
		e.t.Fatalf("create: %v", err)
	}
	return w
}

// start starts and waits for the terminal state.
func (e *env) runWait(ctx context.Context, id string, params map[string]any) *Run {
	e.t.Helper()
	r, _, err := e.s.Start(ctx, StartRequest{Workflow: id, Params: params})
	if err != nil {
		e.t.Fatalf("start: %v", err)
	}
	return e.waitTerminal(ctx, r.ID)
}

func (e *env) waitTerminal(ctx context.Context, id string) *Run {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, err := e.s.GetRun(ctx, id)
		if err != nil {
			e.t.Fatalf("get run: %v", err)
		}
		if Terminal(r.State) {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatalf("run %s did not finish", id)
	return nil
}

func (e *env) waitState(ctx context.Context, id, state string) *Run {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		r, err := e.s.GetRun(ctx, id)
		if err == nil && r.State == state {
			return r
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatalf("run %s never reached %s", id, state)
	return nil
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second * slowFactor())
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", what)
}

// scriptExec runs a test function as the worker: it can send any message, including hostile ones.
type scriptExec struct {
	fn func(ctx context.Context, env RunEnvelope, conn Conn, kill <-chan struct{})
}

func (scriptExec) Class() string              { return "script" }
func (scriptExec) Isolation() map[string]bool { return map[string]bool{} }
func (x scriptExec) Start(ctx context.Context, env RunEnvelope, conn Conn) (Handle, error) {
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &inprocHandle{cancel: cancel, kill: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(h.done)
		defer cancel()
		x.fn(wctx, env, fencedConn{h: h, conn: conn}, h.kill)
	}()
	return h, nil
}

func withExec(x Executor) envOpt { return func(o *Options, e *env) { o.Executor = x; e.exec = x } }

// rpc is a small client for scripted workers.
type rpc struct {
	env  RunEnvelope
	conn Conn
	seq  int64
}

func (c *rpc) send(ctx context.Context, kind string, payload any) Reply {
	raw, _ := json.Marshal(payload)
	c.seq++
	rep, err := c.conn.Call(ctx, Message{Kind: kind, RunID: c.env.RunID, Attempt: c.env.Attempt, Seq: c.seq, Cred: c.env.Cred, Payload: raw})
	if err != nil {
		return Reply{Class: "transport", Message: err.Error()}
	}
	return rep
}

func (c *rpc) hello(ctx context.Context) { c.send(ctx, MsgHello, helloPayload{Version: 1}) }

// testDir knows every user by name (the harness has no identity service).
type testDir struct{}

func (testDir) ResolvePrincipal(_ context.Context, _ string, kind authz.Kind, name string) (string, bool, error) {
	return name, kind == authz.KindUser, nil
}

// grant gives who the level on the workflow as its owner.
func (e *env) grant(owner, id, who, level string) {
	e.t.Helper()
	ap := authz.Principal{Tenant: "A", ID: owner, Kind: authz.KindUser, Session: true, Scopes: []string{"read", "write"}}
	if _, err := e.eng.Grant(context.Background(), ap, authz.Ref{Tenant: "A", Type: authz.WorkflowType, ID: id}, authz.GrantSpec{Kind: authz.KindUser, ID: who, Level: level}); err != nil {
		e.t.Fatalf("grant %s %s: %v", who, level, err)
	}
}

// blockOn is a query that waits for the gate (or its context).
func blockOn(gate chan struct{}) func(ctx context.Context, r query.Request) (*query.Result, error) {
	return func(ctx context.Context, r query.Request) (*query.Result, error) {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &query.Result{Frames: []connector.Frame{series("v", 1)}}, nil
	}
}

// slowFactor is the slow-machine headroom of wall-clock limits: NEBULA_TEST_SLOW (set by scripts/test.mjs for a full run, default 1).
func slowFactor() time.Duration {
	if n, err := strconv.Atoi(os.Getenv("NEBULA_TEST_SLOW")); err == nil && n > 1 {
		return time.Duration(n)
	}
	return 1
}
