//go:build windows

package audit

import "os"

// No advisory lock here: the in-process mutex is all there is, and the command line refuses while a server runs where it can.
func lockExclusive(f *os.File) error { return nil }
func unlockFile(f *os.File)          {}
