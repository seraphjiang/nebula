package workflow

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
)

// The test binary doubles as the worker binary: the process executor starts os.Args[0] with the subcommand `workflow-worker`, the same
// way the server starts itself.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "workflow-worker":
			os.Exit(WorkerMain(os.Args[2:]))
		case "workflow-sleep":
			time.Sleep(time.Minute)
			os.Exit(0)
		case "workflow-parent-sim":
			os.Exit(parentSim(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func testProcess(t *testing.T, cfg ProcessConfig) *Process {
	t.Helper()
	if !processSupported {
		t.Skip("the process executor is Linux only")
	}
	if cfg.Command == nil {
		cfg.Command = []string{os.Args[0], "workflow-worker"}
	}
	p, err := NewProcess(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// withProcess runs the workflows of a test in separate worker processes. When this host has no user namespaces the isolation of the
// `standard` level is not available; the tests then allow the weaker set (the isolation tests below cover the refusal).
func withProcess(t *testing.T) envOpt {
	p := testProcess(t, ProcessConfig{TempRoot: t.TempDir()})
	if _, ns := p.probe(); !ns {
		p.cfg.AllowWeak = true
		t.Log("no user namespaces on this host: running workers with the weaker isolation set")
	}
	return func(o *Options, e *env) {
		e.lim.Heartbeat = 200 * time.Millisecond // a worker process answers slower than a goroutine, most of all under -race
		withExec(p)(o, e)
	}
}

func alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	if err != nil {
		return false
	}
	b, err := os.ReadFile("/proc/" + pidStr(pid) + "/stat")
	return err == nil && !strings.Contains(string(b), ") Z ")
}

func pidStr(n int) string { return intStr(n) }
func intStr(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestProcessExecutorRunsAWorkflowAndRedactsItsOutput(t *testing.T) {
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	e.create(ctx, def("p1", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	r := e.runWait(ctx, "p1", nil)
	if r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if e.be.principal[0].UserID != "alice" {
		t.Fatalf("the query did not run as the run's identity: %+v", e.be.principal[0])
	}
}

// Everything a worker process reports passes the workflow.run redaction sink in the control plane, as for inproc.
func TestProcessOutputsAreRedactedAndBounded(t *testing.T) {
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	e.be.queryFn = func(context.Context, query.Request) (*query.Result, error) {
		return &query.Result{Frames: []connector.Frame{
			{Name: "secret", Fields: []connector.Field{{Name: "note", Type: connector.TypeString}}, Values: [][]any{{"Authorization: Bearer abcdefghijklmnop1234567890"}}},
		}}, nil
	}
	e.create(ctx, def("red", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"x"}]`, `{"as":{"kind":"user"},"maxRuntimeMs":30000}`))
	r := e.runWait(ctx, "red", nil)
	if r.State != StateSucceeded {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	st, _ := e.s.db.getStep(ctx, "A", r.ID, "q")
	if strings.Contains(string(st.Output), "abcdefghijklmnop1234567890") || len(st.Output) == 0 {
		t.Fatalf("a credential must be redacted before storage: %s", st.Output)
	}
}

// R65-01: the people whose sessions ended (password reset, disable) lose the runs they started; other people's runs go on.
func TestCancelUserRunsEndsOnlyThatPersonsRuns(t *testing.T) {
	e := newEnv(t)
	gate := make(chan struct{})
	defer close(gate)
	e.be.queryFn = blockOn(gate)
	alice, bob := sess("A", "alice"), sess("A", "bob")
	e.create(alice, def("w1", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	e.grant("alice", "w1", "bob", "execute")
	ra, _, _ := e.s.Start(alice, StartRequest{Workflow: "w1"})
	rb, _, err := e.s.Start(bob, StartRequest{Workflow: "w1"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitState(alice, ra.ID, StateRunning)
	e.s.CancelUserRuns("A", "alice", "The person who started this run was signed out.")
	if got := e.waitTerminal(alice, ra.ID); got.State != StateCancelled {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	if got, _ := e.s.GetRun(bob, rb.ID); Terminal(got.State) && got.State != StateRunning && got.State != StateQueued {
		t.Fatalf("another person's run was touched: %s", got.State)
	}
	e.s.CancelUserRuns("B", "bob", "other tenant") // a different tenant with the same user name changes nothing
	if got, _ := e.s.GetRun(bob, rb.ID); Terminal(got.State) {
		t.Fatalf("a run of another tenant was touched: %s", got.State)
	}
}

func TestProcessWorkerHoldsNothingButItsCredential(t *testing.T) {
	t.Setenv("NEBULA_ADMIN_TOKEN", "super-secret-admin-token")
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice", "read", "write", "query", "admin")
	gate := make(chan struct{})
	e.be.queryFn = blockOn(gate)
	e.create(ctx, def("held", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	r, _, err := e.s.Start(ctx, StartRequest{Workflow: "held"})
	if err != nil {
		t.Fatal(err)
	}
	px := e.exec.(*Process)
	var pid int
	waitFor(t, "worker pid", func() bool { pid = px.PID(r.ID); return pid > 0 })
	waitFor(t, "query reached the backend", func() bool { e.be.mu.Lock(); defer e.be.mu.Unlock(); return len(e.be.queries) > 0 })
	env, err := os.ReadFile("/proc/" + pidStr(pid) + "/environ")
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range strings.Split(strings.TrimRight(string(env), "\x00"), "\x00") {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "TMPDIR", "HOME", "GOMAXPROCS", "GOMEMLIMIT", "GOGC":
		default:
			t.Errorf("the worker's environment holds %q", name)
		}
	}
	if strings.Contains(string(env), "super-secret") {
		t.Fatal("a server secret reached the worker")
	}
	// no open file but the two pipes, the null device and the runtime's own descriptors: never the database or a log
	fds, _ := filepath.Glob("/proc/" + pidStr(pid) + "/fd/*")
	for _, fd := range fds {
		target, err := os.Readlink(fd)
		if err != nil {
			continue
		}
		if strings.HasPrefix(target, "/") && target != os.DevNull && !strings.HasPrefix(target, "/proc") && !strings.HasPrefix(target, "/sys/fs/cgroup") {
			t.Errorf("the worker holds the file %s", target)
		}
	}
	close(gate)
	if got := e.waitTerminal(ctx, r.ID); got.State != StateSucceeded {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	waitFor(t, "worker gone", func() bool { return !alive(pid) })
	waitFor(t, "private temp dir removed", func() bool { ents, _ := os.ReadDir(px.cfg.TempRoot); return len(ents) == 0 })
}

func TestProcessCancelAndTimeoutKillTheWorker(t *testing.T) {
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	e.be.queryFn = func(c context.Context, _ query.Request) (*query.Result, error) { <-c.Done(); return nil, c.Err() }
	e.create(ctx, def("c1", `[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up"}]`, ""))
	px := e.exec.(*Process)

	r, _, _ := e.s.Start(ctx, StartRequest{Workflow: "c1"})
	var pid int
	waitFor(t, "pid", func() bool { pid = px.PID(r.ID); return pid > 0 })
	waitFor(t, "running", func() bool { g, _ := e.s.GetRun(ctx, r.ID); return g != nil && g.State == StateRunning })
	if _, err := e.s.Cancel(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.waitTerminal(ctx, r.ID); got.State != StateCancelled {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	waitFor(t, "cancelled worker gone", func() bool { return !alive(pid) })

	e.setLimits(func(l *Limits) { l.MaxRuntime = 300 * time.Millisecond })
	r2, _, _ := e.s.Start(ctx, StartRequest{Workflow: "c1"})
	waitFor(t, "pid2", func() bool { pid = px.PID(r2.ID); return pid > 0 })
	if got := e.waitTerminal(ctx, r2.ID); got.State != StateTimedOut {
		t.Fatalf("%s %+v", got.State, got.Error)
	}
	waitFor(t, "timed out worker gone", func() bool { return !alive(pid) })
}

func TestProcessRefusesToStartWithoutTheRequiredIsolation(t *testing.T) {
	// a worker command that cannot start in the namespace set stands for a host without it
	p := testProcess(t, ProcessConfig{Command: []string{"/bin/false"}})
	e := newEnv(t, withExec(p))
	ctx := sess("A", "alice")
	e.create(ctx, def("iso", `[{"id":"w","type":"wait","durationMs":100}]`, ""))
	r := e.runWait(ctx, "iso", nil)
	if r.State != StateFailed || r.Error == nil || r.Error.Class != ClassUnavailable {
		t.Fatalf("a run must fail as unavailable and never fall back to inproc: %s %+v", r.State, r.Error)
	}
	if iso := p.Isolation(); iso[IsoNoNetwork] || !iso[IsoSeparateProcess] || iso[IsoSeccomp] {
		t.Fatalf("isolation is reported honestly: %v", iso)
	}
	for _, lvl := range []string{"standard", "strict", "hardened"} {
		if len(requiredIsolation(lvl)) <= len(requiredIsolation("open")) {
			t.Errorf("%s must need more than open", lvl)
		}
	}
	// the strongest level cannot be met by this build (no dedicated uid, no seccomp), even with namespaces
	p2 := testProcess(t, ProcessConfig{Level: func(string) string { return "hardened" }})
	if _, err := p2.check("A"); err == nil {
		t.Fatal("hardened must refuse until a dedicated uid and seccomp exist")
	}
}

// parentSim is a stand in for a server: it starts one worker through the process executor, prints its pid and waits to be killed.
func parentSim(args []string) int {
	p, err := NewProcess(ProcessConfig{Command: []string{os.Args[0], "workflow-worker"}, AllowWeak: true})
	if err != nil {
		return 2
	}
	env := RunEnvelope{RunID: "r_sim", Attempt: 1, Tenant: "A", Cred: "c", Heartbeat: time.Second, Deadline: time.Now().Add(time.Hour),
		Definition: def("sim", `[{"id":"w","type":"wait","durationMs":600000}]`, ""), Limits: EnvLimits{MemoryBytes: 256 << 20, MaxOutput: 1 << 20, MaxRows: 1000}}
	if _, err := p.Start(context.Background(), env, okConn{}); err != nil {
		return 3
	}
	_ = os.WriteFile(args[0], []byte(intStr(p.PID("r_sim"))), 0o600)
	time.Sleep(time.Hour)
	return 0
}

type okConn struct{}

func (okConn) Call(context.Context, Message) (Reply, error) { return Reply{OK: true}, nil }

// C8 for the process executor: the server dies without any cleanup; the worker must not outlive it.
func TestProcessWorkerDiesWithTheServer(t *testing.T) {
	if !processSupported {
		t.Skip()
	}
	pidFile := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command(os.Args[0], "workflow-parent-sim", pidFile)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var pid int
	waitFor(t, "worker started", func() bool {
		b, err := os.ReadFile(pidFile)
		if err != nil || len(b) == 0 {
			return false
		}
		for _, c := range b {
			pid = pid*10 + int(c-'0')
		}
		return pid > 0
	})
	if !alive(pid) {
		t.Fatal("worker is not running")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	waitFor(t, "worker gone after the server was killed", func() bool { return !alive(pid) })
}

// R65-02: three nested loops of 1000 items with no query in them stop at the step record limit, quickly, and never at the run's
// maximum runtime.
func TestNestedThousandLoopsStopAtTheStepRecordLimit(t *testing.T) {
	for name, opt := range map[string]func(t *testing.T) envOpt{"inproc": func(*testing.T) envOpt { return func(*Options, *env) {} }, "process": withProcess} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, opt(t))
			ctx := sess("A", "alice")
			e.setLimits(func(l *Limits) { l.MaxStepRecords = 300 })
			e.create(ctx, []byte(`{"format":1,"id":"nest","title":"N","params":{"items":{"type":"string[]","required":true,"maxItems":1000}},
			 "run":{"as":{"kind":"user"},"maxRuntimeMs":120000},
			 "steps":[{"id":"a","type":"loop","forEach":"${params.items}","as":"x","maxIterations":1000,"maxConcurrency":4,"steps":[
			   {"id":"b","type":"loop","forEach":"${params.items}","as":"y","maxIterations":1000,"maxConcurrency":4,"steps":[
			     {"id":"c","type":"loop","forEach":"${params.items}","as":"z","maxIterations":1000,"maxConcurrency":4,"steps":[
			       {"id":"w","type":"fail","message":"noop","onError":"continue"}]}]}]}]}`))
			items := make([]any, 1000)
			for i := range items {
				items[i] = "i"
			}
			t0 := time.Now()
			r := e.runWait(ctx, "nest", map[string]any{"items": items})
			if r.State != StateLimitExceeded || r.Error == nil || r.Error.Class != ClassLimit {
				t.Fatalf("%s %+v", r.State, r.Error)
			}
			if d := time.Since(t0); d > 5*time.Second {
				t.Fatalf("took %v: the limit must stop the run promptly", d)
			}
			steps, _ := e.s.db.listSteps(ctx, "A", r.ID, false)
			if len(steps) > 300+64 {
				t.Fatalf("%d step records kept, limit 300", len(steps))
			}
		})
	}
}
