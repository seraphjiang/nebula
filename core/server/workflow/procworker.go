package workflow

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
)

// WorkerMain is the `workflow-worker` subcommand: the child side of the process executor. It reads the envelope from descriptor 3,
// applies its resource limits, runs the step runner with a connection that speaks to the control plane over descriptor 4, and exits
// when the run is over, the control plane closed the pipe (the server died) or it was cancelled and finished. It returns the exit code.
// selfBinary is this process's executable path, resolved before the filesystem rules are in force (the chaos build starts helpers
// from it).
var selfBinary string

func WorkerMain(args []string) int {
	selfBinary, _ = os.Executable()
	confine, seal, confined, sealed := false, false, false, false
	for _, a := range args {
		switch a {
		case "--probe":
			// the host probe: which confinement this host cannot install (exit codes probeLandlockMissing .. probeBothMissing)
			runtime.LockOSThread()
			ll, sc := restrictFilesystem(os.Getenv("TMPDIR")), sealFileMetadata()
			switch {
			case ll && sc:
				return 0
			case sc:
				return probeLandlockMissing
			case ll:
				return probeSeccompMissing
			}
			return probeBothMissing
		case "--confine":
			confine = true
		case "--seal":
			seal = true
		case "--confined":
			confined = true
		case "--sealed":
			sealed = true
		}
	}
	// Landlock and seccomp apply to the calling thread, and a Go program has many threads. So both are installed on this one locked
	// thread and the program then executes itself: the new image has a single thread that carries them, and every thread it creates
	// inherits them. A worker that was told to confine itself and cannot does not run.
	if confine || seal {
		exe, err := os.Executable()
		if err != nil {
			return 5
		}
		runtime.LockOSThread()
		if confine && !restrictFilesystem(os.Getenv("TMPDIR")) || seal && !sealFileMetadata() {
			return 5
		}
		next := make([]string, 0, len(os.Args))
		next = append(next, os.Args[0])
		for _, a := range os.Args[1:] {
			switch a {
			case "--confine":
				a = "--confined"
			case "--seal":
				a = "--sealed"
			}
			next = append(next, a)
		}
		_ = syscall.Exec(exe, next, os.Environ())
		return 5
	}
	// verify that the rules are in force before anything is read: the data below the root must be out of reach
	if confined {
		if d, err := os.Open("/etc"); err == nil {
			_ = d.Close()
			return 5
		}
	}
	if sealed && !sealedHere() {
		return 5
	}
	in := os.NewFile(3, "from-control-plane")
	out := os.NewFile(4, "to-control-plane")
	if in == nil || out == nil {
		return 2
	}
	rd := bufio.NewReaderSize(in, 64<<10)
	line, err := readFrame(rd, 32<<20)
	if err != nil {
		return 2
	}
	var f procFrame
	if json.Unmarshal(line, &f) != nil || f.T != frameEnvelope || f.Env == nil {
		return 2
	}
	env := *f.Env
	installFaultPlan(env.Faults)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &pipeConn{out: out, pending: map[uint64]chan Reply{}, closed: make(chan struct{})}
	go func() { // control plane to worker: replies and the cancel signal; end of file means the server is gone
		for {
			line, err := readFrame(rd, 32<<20)
			if err != nil {
				c.close()
				cancel()
				os.Exit(3)
			}
			var f procFrame
			if json.Unmarshal(line, &f) != nil {
				continue
			}
			switch f.T {
			case frameCancel:
				cancel()
			case frameReply:
				if f.Reply != nil {
					c.deliver(f.ID, *f.Reply)
				}
			}
		}
	}()
	code := 0
	func() {
		defer func() {
			if p := recover(); p != nil {
				code = 4
			}
		}()
		runWorker(ctx, env, c, make(chan struct{}))
	}()
	return code
}

// pipeConn is the worker's Conn over the pipe: calls are matched to replies by id, so parallel branches share one pipe.
type pipeConn struct {
	out     *os.File
	wmu     sync.Mutex
	mu      sync.Mutex
	next    atomic.Uint64
	pending map[uint64]chan Reply
	closed  chan struct{}
	once    sync.Once
}

func (c *pipeConn) close() { c.once.Do(func() { close(c.closed) }) }

func (c *pipeConn) deliver(id uint64, r Reply) {
	c.mu.Lock()
	ch := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()
	if ch != nil {
		ch <- r
	}
}

func (c *pipeConn) Call(ctx context.Context, m Message) (Reply, error) {
	id := c.next.Add(1)
	ch := make(chan Reply, 1)
	c.mu.Lock()
	c.pending[id] = ch
	c.mu.Unlock()
	drop := func() { c.mu.Lock(); delete(c.pending, id); c.mu.Unlock() }
	b, err := json.Marshal(procFrame{T: frameCall, ID: id, Msg: &m})
	if err != nil {
		drop()
		return Reply{}, err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	_, err = c.out.Write(b)
	c.wmu.Unlock()
	if err != nil {
		drop()
		return Reply{}, errors.Join(ErrFenced, err)
	}
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		drop()
		return Reply{}, ctx.Err()
	case <-c.closed:
		drop()
		return Reply{}, ErrFenced
	}
}
