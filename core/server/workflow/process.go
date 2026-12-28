package workflow

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// The process executor (X41.2b, WORKFLOWS 7.1 and 7.1a): the same step runner as inproc, in a child process of the same binary
// (subcommand `workflow-worker`), behind the same RPC contract. The wire is two pipes (the child's descriptors 3 and 4) carrying one
// JSON document per line; stdin, stdout and stderr are /dev/null. What the child gets: the run envelope (definition, parameters,
// limits and the run credential, which is a random string bound to run and attempt) and nothing else. No environment variable of the
// server, no descriptor, no token, no session, no principal and no scope: every query, write and action is a call back to the control
// plane, which authorizes it as the run's identity. The child can therefore never hold an admin or agent scope, whatever it does.
//
// Kill is a SIGKILL to the whole process group (a new session; with namespaces the child is also the init of its own pid namespace).
// The child dies with the server (parent death signal, and it exits on end of file of its pipe), so a server restart leaves no worker.

// Frame kinds on the pipes.
const (
	frameEnvelope = "env"    // parent to child, first and only once
	frameCall     = "call"   // child to parent
	frameReply    = "reply"  // parent to child
	frameCancel   = "cancel" // parent to child
)

type procFrame struct {
	T     string       `json:"t"`
	ID    uint64       `json:"id,omitempty"`
	Env   *RunEnvelope `json:"env,omitempty"`
	Msg   *Message     `json:"msg,omitempty"`
	Reply *Reply       `json:"reply,omitempty"`
}

// readFrame reads one line of at most max bytes; a longer line is an error and the caller ends the worker.
func readFrame(r *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		part, err := r.ReadSlice('\n')
		buf = append(buf, part...)
		if len(buf) > max {
			return nil, errFrameTooBig
		}
		switch {
		case err == nil:
			return bytes.TrimRight(buf, "\r\n"), nil
		case errors.Is(err, bufio.ErrBufferFull):
		default:
			return nil, err
		}
	}
}

var errFrameTooBig = errors.New("workflow: worker frame too large")

// Isolation element names, as the status API shows them.
const (
	IsoSeparateProcess = "separateProcess"
	IsoRlimits         = "rlimits"
	IsoNoNetwork       = "noNetwork"
	IsoPidNamespace    = "pidNamespace"
	IsoUserNamespace   = "userNamespace"
	IsoCleanEnv        = "cleanEnv"
	IsoNoInheritedFds  = "noInheritedFds"
	IsoPrivateTemp     = "privateTemp"
	IsoDeathSignal     = "deathSignal"
	IsoDedicatedUser   = "dedicatedUser"
	IsoSeccomp         = "seccomp"
	IsoRPCOnly         = "rpcOnlyDataAccess"
)

// requiredIsolation is what a security level demands before a worker may start (WORKFLOWS 7.1a). Seccomp and a dedicated uid are
// not built yet (they need privileges or a filter table this build does not carry), so `hardened` refuses to run workers at all
// until they are: failing closed is the point.
func requiredIsolation(level string) []string {
	base := []string{IsoSeparateProcess, IsoRlimits, IsoCleanEnv, IsoNoInheritedFds, IsoDeathSignal, IsoRPCOnly}
	switch level {
	case "open":
		return base
	case "hardened":
		return append(base, IsoNoNetwork, IsoPidNamespace, IsoUserNamespace, IsoPrivateTemp, IsoDedicatedUser, IsoSeccomp)
	}
	return append(base, IsoNoNetwork, IsoPidNamespace, IsoUserNamespace, IsoPrivateTemp)
}

// ProcessConfig configures the process executor.
type ProcessConfig struct {
	// Command is the worker command line: the binary and its subcommand, for example {"/usr/bin/nebula", "workflow-worker"}.
	Command []string
	// Level returns the security level of the tenant (nil: standard).
	Level func(tenantID string) string
	// AllowWeak lets a run start when the isolation of the level is not available (an operator decision, logged loudly on every
	// start). Off by default: the run then fails with `unavailable` and never falls back to inproc.
	AllowWeak bool
	// MaxFrame is the largest line a worker may send (default 20 MiB).
	MaxFrame int
	// TempRoot holds the private directories of the workers (default the system temp dir).
	TempRoot string
	Log      *slog.Logger
}

