//go:build linux

package workflow

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

const processSupported = true

// workerSysProcAttr: a new session (so the group can be killed as one), the death signal, and when the host allows it new user,
// network, pid, ipc and uts namespaces (no network but the pipes, an own pid space so killing the worker kills everything it
// started). The pid namespace does NOT hide the server's processes: /proc is still the host's, which the filesystem rules below deny.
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

// signalWorker kills the group and the leader. The caller guarantees the leader was not reaped yet (procHandle.sigMu), so the pid
// cannot belong to anyone else.
func signalWorker(pid int, p *os.Process) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
	if p != nil {
		_ = p.Kill()
	}
}

// killLeftovers ends what a worker left behind after it was reaped. Only used without a pid namespace (inside one, the death of the
// worker, which is its init, takes every process with it): signalling the group of a reaped leader is safe only while a member
// lives, since the kernel does not reuse a pid that is still a group id.
func killLeftovers(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// Probe results of a throwaway worker.
const probeLandlockMissing = 10

// probeHost starts a throwaway worker to learn what this host allows: whether the namespace set can be created (user namespaces may
// be disabled) and whether Landlock can be installed.
func probeHost(command []string) (userns, landlock bool) {
	run := func(ns bool) (int, bool) {
		args := append(append([]string{}, command[1:]...), "--probe")
		cmd := exec.Command(command[0], args...)
		cmd.Env = []string{}
		cmd.SysProcAttr = workerSysProcAttr(ns)
		err := cmd.Run()
		if err == nil {
			return 0, true
		}
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == probeLandlockMissing {
			return probeLandlockMissing, true // it started, only Landlock is missing
		}
		return -1, false
	}
	if code, ok := run(true); ok {
		return true, code == 0
	}
	code, ok := run(false)
	return false, ok && code == 0
}

func prlimit(pid int, res int, v uint64) {
	lim := syscall.Rlimit{Cur: v, Max: v}
	_, _, _ = syscall.RawSyscall6(syscall.SYS_PRLIMIT64, uintptr(pid), uintptr(res), uintptr(unsafe.Pointer(&lim)), 0, 0, 0)
}

// applyRlimits is called by the control plane right after the worker started and before it is sent the envelope, so the limits are
// in force before the worker parses anything. The process cap is only set with a user namespace: there the count is per namespace
// and uid, not the server's own.
func applyRlimits(pid int, memBytes int64, cpuSec uint64, userns bool) {
	prlimit(pid, syscall.RLIMIT_CORE, 0)
	prlimit(pid, syscall.RLIMIT_NOFILE, 64)
	prlimit(pid, syscall.RLIMIT_FSIZE, 1<<20)
	prlimit(pid, syscall.RLIMIT_CPU, cpuSec)
	if memBytes > 0 && !raceEnabled {
		prlimit(pid, syscall.RLIMIT_AS, uint64(memBytes)+(2<<30)) // the Go runtime reserves address space it never touches
	}
	if userns {
		prlimit(pid, 6 /* RLIMIT_NPROC */, workerMaxProcs)
	}
}

// workerMaxProcs bounds processes and threads of one worker (the Go runtime uses a few dozen at most).
const workerMaxProcs = 256

// ---- worker side: no new privileges and a Landlock ruleset ----

const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	llAccessFsExecute    = 1 << 0
	llAccessFsWriteFile  = 1 << 1
	llAccessFsReadFile   = 1 << 2
	llAccessFsReadDir    = 1 << 3
	llAccessFsAllV1      = (1 << 13) - 1
	llRulePathBeneath    = 1
	llCreateRulesetVer   = 1 << 0
	prSetNoNewPrivs      = 38
	llReadExec           = llAccessFsExecute | llAccessFsReadFile | llAccessFsReadDir
	llFileOnlyReadExec   = llAccessFsExecute | llAccessFsReadFile
	llErrNotSupportedMsg = "landlock is not available"
)

type llRulesetAttr struct{ handled uint64 }
type llPathBeneath struct {
	allowed uint64
	parent  int32
	_       int32
}

// restrictFilesystem sets no-new-privs and installs a Landlock ruleset that allows: read and execute of the worker's own executable
// and of the system library directories (so a re-exec of a dynamic binary can load), and everything inside the private temp
// directory. Nothing else is reachable: not the data directory, the vault key, the configuration, /proc or /sys. It returns false
// when the kernel has no Landlock; the caller decides whether that is fatal.
func restrictFilesystem(tmp string) bool {
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		return false
	}
	if v, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, 0, 0, llCreateRulesetVer); e != 0 || int(v) < 1 {
		return false
	}
	attr := llRulesetAttr{handled: llAccessFsAllV1}
	fd, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if e != 0 {
		return false
	}
	defer syscall.Close(int(fd))
	add := func(path string, access uint64) bool {
		pfd, err := syscall.Open(path, 0x200000 /* O_PATH */ |syscall.O_CLOEXEC, 0)
		if err != nil {
			return true // a directory that does not exist on this system needs no rule
		}
		defer syscall.Close(pfd)
		r := llPathBeneath{allowed: access, parent: int32(pfd)}
		_, _, e := syscall.RawSyscall6(sysLandlockAddRule, fd, llRulePathBeneath, uintptr(unsafe.Pointer(&r)), 0, 0, 0)
		return e == 0
	}
	if tmp != "" {
		if !add(tmp, llAccessFsAllV1) {
			return false
		}
	}
	if exe, err := os.Executable(); err == nil {
		if !add(exe, llFileOnlyReadExec) {
			return false
		}
	}
	for _, d := range []string{"/lib", "/lib64", "/usr/lib", "/usr/lib64"} {
		if real, err := filepath.EvalSymlinks(d); err == nil && !add(real, llReadExec) {
			return false
		}
	}
	if !add("/etc/ld.so.cache", llFileOnlyReadExec) {
		return false
	}
	if _, _, e := syscall.RawSyscall(sysLandlockRestrictSelf, fd, 0, 0); e != 0 {
		return false
	}
	return true
}
