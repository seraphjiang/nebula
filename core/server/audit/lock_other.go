//go:build windows

package audit

import (
	"errors"
	"os"
	"time"
)

var errLockTimeout = errors.New("lock wait timed out")

var lockWait = 5 * time.Second

// No advisory lock here: the in-process mutex is all there is, and the command line refuses while a server runs where it can.
func lockExclusive(f *os.File, wait time.Duration) error { return nil }
func unlockFile(f *os.File)                              {}
