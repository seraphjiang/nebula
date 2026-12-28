//go:build workflowfault

package workflow

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/query"
)

// Chaos cases of docs/WORKFLOWS.md 8.1 that apply to the inproc executor (X41.7). Run with:
//   go test -race -tags workflowfault ./core/server/workflow
// Every case runs against the inproc and the process executor. C8 (restart) is TestRestartFailsRunsInProgress and
// TestProcessWorkerDiesWithTheServer; C9 (fork bomb, descriptor and memory exhaustion) applies to the process executor only.

const oneQuery = `[{"id":"%s","type":"query","datasource":"d","language":"promql","query":"up"}]`

func chaosDef(e *env, ctx context.Context, id, stepID string, extra string) {
	e.create(ctx, []byte(fmt.Sprintf(`{"format":1,"id":%q,"title":"C","run":{"as":{"kind":"user"},"maxRuntimeMs":30000%s},"steps":%s}`, id, extra, fmt.Sprintf(oneQuery, stepID))))
}

// probe measures the control plane's answer time while a fault is injected: a stuck worker must never slow the server down (C1..C7).
type probe struct {
	srv  *httptest.Server
	stop chan struct{}
	done chan struct{}
	mu   sync.Mutex
	lat  []time.Duration
}

func newProbe(e *env) *probe {
	ctx := sess("A", "alice")
	p := &probe{stop: make(chan struct{}), done: make(chan struct{})}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := e.s.ListRuns(ctx, "", "", time.Time{}, 20, ""); err != nil {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	go func() {
		defer close(p.done)
		tk := time.NewTicker(100 * time.Millisecond)
		defer tk.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-tk.C:
				t0 := time.Now()
				if r, err := http.Get(p.srv.URL); err == nil {
					r.Body.Close()
				}
				p.mu.Lock()
				p.lat = append(p.lat, time.Since(t0))
				p.mu.Unlock()
			}
		}
	}()
	return p
}

func (p *probe) finish(t *testing.T) {
	t.Helper()
	close(p.stop)
	<-p.done
	p.srv.Close()
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.lat) == 0 {
		return
	}
	sort.Slice(p.lat, func(i, j int) bool { return p.lat[i] < p.lat[j] })
	if p99 := p.lat[(len(p.lat)*99)/100]; p99 > 250*time.Millisecond {
		t.Errorf("control plane p99 %v under fault, want under 250ms", p99)
	}
}

// consistent: every run is terminal or queued, none is stuck half way, and no run holds a slot.
func consistent(t *testing.T, e *env) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		page, err := e.s.ListRuns(sess("A", "alice"), "", "", time.Time{}, 200, "")
		if err != nil {
			t.Fatal(err)
		}
		bad := ""
		for _, r := range page.Items {
			if !Terminal(r.State) && r.State != StateQueued {
				bad = r.ID + " " + r.State
			}
		}
		e.s.mu.Lock()
		active := e.s.nrun
		e.s.mu.Unlock()
		if bad == "" && active == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("inconsistent: run %q, %d slots held", bad, active)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func settle(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+4 {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines leaked: %d before, %d after", before, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// eachExecutor runs a chaos case once per executor class (WORKFLOWS 8.1: each case runs at every executor class that exists).
func eachExecutor(t *testing.T, f func(t *testing.T, opts ...envOpt)) {
	t.Run("inproc", func(t *testing.T) { f(t) })
	t.Run("process", func(t *testing.T) { f(t, withProcess(t)) })
}

func TestChaosC1WorkerDiesDuringAQuery(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		chaosDef(e, ctx, "dies", "qdie", "")
		chaosDef(e, ctx, "fine", "qfine", "")
		before := runtime.NumGoroutine()
		defer SetFault("query.begin", func(id string) Fault {
			if id == "qdie" {
				return Fault{Kind: FaultDie}
			}
			return Fault{}
		})()
		p := newProbe(e)
		r := e.runWait(ctx, "dies", nil)
		ok := e.runWait(ctx, "fine", nil)
		p.finish(t)
		if r.State != StateFailed || r.Error == nil || r.Error.Class != ClassExecutorLost {
			t.Fatalf("dying worker: %s %+v", r.State, r.Error)
		}
		if ok.State != StateSucceeded {
			t.Fatalf("another run was affected: %s %+v", ok.State, ok.Error)
		}
		consistent(t, e)
		settle(t, before)
	})
}

