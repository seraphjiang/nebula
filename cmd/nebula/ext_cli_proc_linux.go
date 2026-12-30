//go:build linux

package main

import (
	"os/exec"
	"syscall"
)

// confineChild makes the kernel kill the dev server when this process dies for any reason (SIGKILL included), so it cannot go on serving the well-known dev
// tokens. The signal follows the thread that started the child: extDev keeps its goroutine on that thread for as long as the child runs.
func confineChild(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
