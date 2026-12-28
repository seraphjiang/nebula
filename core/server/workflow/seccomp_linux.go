//go:build linux && (amd64 || arm64)

package workflow

import (
	"syscall"
	"unsafe"
)

// sealFileMetadata installs a seccomp filter that closes what Landlock cannot: changing the mode, owner, times and extended
// attributes of a file (they are not Landlock rights in any ABI, and the worker is the same kernel user as the server inside its
// user namespace), unix sockets of every kind (a pathname socket is how a process could reach another service with the server's
// authority), and tracing or reading another process. It is a deny list with EPERM, not a sandbox allow list, so it does not count
// as the `seccomp` isolation element of the `hardened` level. The filter is inherited by every thread and process the worker makes
// and survives execve.
func sealFileMetadata() bool {
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		return false
	}
	prog := buildSeccompProgram(seccompArch, deniedSyscalls, sysSocket, sysSocketpair, seccompX32Guard)
	fp := struct {
		n uint16
		_ [6]byte
		p unsafe.Pointer
	}{n: uint16(len(prog)), p: unsafe.Pointer(&prog[0])}
	const prSetSeccomp, seccompModeFilter = 22, 2
	_, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, prSetSeccomp, seccompModeFilter, uintptr(unsafe.Pointer(&fp)))
	return e == 0
}

type sockFilter struct {
	code uint16
	jt   uint8
	jf   uint8
	k    uint32
}

const (
	bpfLdAbs   = 0x20 // BPF_LD | BPF_W | BPF_ABS
	bpfJeq     = 0x15 // BPF_JMP | BPF_JEQ | BPF_K
	bpfJge     = 0x35 // BPF_JMP | BPF_JGE | BPF_K
	x32Bit     = 0x40000000
	bpfRet     = 0x06
	retAllow   = 0x7fff0000
	retKill    = 0x80000000 // SECCOMP_RET_KILL_PROCESS
	retErrno   = 0x00050000 // SECCOMP_RET_ERRNO
	afUnix     = 1
	offNr      = 0
	offArch    = 4
	offArg0Low = 16
)

// buildSeccompProgram: kill on a foreign architecture; on amd64 refuse every syscall number with the x32 bit set (0x40000000, the
// x32 ABI numbering of the same calls, which would not match the list below); socket() with AF_UNIX and every listed syscall fail
// with EPERM; the rest is allowed.
func buildSeccompProgram(arch uint32, denied []uint32, socketNr, socketpairNr uint32, x32Guard bool) []sockFilter {
	denied = append(append([]uint32{}, denied...), socketpairNr)
	p := []sockFilter{
		{bpfLdAbs, 0, 0, offArch},
		{bpfJeq, 1, 0, arch},
		{bpfRet, 0, 0, retKill},
		{bpfLdAbs, 0, 0, offNr},
	}
	guardIdx := -1
	if x32Guard {
		guardIdx = len(p)
		p = append(p, sockFilter{bpfJge, 0, 0, x32Bit})
	}
	sockIdx := len(p)
	p = append(p,
		sockFilter{bpfJeq, 0, 3, socketNr}, // not socket: skip the argument check
		sockFilter{bpfLdAbs, 0, 0, offArg0Low},
		sockFilter{bpfJeq, 0, 0, afUnix}, // jt patched to the deny instruction
		sockFilter{bpfRet, 0, 0, retAllow},
	)
	n := len(denied)
	for i, nr := range denied {
		p = append(p, sockFilter{bpfJeq, uint8(n - i), 0, nr})
	}
	p = append(p, sockFilter{bpfRet, 0, 0, retAllow})
	denyIdx := len(p)
	p = append(p, sockFilter{bpfRet, 0, 0, retErrno | uint32(syscall.EPERM)})
	p[sockIdx+2].jt = uint8(denyIdx - (sockIdx + 3))
	if guardIdx >= 0 {
		p[guardIdx].jt = uint8(denyIdx - (guardIdx + 1))
	}
	return p
}

// sealedHere reports whether the filter is in force on this thread: chmod of a path that does not exist answers EPERM from the
// filter instead of ENOENT.
func sealedHere() bool {
	return syscall.Chmod("/nonexistent-nebula-check", 0) == syscall.EPERM
}
