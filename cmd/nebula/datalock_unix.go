//go:build !windows

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// The data directory lock (R156-01). A running server holds a shared flock on <data dir>/.server.lock for as long as it runs (the kernel drops it
// when the process ends, however it ends, so a crash leaves nothing stale). A command that writes data the server also writes (`nebula audit
// reseal`) takes the exclusive lock and refuses when it cannot: it would fork the checkpoint chain the running server keeps in memory. Servers
// share, so two servers on one directory are not newly refused; only an offline command is.
const dataLockName = ".server.lock"

var errServerRunning = errors.New("a server is running on this data directory: stop it first, then run this command again")

type fileLock struct{ f *os.File }

func (l fileLock) Close() error {
	if l.f == nil {
		return nil
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	return l.f.Close()
}

func lockDataDir(dir string, exclusive bool) (io.Closer, error) {
	f, err := os.OpenFile(filepath.Join(dir, dataLockName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errServerRunning
		}
		return nil, err
	}
	return fileLock{f}, nil
}
