//go:build !windows

package audit

import (
	"os"
	"syscall"
)

// lockExclusive takes an advisory lock on the checkpoint file for one append: two processes never read the last line and append at once.
func lockExclusive(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
func unlockFile(f *os.File)          { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