// Process is the separate process executor.
type Process struct {
	cfg ProcessConfig
	log *slog.Logger

	mu      sync.Mutex
	probed  time.Time
	iso     map[string]bool
	userns  bool
	pids    map[string]int // run id to worker pid, for the tests and the status view
	started atomic.Int64
}

// NewProcess returns the process executor. It does not start anything; the isolation check runs at the first start and is
// repeated at most once a minute (and on every start after a failed check).
func NewProcess(cfg ProcessConfig) (*Process, error) {
	if len(cfg.Command) == 0 || cfg.Command[0] == "" {
		return nil, errors.New("workflow: the process executor needs a worker command")
	}
	if !processSupported {
		return nil, errors.New("workflow: the process executor is only available on Linux")
	}
	if cfg.MaxFrame <= 0 {
		cfg.MaxFrame = 20 << 20
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Process{cfg: cfg, log: cfg.Log, pids: map[string]int{}}, nil
}

func (*Process) Class() string { return "process" }

// Isolation reports what separates the worker from the server, element by element.
func (p *Process) Isolation() map[string]bool {
	iso, _ := p.probe()
	out := map[string]bool{}
	for k, v := range iso {
		out[k] = v
	}
	return out
}

// probe starts a throwaway worker with the full isolation set to learn what this host allows (user namespaces may be disabled).
func (p *Process) probe() (map[string]bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.iso != nil && time.Since(p.probed) < time.Minute {
		return p.iso, p.userns
	}
	userns := probeNamespaces(p.cfg.Command)
	p.userns = userns
	p.probed = time.Now()
	p.iso = map[string]bool{
		IsoSeparateProcess: true, IsoRlimits: true, IsoCleanEnv: true, IsoNoInheritedFds: true, IsoPrivateTemp: true,
		IsoDeathSignal: true, IsoRPCOnly: true,
		IsoNoNetwork: userns, IsoPidNamespace: userns, IsoUserNamespace: userns,
		IsoDedicatedUser: false, IsoSeccomp: false,
	}
	return p.iso, userns
}

// check fails closed when the level needs more than this host gives.
func (p *Process) check(tenantID string) (userns bool, err error) {
	level := "standard"
	if p.cfg.Level != nil {
		if l := p.cfg.Level(tenantID); l != "" {
			level = l
		}
	}
	iso, userns := p.probe()
	var missing []string
	for _, k := range requiredIsolation(level) {
		if !iso[k] {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return userns, nil
	}
	if p.cfg.AllowWeak {
		p.log.Warn("workflow: the process executor starts a worker with weaker isolation than the security level requires (allowed by the operator)", "level", level, "missing", missing)
		return userns, nil
	}
	p.log.Error("workflow: the process executor refuses to start a worker: the isolation the security level requires is not available", "level", level, "missing", missing)
	return false, fmt.Errorf("workflow: worker isolation is not available (%v)", missing)
}

// PID returns the worker's process id for a run (tests and the operator view); 0 when there is none.
func (p *Process) PID(runID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pids[runID]
}

type procHandle struct {
	p       *Process
	runID   string
	cmd     *exec.Cmd
	out     *os.File // parent's write end (to the child)
	wmu     sync.Mutex
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	fenced  atomic.Bool
	killing sync.Once
	pid     int
}

func (h *procHandle) Done() <-chan struct{} { return h.done }

// Kill is the hard stop: the whole process group and, with namespaces, everything in the worker's pid namespace.
func (h *procHandle) Kill() error {
	h.killing.Do(func() {
		h.fenced.Store(true)
		h.cancel()
		killGroup(h.pid, h.cmd.Process)
	})
	return nil
}

func (h *procHandle) Cancel(grace time.Duration) {
	if h.fenced.Load() {
		return
	}
	if grace <= 0 || h.write(procFrame{T: frameCancel}) != nil {
		_ = h.Kill()
		return
	}
	go func() {
		t := time.NewTimer(grace)
		defer t.Stop()
		select {
		case <-h.done:
		case <-t.C:
			_ = h.Kill()
		}
	}()
}

func (h *procHandle) write(f procFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	h.wmu.Lock()
	defer h.wmu.Unlock()
	_ = h.out.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = h.out.Write(b)
	return err
}

const maxInFlightCalls = 64

// Start launches the worker for one run. It never blocks on the run.
func (p *Process) Start(ctx context.Context, env RunEnvelope, conn Conn) (Handle, error) {
	userns, err := p.check(env.Tenant)
	if err != nil {
		return nil, err
	}
	env.Faults = faultPlan(env.Definition)
	tmp, err := os.MkdirTemp(p.cfg.TempRoot, "nebula-wf-")
	if err != nil {
		return nil, err
	}
	toChildR, toChildW, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	fromChildR, fromChildW, err := os.Pipe()
	if err != nil {
		_ = toChildR.Close()
		_ = toChildW.Close()
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	mem := env.Limits.MemoryBytes
	cmd := exec.Command(p.cfg.Command[0], p.cfg.Command[1:]...)
	cmd.Env = []string{"TMPDIR=" + tmp, "HOME=" + tmp, "GOMAXPROCS=2", "GOMEMLIMIT=" + strconv.FormatInt(max(mem, 64<<20), 10), "GOGC=50"}
	cmd.Dir = tmp
	cmd.ExtraFiles = []*os.File{toChildR, fromChildW} // descriptors 3 and 4 of the child; nothing else is inherited
	cmd.SysProcAttr = workerSysProcAttr(userns)

	hctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &procHandle{p: p, runID: env.RunID, cmd: cmd, out: toChildW, done: make(chan struct{}), ctx: hctx, cancel: cancel}
	started := make(chan error, 1)
	// The goroutine that starts the child stays on its thread until the child is gone: the parent death signal is tied to the
	// thread that created the process, so the thread must not exit while the worker lives.
	go func() {
		runtime.LockOSThread()
		defer close(h.done)
		defer cancel()
		if err := cmd.Start(); err != nil {
			started <- err
			_ = toChildR.Close()
			_ = fromChildW.Close()
			_ = toChildW.Close()
			_ = fromChildR.Close()
			_ = os.RemoveAll(tmp)
			return
		}
		h.pid = cmd.Process.Pid
		_ = toChildR.Close()
		_ = fromChildW.Close()
		p.mu.Lock()
		p.pids[env.RunID] = h.pid
		p.mu.Unlock()
		p.started.Add(1)
		started <- nil
		_ = cmd.Wait()
		// whatever the worker left behind dies with it
		killGroup(h.pid, nil)
		h.fenced.Store(true)
		_ = toChildW.Close()
		_ = fromChildR.Close()
		_ = os.RemoveAll(tmp)
		p.mu.Lock()
		delete(p.pids, env.RunID)
		p.mu.Unlock()
	}()
	if err := <-started; err != nil {
		cancel()
		return nil, err
	}
	if err := h.write(procFrame{T: frameEnvelope, Env: &env}); err != nil {
		_ = h.Kill()
		return nil, err
	}
	go h.serve(bufio.NewReaderSize(fromChildR, 64<<10), conn)
	return h, nil
}

// serve answers the worker's calls. Calls run concurrently (parallel branches), bounded; a worker that floods is stopped.
func (h *procHandle) serve(r *bufio.Reader, conn Conn) {
	sem := make(chan struct{}, maxInFlightCalls)
	for {
		line, err := readFrame(r, h.p.cfg.MaxFrame)
		if err != nil {
			if errors.Is(err, errFrameTooBig) {
				h.p.log.Warn("workflow: a worker sent an oversized frame and was stopped", "run", h.runID)
				_ = h.Kill()
			}
			return
		}
		var f procFrame
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil || f.T != frameCall || f.Msg == nil || f.ID == 0 {
			h.p.log.Warn("workflow: a worker sent a malformed frame and was stopped", "run", h.runID)
			_ = h.Kill()
			return
		}
		if h.fenced.Load() {
			return
		}
		select { // backpressure: past the bound the pipe fills and the worker waits; a flood never turns into refusals of honest parallel steps
		case sem <- struct{}{}:
		case <-h.ctx.Done():
			return
		}
		go func(f procFrame) {
			defer func() { <-sem }()
			var rep Reply
			func() {
				defer func() {
					if p := recover(); p != nil {
						rep = refuse(ClassInternal, "internal", "The run failed unexpectedly.")
					}
				}()
				var err error
				rep, err = conn.Call(h.ctx, *f.Msg)
				if err != nil {
					rep = refuse(ClassUnavailable, "closed", "The control plane closed this session.")
				}
			}()
			if h.fenced.Load() {
				return
			}
			if err := h.write(procFrame{T: frameReply, ID: f.ID, Reply: &rep}); err != nil {
				_ = h.Kill()
			}
		}(f)
	}
}