func TestChaosC2DieAfterTheWriteWasAccepted(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		writeWF(e, ctx, "wr")
		n := 0
		var mu sync.Mutex
		remove := SetFault("write.accepted", func(id string) Fault {
			mu.Lock()
			defer mu.Unlock()
			n++
			if n == 1 {
				return Fault{Kind: FaultDie}
			}
			return Fault{}
		})
		defer remove()
		r1 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"})
		if r1.State != StateFailed || r1.Error.Class != ClassExecutorLost || e.be.writeCount() != 1 {
			t.Fatalf("first: %s %+v writes %d", r1.State, r1.Error, e.be.writeCount())
		}
		// the retry of the same run writes nothing a second time
		r2 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"})
		if r2.State != StateSucceeded || e.be.writeCount() != 1 {
			t.Fatalf("retry: %s %+v writes %d", r2.State, r2.Error, e.be.writeCount())
		}
		// a payload that differs under the same key is a conflict
		e.be.queryFn = func(context.Context, query.Request) (*query.Result, error) {
			return &query.Result{Frames: []connector.Frame{series("v", 7)}}, nil
		}
		if r3 := e.runWait(ctx, "wr", map[string]any{"batch": "b1"}); r3.Error == nil || r3.Error.Class != ClassConflict {
			t.Fatalf("mismatch: %s %+v", r3.State, r3.Error)
		}
		consistent(t, e)
	})
}

func TestChaosC3MemoryAccountingTrips(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		chaosDef(e, ctx, "oom", "qoom", "")
		defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultOOM} })()
		r := e.runWait(ctx, "oom", nil)
		if r.State != StateLimitExceeded && (r.Error == nil || r.Error.Class != ClassLimit) {
			t.Fatalf("%s %+v", r.State, r.Error)
		}
		consistent(t, e)
	})
}

func TestChaosC4SpinningStepIsStoppedByItsTimeout(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		e.create(ctx, []byte(`{"format":1,"id":"spin","title":"S","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"qspin","type":"query","datasource":"d","language":"promql","query":"up","timeoutMs":200}]}`))
		before := runtime.NumGoroutine()
		defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultSpin} })()
		p := newProbe(e)
		start := time.Now()
		r := e.runWait(ctx, "spin", nil)
		p.finish(t)
		if r.Error == nil || r.Error.Class != ClassTimeout {
			t.Fatalf("%s %+v", r.State, r.Error)
		}
		if time.Since(start) > 3*time.Second {
			t.Fatalf("took %v", time.Since(start))
		}
		consistent(t, e)
		settle(t, before)
	})
}

func TestChaosC5StalledWorkerIsLostAfterThreeBeats(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		chaosDef(e, ctx, "stall", "qstall", "")
		before := runtime.NumGoroutine()
		defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultStall} })()
		t0 := time.Now()
		r := e.runWait(ctx, "stall", nil)
		if r.Error == nil || r.Error.Class != ClassExecutorLost {
			t.Fatalf("%s %+v", r.State, r.Error)
		}
		if d := time.Since(t0); d > 2*time.Second {
			t.Fatalf("lost after %v with a 20 ms heartbeat", d)
		}
		consistent(t, e)
		settle(t, before)
	})
}

func TestChaosC6HugeMessageIsRefusedAndTheWorkerKilled(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		e.setLimits(func(l *Limits) { l.MaxMessageBytes = 64 << 10 })
		writeWF(e, ctx, "wr")
		defer SetFault("write.accepted", func(id string) Fault { return Fault{} })()
		defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultHuge, N: 1 << 20} })()
		r := e.runWait(ctx, "wr", map[string]any{"batch": "b"})
		if r.State == StateSucceeded || e.be.writeCount() != 0 {
			t.Fatalf("%s %+v writes %d", r.State, r.Error, e.be.writeCount())
		}
		consistent(t, e)
	})
}

func TestChaosC7GarbageReplayAndForeignFramesAreRejected(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		e.setLimits(func(l *Limits) { l.MaxViolations = 3 })
		chaosDef(e, ctx, "garb", "qgarb", "")
		chaosDef(e, ctx, "fine", "qfine", "")
		defer SetFault("step.started", func(id string) Fault {
			if id == "qgarb" {
				return Fault{Kind: FaultGarbage}
			}
			return Fault{}
		})()
		r := e.runWait(ctx, "garb", nil)
		if r.State != StateFailed {
			t.Fatalf("a worker that sends garbage must be stopped: %s %+v", r.State, r.Error)
		}
		if ok := e.runWait(ctx, "fine", nil); ok.State != StateSucceeded {
			t.Fatalf("%s %+v", ok.State, ok.Error)
		}
		consistent(t, e)
	})
}

