package workflow

import (
	"context"
	"sync"
	"time"
)

// InProc is the in process executor class: the step runner in a goroutine behind the RPC contract, with a panic fence, never on the
// server's request path or main goroutine. It is the weakest class (WORKFLOWS 7.1): Go cannot kill a goroutine or cap its heap, so it
// limits itself to built in step kinds whose data is capped before it is held (frames over the row cap are refused, memory is
// accounted per run), and a worker that ignores cancellation is fenced (the control plane closes its session and drops its messages)
// rather than killed. The process executor (X41.2b) is the production default at `standard` and above; the effective isolation is
// visible in the status API.
type InProc struct{}

// NewInProc returns the in process executor.
func NewInProc() *InProc { return &InProc{} }

func (*InProc) Class() string { return "inproc" }

// Isolation lists what separates the worker from the server: nothing but a goroutine and the RPC boundary.
func (*InProc) Isolation() map[string]bool {
	return map[string]bool{"separateProcess": false, "dedicatedUser": false, "rlimits": false, "noNetwork": false, "seccomp": false, "rpcOnlyDataAccess": true, "panicFence": true}
}

type inprocHandle struct {
	cancel   context.CancelFunc
	kill     chan struct{}
	done     chan struct{}
	killOnce sync.Once
	fenced   bool
	mu       sync.Mutex
}

func (h *inprocHandle) Done() <-chan struct{} { return h.done }

func (h *inprocHandle) Cancel(grace time.Duration) {
	h.cancel()
	if grace <= 0 {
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

func (h *inprocHandle) Kill() error {
	h.killOnce.Do(func() {
		h.mu.Lock()
		h.fenced = true
		h.mu.Unlock()
		h.cancel()
		close(h.kill)
	})
	return nil
}

func (h *inprocHandle) isFenced() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.fenced }

type fencedConn struct {
	h    *inprocHandle
	conn Conn
}

func (f fencedConn) Call(ctx context.Context, m Message) (Reply, error) {
	if f.h.isFenced() {
		return Reply{}, ErrFenced
	}
	return f.conn.Call(ctx, m)
}

// Start launches the worker. The worker's lifetime does not depend on the request that started the run.
func (*InProc) Start(ctx context.Context, env RunEnvelope, conn Conn) (Handle, error) {
	wctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &inprocHandle{cancel: cancel, kill: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(h.done)
		defer cancel()
		defer func() { _ = recover() }() // the panic fence: a worker panic ends this worker only, the control plane sees executor_lost
		runWorker(wctx, env, fencedConn{h: h, conn: conn}, h.kill)
	}()
	return h, nil
}
