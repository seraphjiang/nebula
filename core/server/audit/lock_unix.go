//go:build !windows

package audit

import (
	"errors"
	"os"
	"syscall"
	"time"
)

var errLockTimeout = errors.New("lock wait timed out")

// lockExclusive takes an advisory lock on the checkpoint file for one append: two processes never read the last line and append at once. It waits
// at most wait, and with wait 0 it tries once: a request that records an audit row must never wait for another process (R160-01).
func lockExclusive(f *os.File, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			return err
		}
		if wait <= 0 || !time.Now().Before(deadline) {
			return errLockTimeout
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func unlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
