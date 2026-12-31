//go:build !windows

package audit

import (
	"errors"
	"os"
	"syscall"
	"time"
)

var errLockTimeout = errors.New("lock wait timed out")

// lockWait is how long a checkpoint append waits for the file lock (R159-03). A variable so a test can shorten it.
var lockWait = 5 * time.Second

// lockExclusive takes an advisory lock on the checkpoint file for one append: two processes never read the last line and append at once. It waits
// at most wait: the caller holds the audit mutex, so a stopped process that holds the lock must not block every audit write for ever.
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
		if !time.Now().Before(deadline) {
			return errLockTimeout
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func unlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
