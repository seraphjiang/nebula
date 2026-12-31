//go:build !windows

package main

import (
	"bytes"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// X49.1 with real processes: one server per data directory. The second one exits 2 with a plain message; the command line beside a running server
// works; the lock goes with the process (kill -9 included); symlinks and relative paths reach the same lock; a restart waits for the old process.

// secondServer runs `nebula serve` on the site's data directory to its end and returns the exit code and the output. wait is the lock wait.
func (c *chainSite) secondServer(t *testing.T, dbPath, cwd, wait string) (int, string, time.Duration) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	cmd := exec.Command(c.s.Bin, "serve", "--auth", "--auth-tenant", "local", "--addr", addr, "--home", c.home, "--db", dbPath, "--no-effects")
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "NEBULA_DATA_LOCK_WAIT="+wait)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	err = cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, out.String(), time.Since(start)
}

func serverPID(c *chainSite) int {
	b, _ := os.ReadFile(filepath.Join(c.dir, dataLockName))
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return n
}

func TestASecondServerOnTheSameDirectoryExitsTwoWithAPlainMessage(t *testing.T) {
	c := newChainSite(t)
	db := filepath.Join(c.dir, "nebula.db")
	code, out, _ := c.secondServer(t, db, "", "0")
	pid := serverPID(c)
	if code != 2 || pid <= 0 {
		t.Fatalf("exit %d, lock file pid %d\n%s", code, pid, out)
	}
	for _, want := range []string{"another server is already running", c.dir, "(process " + strconv.Itoa(pid) + ":", "Nothing was changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "goroutine") || strings.Contains(out, "panic") {
		t.Errorf("a stack in the refusal:\n%s", out)
	}
	// the first server is untouched by it
	if r := c.s.Do("GET", "/v1/auth/users", "", nil, c.root...); r.Status != 200 {
		t.Fatalf("the first server broke: %d", r.Status)
	}
	// a symlink to the directory and a relative path reach the same lock
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(c.dir, link); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := c.secondServer(t, filepath.Join(link, "nebula.db"), "", "0"); code != 2 || !strings.Contains(out, "another server is already running") {
		t.Fatalf("through a symlink: exit %d\n%s", code, out)
	}
	rel, err := filepath.Rel(filepath.Dir(c.dir), c.dir)
	if err != nil {
		t.Fatal(err)
	}
	if code, out, _ := c.secondServer(t, filepath.Join(rel, "nebula.db"), filepath.Dir(c.dir), "0"); code != 2 || !strings.Contains(out, "another server is already running") {
		t.Fatalf("through a relative path: exit %d\n%s", code, out)
	}
}

func TestTheCommandLineWorksBesideARunningServerAndResealRefuses(t *testing.T) {
	c := newChainSite(t)
	c.verifyChild(t)
	if code, out := runChild(t, c.s.Bin, cliArgs(c, "auth", "unlock", "ann")...); code != 0 && !strings.Contains(out, "not locked") && !strings.Contains(out, "unlock") {
		t.Fatalf("auth unlock beside the server: %d\n%s", code, out)
	}
	if code, out := runChild(t, c.s.Bin, "ext", "registries", "--help"); code == 1 && strings.Contains(out, "another server") {
		t.Fatalf("ext was refused: %s", out)
	}
	code, out := runChild(t, c.s.Bin, "audit", "reseal", "--confirm", "--home", c.home, "--db", filepath.Join(c.dir, "nebula.db"))
	if code != 2 || !strings.Contains(out, "a server is running on this data directory") {
		t.Fatalf("reseal beside a server: %d\n%s", code, out)
	}
	if c.healthz() != "ok" {
		t.Fatal("the server is not healthy after the commands")
	}
}

func TestTheLockGoesWithTheProcessWhateverHowItEnds(t *testing.T) {
	c := newChainSite(t)
	db := filepath.Join(c.dir, "nebula.db")
	c.s.Stop() // SIGKILL: no shutdown code runs
	if code, out, _ := c.secondServerRun(t, db, "0"); code != 0 {
		t.Fatalf("a server after kill -9: %d\n%s", code, out)
	}
	// a clean exit releases it too, and a start after it needs no wait
	c.start()
	c.s.StopClean()
	if code, out, _ := c.secondServerRun(t, db, "0"); code != 0 {
		t.Fatalf("a server after a clean exit: %d\n%s", code, out)
	}
}

// secondServerRun starts a server on the site, expects it to come up healthy, and stops it with SIGTERM.
func (c *chainSite) secondServerRun(t *testing.T, dbPath, wait string) (int, string, time.Duration) {
	t.Helper()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	cmd := exec.Command(c.s.Bin, "serve", "--auth", "--auth-tenant", "local", "--addr", addr, "--home", c.home, "--db", dbPath, "--no-effects")
	cmd.Env = append(os.Environ(), "NEBULA_DATA_LOCK_WAIT="+wait)
	var out lockedBuf
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill() }()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if r, err := http.Get("http://" + addr + "/healthz"); err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				took := time.Since(start)
				_ = cmd.Process.Signal(syscall.SIGTERM)
				if err := <-done; err != nil {
					return 1, out.String(), took
				}
				return 0, out.String(), took
			}
		}
		select {
		case err := <-done:
			code := 1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			return code, out.String(), time.Since(start)
		default:
		}
	}
	return 1, "no healthz\n" + out.String(), time.Since(start)
}

// A restart: the new process starts while the old one is still running and waits for it; the wait is bounded when the old one stays.
func TestARestartWaitsForTheOldProcessAndTheWaitIsBounded(t *testing.T) {
	c := newChainSite(t)
	db := filepath.Join(c.dir, "nebula.db")
	// bounded: the holder stays, the new one refuses after about the wait and not much later
	code, out, took := c.secondServer(t, db, "", "1s")
	if code != 2 || took < time.Second || took > 8*time.Second {
		t.Fatalf("bounded wait: exit %d after %v\n%s", code, took, out)
	}
	// the old one exits while the new one waits: the new one comes up
	type res struct {
		code int
		out  string
	}
	got := make(chan res, 1)
	go func() {
		code, out, _ := c.secondServerRun(t, db, "30s")
		got <- res{code, out}
	}()
	time.Sleep(1500 * time.Millisecond) // the new process is waiting by now
	c.s.StopClean()
	select {
	case r := <-got:
		if r.code != 0 {
			t.Fatalf("the restarted server: %d\n%s", r.code, r.out)
		}
	case <-time.After(45 * time.Second):
		t.Fatal("the new server never came up after the old one exited")
	}
}

// predeploy-smoke starts the new binary on a COPY of the data while the live server runs: the copy has its own lock file (an inode of its own).
func TestAServerStartsOnACopyOfTheDataWhileTheLiveOneRuns(t *testing.T) {
	c := newChainSite(t)
	cp := t.TempDir()
	ents, _ := os.ReadDir(c.dir)
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.dir, e.Name()))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(cp, e.Name()), b, 0o600)
	}
	if _, err := os.Stat(filepath.Join(cp, dataLockName)); err != nil {
		t.Fatal("the copy has no lock file, so the test would prove nothing")
	}
	if code, out, _ := c.secondServerRun(t, filepath.Join(cp, "nebula.db"), "0"); code != 0 {
		t.Fatalf("a server on a copy of the data: %d\n%s", code, out)
	}
}