func TestChaosC10CancelStorm(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		e.setLimits(func(l *Limits) {
			l.MaxConcurrent = 64
			l.MaxPerTenant = 64
			l.MaxPerStarter = 64
			l.MaxQueued = 500
			l.RunsPerDay = 100000
		})
		gate := make(chan struct{})
		defer close(gate)
		e.be.queryFn = blockOn(gate)
		chaosDef(e, ctx, "storm", "q", "")
		before := runtime.NumGoroutine()
		var ids []string
		for i := 0; i < 80; i++ {
			r, _, err := e.s.Start(ctx, StartRequest{Workflow: "storm"})
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, r.ID)
		}
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = e.s.Cancel(ctx, id) }()
		}
		wg.Wait()
		for _, id := range ids {
			if r := e.waitTerminal(ctx, id); r.State != StateCancelled {
				t.Fatalf("%s: %s %+v", id, r.State, r.Error)
			}
		}
		consistent(t, e)
		settle(t, before)
	})
}

func TestChaosC11QuotaHoldsUnderLoad(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		e.setLimits(func(l *Limits) { l.MaxPerTenant = 4; l.MaxPerStarter = 4; l.MaxQueued = 10; l.RunsPerDay = 100000 })
		gate := make(chan struct{})
		e.be.queryFn = blockOn(gate)
		chaosDef(e, ctx, "load", "q", "")
		refused := 0
		for i := 0; i < 30; i++ {
			if _, _, err := e.s.Start(ctx, StartRequest{Workflow: "load"}); err != nil {
				refused++
			}
		}
		e.s.mu.Lock()
		active := e.s.nrun
		e.s.mu.Unlock()
		if active > 4 || refused < 10 {
			t.Fatalf("active %d (max 4), refused %d (want at least 10)", active, refused)
		}
		close(gate)
		consistent(t, e)
	})
}

func TestChaosC12SlowDatasourceStopsAtTheTimeoutAndRetryCap(t *testing.T) {
	eachExecutor(t, func(t *testing.T, opts ...envOpt) {
		e := newEnv(t, opts...)
		ctx := sess("A", "alice")
		var mu sync.Mutex
		calls := 0
		e.be.queryFn = func(c context.Context, r query.Request) (*query.Result, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			<-c.Done()
			return nil, c.Err()
		}
		e.create(ctx, []byte(`{"format":1,"id":"slow","title":"S","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"q","type":"query","datasource":"d","language":"promql","query":"up","timeoutMs":100,"retry":{"attempts":3,"backoff":{"kind":"fixed","initialMs":100},"on":["timeout"]}}]}`))
		before := runtime.NumGoroutine()
		r := e.runWait(ctx, "slow", nil)
		if r.State == StateSucceeded || r.Error == nil || r.Error.Class != ClassTimeout {
			t.Fatalf("%s %+v", r.State, r.Error)
		}
		mu.Lock()
		n := calls
		mu.Unlock()
		if n != 3 {
			t.Fatalf("%d attempts, want 3 (one try and two retries)", n)
		}
		consistent(t, e)
		settle(t, before)
	})
}

// ---- C9: what a worker process can do to the host (process executor only) ----

func fileCount(dir string) int { ents, _ := os.ReadDir(dir); return len(ents) }

func helperProcs() int {
	n := 0
	dirs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, d := range dirs {
		b, _ := os.ReadFile(d)
		if strings.Contains(string(b), "workflow-sleep") {
			if st, _ := os.ReadFile(filepath.Dir(d) + "/stat"); !strings.Contains(string(st), ") Z ") {
				n++
			}
		}
	}
	return n
}

// 5000 fork attempts: the process limit of the worker's user namespace (256) stops them, the worker exits 9 if it did not.
func TestChaosC9ForkedHelpersDieWithTheirWorker(t *testing.T) {
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	e.create(ctx, []byte(`{"format":1,"id":"fork","title":"F","run":{"as":{"kind":"user"},"maxRuntimeMs":30000},"steps":[{"id":"qf","type":"query","datasource":"d","language":"promql","query":"up","timeoutMs":300}]}`))
	defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultFork, N: 5000} })()
	// the most helpers alive at any time: the process cap (256 including the worker's own threads) must hold
	var peak atomic.Int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
				if n := int64(helperProcs()); n > peak.Load() {
					peak.Store(n)
				}
			}
		}
	}()
	p := newProbe(e)
	r := e.runWait(ctx, "fork", nil)
	p.finish(t)
	close(stop)
	<-done
	// Two outcomes are both safe: the step timeout fires while the worker spins (timeout), or the fork pressure at the cap takes the
	// worker's own runtime down first (executor_lost). A worker that passed the cap exits 9, also executor_lost, so the peak count
	// below is what proves the cap.
	if r.State == StateSucceeded || r.Error == nil || (r.Error.Class != ClassTimeout && r.Error.Class != ClassExecutorLost) {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if peak.Load() > 300 {
		t.Fatalf("%d helper processes alive at once; the cap is 256 per worker", peak.Load())
	}
	waitFor(t, "helper processes of the worker gone", func() bool { return helperProcs() == 0 })
	consistent(t, e)
}

