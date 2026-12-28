package dev

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// ServerShutdownGrace is how long `nebula serve` lets in-flight requests finish after SIGTERM (http.Server.Shutdown).
// The launcher waits longer than this before killing, so a server that is still shutting down gracefully on a loaded
// machine is never killed; only one that ignores SIGTERM is.
const ServerShutdownGrace = 10 * time.Second

// killAfter is the SIGTERM-to-SIGKILL window: the server's grace plus a margin for process teardown and a loaded box.
const killAfter = ServerShutdownGrace + 5*time.Second

// Child is a running server instance owned by the supervisor.
type Child interface {
	Stop() error
	Done() <-chan struct{}
}

// Launcher starts a server binary on a loopback port.
type Launcher interface {
	Start(ctx context.Context, artifact string, port int) (Child, error)
}

// ProcessLauncher starts the real nebula binary in dev mode. Only processes it starts are ever stopped.
type ProcessLauncher struct {
	ExtensionsDir string
	DBPath        string
	ShellDir      string // dist/shell: served live instead of the embedded copy
	Log           func(line string)
}

type procChild struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (l *ProcessLauncher) Start(ctx context.Context, artifact string, port int) (Child, error) {
	args := []string{"serve", "--dev", "--dev-local-only", "--dev-child", "--addr", fmt.Sprintf("127.0.0.1:%d", port)}
	if l.ExtensionsDir != "" {
		args = append(args, "--extensions", l.ExtensionsDir)
	}
	if l.DBPath != "" {
		args = append(args, "--db", l.DBPath)
	}
	if l.ShellDir != "" {
		args = append(args, "--shell-dir", l.ShellDir)
	}
	cmd := exec.Command(artifact, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C in the terminal reaches the supervisor, not the child directly
	// exec copies the output itself and Wait returns only after the copy ends, so every line is logged
	// before done closes. WaitDelay bounds that wait if a grandchild keeps the pipes open.
	w := &lineWriter{log: l.Log}
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &procChild{cmd: cmd, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); w.flush(); close(c.done) }()
	return c, nil
}

// lineWriter splits child output into lines for Log. stdout and stderr share it (exec uses one copier when
// both writers are the same value), and the mutex keeps Log calls serialized anyway.
type lineWriter struct {
	mu  sync.Mutex
	log func(string)
	buf []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.emit(string(bytes.TrimRight(w.buf[:i], "\r")))
		w.buf = w.buf[i+1:]
	}
	return len(p), nil
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emit(string(w.buf))
		w.buf = nil
	}
}

func (w *lineWriter) emit(s string) {
	if w.log != nil {
		w.log(s)
	}
}

func (c *procChild) Done() <-chan struct{} { return c.done }

// Stop asks the process to exit (SIGTERM, which the server handles with a graceful shutdown) and kills it if it
// has not exited after killAfter (the server's own grace plus a margin).
func (c *procChild) Stop() error {
	select {
	case <-c.done:
		return nil
	default:
	}
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.done:
		return nil
	case <-time.After(killAfter):
		_ = c.cmd.Process.Kill()
		<-c.done
		return nil
	}
}
