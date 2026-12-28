//go:build linux && arm64

package workflow

const (
	seccompArch   = 0xc00000b7 // AUDIT_ARCH_AARCH64
	sysSocket     = 198
	sysSocketpair = 199

	seccompX32Guard = false // arm64 has no x32 numbering
)

// deniedSyscalls: setxattr lsetxattr fsetxattr removexattr lremovexattr fremovexattr fchmod fchmodat fchownat fchown utimensat ptrace
// process_vm_readv process_vm_writev fchmodat2 io_uring_setup io_uring_enter io_uring_register setxattrat removexattrat perf_event_open bpf userfaultfd kcmp add_key request_key keyctl
var deniedSyscalls = []uint32{5, 6, 7, 14, 15, 16, 52, 53, 54, 55, 88, 117, 270, 271, 452, 425, 426, 427, 463, 466, 241, 280, 282, 272, 217, 218, 219}