func TestChaosC9DescriptorExhaustionStaysInsideTheWorker(t *testing.T) {
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	chaosDef(e, ctx, "fds", "qfd", "")
	before := fileCount("/proc/self/fd")
	defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultFDs} })()
	r := e.runWait(ctx, "fds", nil)
	if r.State != StateSucceeded { // the worker's own limit (64) stopped the opening, so it exits normally; 9 would mean the limit did not hold
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	consistent(t, e)
	if after := fileCount("/proc/self/fd"); after > before+8 {
		t.Fatalf("the server holds %d descriptors, had %d", after, before)
	}
}

func TestChaosC9RealMemoryExhaustionKillsOnlyTheWorker(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector reserves too much address space for an address space limit; run without -race")
	}
	e := newEnv(t, withProcess(t))
	ctx := sess("A", "alice")
	chaosDef(e, ctx, "alloc", "qal", "")
	chaosDef(e, ctx, "fine", "qfine", "")
	defer SetFault("query.begin", func(id string) Fault {
		if id == "qal" {
			return Fault{Kind: FaultAlloc, N: 16 << 30}
		}
		return Fault{}
	})()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	before := ms.HeapSys
	r := e.runWait(ctx, "alloc", nil)
	if r.State != StateFailed || r.Error == nil || r.Error.Class != ClassExecutorLost {
		t.Fatalf("%s %+v", r.State, r.Error)
	}
	if ok := e.runWait(ctx, "fine", nil); ok.State != StateSucceeded {
		t.Fatalf("%s %+v", ok.State, ok.Error)
	}
	runtime.ReadMemStats(&ms)
	if ms.HeapSys > before+512<<20 {
		t.Fatalf("the server's heap grew from %d to %d", before, ms.HeapSys)
	}
	consistent(t, e)
}

// R66-01, R67-01, R67-02: with the confinement in place a worker cannot open, truncate, chmod, retime, label, rename or remove the
// server's database and vault key, read its memory, or connect to a unix socket; the files are byte for byte what they were.
func TestChaosC9WorkerCannotReachTheServersFiles(t *testing.T) {
	p := testProcess(t, ProcessConfig{TempRoot: t.TempDir()})
	if iso := p.Isolation(); !iso[IsoNoFilesystem] || !iso[IsoNoFileMetadata] {
		t.Skipf("this kernel lacks Landlock ABI 3 or seccomp (%v): the process executor refuses to start at standard here", iso)
	}
	if len(p.Startup("standard")) > 0 {
		p.cfg.AllowWeak = true // user namespaces may be off while Landlock is on
	}
	data := t.TempDir()
	db, key, sock := filepath.Join(data, "workflow.db"), filepath.Join(data, "vault.key"), filepath.Join(data, "s.sock")
	for _, f := range []string{db, key} {
		if err := os.WriteFile(f, []byte("secret"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for _, f := range []string{db, key} {
		_ = os.Chtimes(f, old, old)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	snap := func() string {
		var b strings.Builder
		for _, f := range []string{db, key} {
			st, err := os.Stat(f)
			if err != nil {
				return "missing " + f
			}
			body, _ := os.ReadFile(f)
			fmt.Fprintf(&b, "%s %d %v %d %s\n", f, st.Size(), st.Mode(), st.ModTime().Unix(), body)
		}
		return b.String()
	}
	before := snap()
	pid := os.Getpid()
	paths := []string{db, key, data, fmt.Sprintf("/proc/%d/mem", pid), fmt.Sprintf("/proc/%d/environ", pid), "/proc/self/environ", "/etc/passwd", "/proc/self/mem"}
	e := newEnv(t, withExec(p), func(o *Options, e *env) { e.lim.Heartbeat = 200 * time.Millisecond })
	ctx := sess("A", "alice")
	chaosDef(e, ctx, "fs", "qfs", "")
	defer SetFault("query.begin", func(id string) Fault { return Fault{Kind: FaultOpenFiles, Paths: paths, Socks: []string{sock}} })()
	r := e.runWait(ctx, "fs", nil)
	if r.State != StateSucceeded {
		t.Fatalf("an operation succeeded (worker exit 77 files, 79 socket) or the private temp dir was not usable (78): %s %+v", r.State, r.Error)
	}
	if after := snap(); after != before {
		t.Fatalf("the server's files changed:\nbefore %s\nafter %s", before, after)
	}
	consistent(t, e)
}
