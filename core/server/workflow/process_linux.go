//go:build linux

package workflow

import (
	"os"
	"os/exec"
	"syscall"
)

const processSupported = true

// workerSysProcAttr: a new session (so the group can be killed as one), the death signal, and when the host allows it new user,
// network, pid, ipc and uts namespaces (no network but the pipes, an own pid space, no access to /proc of the server's processes).
func workerSysProcAttr(userns bool) *syscall.SysProcAttr {
	a := &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL}
	if userns {
		a.Cloneflags = syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS
		a.UidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}
		a.GidMappings = []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}
		a.GidMappingsEnableSetgroups = false
	}
	return a
}

func killGroup(pid int, p *os.Process) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	if p != nil {
		_ = p.Kill()
	}
}

// probeNamespaces reports whether a worker can be started in the full namespace set.
func probeNamespaces(command []string) bool {
	args := append(append([]string{}, command[1:]...), "--probe")
	cmd := exec.Command(command[0], args...)
	cmd.Env = []string{}
	cmd.SysProcAttr = workerSysProcAttr(true)
	return cmd.Run() == nil
}

// setRlimits runs in the worker. cpuSec bounds the CPU time (a spinning worker gets SIGXCPU then SIGKILL by itself, a backstop for
// the control plane's own timers), memory bounds the address space.
func setRlimits(memBytes int64, cpuSec uint64) {
	set := func(res int, v uint64) { _ = syscall.Setrlimit(res, &syscall.Rlimit{Cur: v, Max: v}) }
	set(syscall.RLIMIT_CORE, 0)
	set(syscall.RLIMIT_NOFILE, 64)
	set(syscall.RLIMIT_FSIZE, 1<<20)
	set(syscall.RLIMIT_CPU, cpuSec)
	if memBytes > 0 && !raceEnabled {
		set(syscall.RLIMIT_AS, uint64(memBytes)+(2<<30)) // the Go runtime reserves address space it never touches
	}
}
