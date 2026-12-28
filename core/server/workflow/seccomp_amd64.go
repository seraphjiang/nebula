//go:build linux && amd64

package workflow

const (
	seccompArch   = 0xc000003e // AUDIT_ARCH_X86_64
	sysSocket     = 41
	sysSocketpair = 53

	seccompX32Guard = true // numbers with the x32 bit (0x40000000) name the same calls in the x32 ABI
)

// deniedSyscalls: chmod fchmod chown fchown lchown utime utimes futimesat utimensat setxattr lsetxattr fsetxattr removexattr lremovexattr
// fremovexattr fchownat fchmodat fchmodat2 ptrace process_vm_readv process_vm_writev io_uring_setup io_uring_enter io_uring_register
// setxattrat removexattrat perf_event_open bpf userfaultfd kcmp add_key request_key keyctl
var deniedSyscalls = []uint32{90, 91, 92, 93, 94, 132, 235, 261, 280, 188, 189, 190, 197, 198, 199, 260, 268, 452, 101, 310, 311, 425, 426, 427, 463, 466, 298, 321, 323, 312, 248, 249, 250}
