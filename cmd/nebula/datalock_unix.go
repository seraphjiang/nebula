//go:build !windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The data directory lock (R156-01, X49.1). A running server holds an EXCLUSIVE flock on <data dir>/.server.lock for as long as it runs (the kernel
// drops it when the process ends, however it ends, so a crash leaves nothing stale; a leftover file never blocks). A second server on the same
// directory would get SQLITE_BUSY on the module databases and write the audit chain beside the first, so it waits a short bounded time (a restart:
// the old process is still exiting) and then refuses with exit code 2. A command that writes data the server also writes (`nebula audit reseal`)
// takes the same exclusive lock and refuses while a server runs. The commands that only read or write through the databases' own locking
// (`nebula auth unlock`, `nebula audit verify`, `nebula ext ...`) take no lock and work beside a running server. The holder writes its process id
// into the file so the refusal can name it; the id is only text for a person to look up, nothing here signals it.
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

// dataDirBusy is the refusal of a second server: it names the directory and, when the lock file carries one, the process id.
type dataDirBusy struct {
	dir string
	pid int
}

func (e *dataDirBusy) Error() string {
	who := ""
	if e.pid > 0 {
		who = fmt.Sprintf(" (process %d: find it with `ps -p %d`)", e.pid, e.pid)
	}
	return fmt.Sprintf("another server is already running on the data directory %s%s. Stop it first, or give this server another data directory (--db). Nothing was changed.", e.dir, who)
}

func (e *dataDirBusy) Is(t error) bool { return t == errServerRunning }

// lockServerDir takes the exclusive server lock without blocking, retrying until wait has passed (poll apart), and writes this process id into the file.
func lockServerDir(dir string, wait, poll time.Duration) (io.Closer, error) {
	path := filepath.Join(dir, dataLockName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		if !time.Now().Before(deadline) {
			pid := readLockPID(f)
			f.Close()
			return nil, &dataDirBusy{dir: dir, pid: pid}
		}
		time.Sleep(poll)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return fileLock{f}, nil
}

func readLockPID(f *os.File) int {
	b := make([]byte, 32)
	n, _ := f.ReadAt(b, 0)
	v, err := strconv.Atoi(strings.TrimSpace(string(b[:n])))
	if err != nil || v <= 0 {
		return 0
	}
	return v
}
