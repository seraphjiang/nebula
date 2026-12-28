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

// killLeftovers ends what a worker left behind. Only used without a pid namespace (inside one, the death of the worker, which is its
// init, takes every process with it). It runs between waitNoReap and the reaping, while the leader is still a zombie: its pid cannot
// be reused then, so the group signal can reach nobody else.
func killLeftovers(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

// Probe exit codes of a throwaway worker: it started, and some confinement could not be installed.
const (
	probeLandlockMissing = 10 // Landlock older than ABI 3 or off
	probeSeccompMissing  = 11
	probeBothMissing     = 12
)

// probeHost starts a throwaway worker to learn what this host allows: whether the namespace set can be created (user namespaces may
// be disabled), whether the Landlock ruleset (ABI 3 or newer) can be installed and whether the seccomp filter can.
func probeHost(workerArgs []string) (userns, landlock, seccomp bool) {
	run := func(ns bool) (int, bool) {
		cmd := exec.Command("/proc/self/exe", append(append([]string{}, workerArgs...), "--probe")...)
		cmd.Env = []string{}
		cmd.SysProcAttr = workerSysProcAttr(ns)
		err := cmd.Run()
		if err == nil {
			return 0, true
		}
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() >= probeLandlockMissing && ee.ExitCode() <= probeBothMissing {
			return ee.ExitCode(), true // it started, only some confinement is missing
		}
		return -1, false
	}
	split := func(code int) (bool, bool) {
		return code != probeLandlockMissing && code != probeBothMissing, code != probeSeccompMissing && code != probeBothMissing
	}
	if code, ok := run(true); ok {
		ll, sc := split(code)
		return true, ll, sc
	}
	code, ok := run(false)
	if !ok {
		return false, false, false
	}
	ll, sc := split(code)
	return false, ll, sc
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

// ---- worker side: no new privileges, a Landlock ruleset and a seccomp filter ----

const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	llAccessFsExecute   = 1 << 0
	llAccessFsWriteFile = 1 << 1
	llAccessFsReadFile  = 1 << 2
	llAccessFsReadDir   = 1 << 3
	llAccessFsV1        = (1 << 13) - 1 // execute .. make_sym
	llAccessFsRefer     = 1 << 13       // ABI 2
	llAccessFsTruncate  = 1 << 14       // ABI 3
	llAccessFsIoctlDev  = 1 << 15       // ABI 5
	llAccessFsResolveUn = 1 << 16       // connect to a pathname unix socket, on kernels that have it (tried, never assumed)
	llScopeAbstractUnix = 1 << 0        // ABI 6
	llScopeSignal       = 1 << 1        // ABI 6
	llRulePathBeneath   = 1
	llCreateRulesetVer  = 1 << 0
	prSetNoNewPrivs     = 38
	llReadExec          = llAccessFsExecute | llAccessFsReadFile | llAccessFsReadDir
	llFileOnlyReadExec  = llAccessFsExecute | llAccessFsReadFile

	// minLandlockABI is the oldest ABI that counts as filesystem confinement: below 3 a worker could still truncate files by path.
	minLandlockABI = 3
)

type llRulesetAttr struct{ handledFs, handledNet, scoped uint64 }
type llPathBeneath struct {
	allowed uint64
	parent  int32
	_       int32
}

func landlockABI() int {
	v, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, 0, 0, llCreateRulesetVer)
	if e != 0 {
		return 0
	}
	return int(v)
}

// landlockMasks is the set of rights a ruleset of this ABI handles (denies unless granted). Every right the kernel knows is handled,
// so none stays open by omission: refer at 2, truncate at 3, ioctl on devices at 5, and the signal and abstract unix socket scopes at 6.
func landlockMasks(abi int) (fs, scoped uint64) {
	fs = llAccessFsV1
	if abi >= 2 {
		fs |= llAccessFsRefer
	}
	if abi >= 3 {
		fs |= llAccessFsTruncate
	}
	if abi >= 5 {
		fs |= llAccessFsIoctlDev
	}
	if abi >= 6 {
		scoped = llScopeAbstractUnix | llScopeSignal
	}
	return
}

// restrictFilesystem sets no-new-privs and installs a Landlock ruleset that allows: read and execute of the worker's own executable
// and of the system library directories (so a re-exec of a dynamic binary can load), and everything inside the private temp
// directory. Nothing else is reachable by path: not the data directory, the vault key, the configuration, /proc or /sys, for
// reading, writing, truncating, creating, linking or renaming. It returns false when the kernel's Landlock is older than ABI 3: a
// ruleset without the truncate right would leave every file the server owns open to truncate(2), so that is no confinement.
// File metadata (chmod, chown, utimes, xattr) is not a Landlock right in any ABI; sealFileMetadata covers it.
func restrictFilesystem(tmp string) bool {
	abi := landlockABI()
	if abi < minLandlockABI {
		return false
	}
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		return false
	}
	handled, scoped := landlockMasks(abi)
	create := func(a llRulesetAttr) (uintptr, bool) {
		fd, _, e := syscall.RawSyscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&a)), unsafe.Sizeof(a), 0)
		return fd, e == 0
	}
	// the unix resolve right, where this kernel offers it, closes connect() to pathname sockets; a kernel that does not know the bit
	// refuses it and the seccomp filter (no AF_UNIX sockets at all) is what covers that case
	fd, ok := create(llRulesetAttr{handledFs: handled | llAccessFsResolveUn, scoped: scoped})
	if ok {
		handled |= llAccessFsResolveUn
	} else if fd, ok = create(llRulesetAttr{handledFs: handled, scoped: scoped}); !ok {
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
	if tmp != "" && !add(tmp, handled&^llAccessFsResolveUn) {
		return false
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
	_, _, e := syscall.RawSyscall(sysLandlockRestrictSelf, fd, 0, 0)
	return e == 0
}

// waitNoReap blocks until the child ended without reaping it, so its pid stays reserved while the caller signals the leftovers of
// its group.
func waitNoReap(pid int) {
	var info [128]byte
	const pPID, wExited, wNoWait = 1, 4, 0x01000000
	for {
		_, _, e := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid), uintptr(unsafe.Pointer(&info[0])), wExited|wNoWait, 0, 0)
		if e != syscall.EINTR {
			return
		}
	}
}
