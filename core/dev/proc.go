package dev

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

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
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &procChild{cmd: cmd, done: make(chan struct{})}
	pump := func(r io.Reader) {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			if l.Log != nil {
				l.Log(sc.Text())
			}
		}
	}
	go pump(stdout)
	go pump(stderr)
	go func() { _ = cmd.Wait(); close(c.done) }()
	return c, nil
}

func (c *procChild) Done() <-chan struct{} { return c.done }

// Stop asks the process to exit (SIGTERM, which the server handles with a graceful shutdown) and kills it if it
// has not exited after five seconds.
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
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
		return nil
	}
}
