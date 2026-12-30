package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// R130-01 .. R130-05 (pass 130): what `ext dev` lets its child see and keep, where the build scripts come from, and what `validate` prints.

func TestExtDevEnvIsAnAllowlist(t *testing.T) {
	parent := []string{"PATH=/usr/bin", "HOME=/example/dev-home", "NEBULA_DB=/real/nebula.db", "NEBULA_CONFIG=/real/c.yaml", "NEBULA_TOKENS_FILE=/real/t.json", "NEBULA_HOME=/real", "NEBULA_BIN=/evil", "NEBULA_PROFILE=center", "TMPDIR=/tmp", "LANG=C", "AWS_SECRET_ACCESS_KEY=x", "LC_ALL=C", "TZ=UTC", "LD_PRELOAD=/evil.so"}
	got := extDevEnv(parent)
	want := []string{"PATH=/usr/bin", "TMPDIR=/tmp", "LANG=C", "LC_ALL=C", "TZ=UTC"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("the child environment is %v, want %v", got, want)
	}
}

// startDevForTest runs extDev in a goroutine with the given context and returns what it printed once it is serving, and the child's pid.
func startDevForTest(t *testing.T, ctx context.Context, dir string, extra ...string) (url string, pid int, done chan error, output func() string) {
	t.Helper()
	var mu sync.Mutex
	var out bytes.Buffer
	w := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(p) })
	output = func() string { mu.Lock(); defer mu.Unlock(); return out.String() }
	pidc := make(chan int, 1)
	extDevStarted = func(p int) { pidc <- p }
	t.Cleanup(func() { extDevStarted = nil })
	done = make(chan error, 1)
	go func() { done <- extDev(ctx, append([]string{dir}, extra...), w) }()
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		s := output()
		if i := strings.Index(s, "is running at "); i >= 0 {
			url = strings.Fields(s[i+len("is running at "):])[0]
			break
		}
		select {
		case err := <-done:
			t.Fatalf("ext dev ended early: %v\n%s", err, s)
		default:
		}
	}
	if url == "" {
		t.Fatalf("no URL printed:\n%s", output())
	}
	select {
	case pid = <-pidc:
	default:
		t.Fatal("no child pid")
	}
	return
}

func fileSum(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// R130-01: the developer's own server settings never reach the throw away server. With NEBULA_DB, NEBULA_CONFIG, NEBULA_TOKENS_FILE and NEBULA_HOME set in this
// process (the config one would stop the server from starting if it were read), the child still starts, holds none of those variables, runs on its own database
// and config in the temp home, and the real files are not opened or written.
func TestExtDevNeverOpensTheDevelopersServer(t *testing.T) {
	needBuildTools(t)
	buildTestBinary(t)
	work := t.TempDir()
	realDB := filepath.Join(work, "real.db")
	realCfg := filepath.Join(work, "real.yaml")
	realTok := filepath.Join(work, "tokens.json")
	realHome := filepath.Join(work, "realhome")
	_ = os.WriteFile(realDB, bytes.Repeat([]byte("the developer's real data "), 400), 0o600)
	_ = os.WriteFile(realCfg, []byte("this: is: not: valid: [yaml\n"), 0o600)
	_ = os.WriteFile(realTok, []byte(`{"real-admin-token":{"TenantID":"prod","UserID":"root","Roles":["admin"]}}`), 0o600)
	_ = os.Mkdir(realHome, 0o700)
	t.Setenv("NEBULA_DB", realDB)
	t.Setenv("NEBULA_CONFIG", realCfg)
	t.Setenv("NEBULA_TOKENS_FILE", realTok)
	t.Setenv("NEBULA_HOME", realHome)
	t.Setenv("NEBULA_PROFILE", "center")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "do-not-pass-this-on")
	before := map[string]string{realDB: fileSum(t, realDB), realCfg: fileSum(t, realCfg), realTok: fileSum(t, realTok)}

	dir := filepath.Join(work, "dev-ext")
	if err := runExt([]string{"new", "dev-ext", "--out", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	url, pid, done, _ := startDevForTest(t, ctx, dir)

	env, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err == nil {
		for _, kv := range strings.Split(strings.TrimRight(string(env), "\x00"), "\x00") {
			k, _, _ := strings.Cut(kv, "=")
			if strings.HasPrefix(k, "NEBULA_") || strings.HasPrefix(k, "AWS_") {
				t.Errorf("the child holds %s", k)
			}
		}
	}
	if cl, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil {
		args := strings.Split(string(cl), "\x00")
		have := func(flag string) string {
			for i, a := range args {
				if a == flag && i+1 < len(args) {
					return args[i+1]
				}
			}
			return ""
		}
		for _, f := range []string{"--db", "--config", "--home"} {
			v := have(f)
			if v == "" || !strings.HasPrefix(v, filepath.Join(os.TempDir(), extDevTmpPrefix)) {
				t.Errorf("%s of the child is %q, want a path in its own temp directory", f, v)
			}
		}
	}
	// the real token does not open the throw away server, the well known one does
	if r := httpGet(t, strings.TrimSuffix(url, "/dev-ext")+"/v1/extensions", "real-admin-token"); r != 401 {
		t.Errorf("the real server's token answers %d on the dev server", r)
	}
	if r := httpGet(t, strings.TrimSuffix(url, "/dev-ext")+"/v1/extensions", "dev-admin"); r != 200 {
		t.Errorf("the dev token answers %d", r)
	}
	cancel()
	<-done
	for p, sum := range before {
		if fileSum(t, p) != sum {
			t.Errorf("%s was changed", filepath.Base(p))
		}
	}
	for _, p := range []string{realDB + "-wal", realDB + "-shm", realDB + "-journal"} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s appeared: the real database was opened", filepath.Base(p))
		}
	}
	if ents, _ := os.ReadDir(realHome); len(ents) != 0 {
		t.Errorf("the real home was written to: %v", ents)
	}
}

func httpGet(t *testing.T, url, token string) int {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// NEBULA_BIN is the harness's setting; `ext dev` does not start whatever it names.
func TestExtDevDoesNotTrustNEBULABIN(t *testing.T) {
	needBuildTools(t)
	buildTestBinary(t)
	work := t.TempDir()
	marker := filepath.Join(work, "marker")
	evil := filepath.Join(work, "evil.sh")
	_ = os.WriteFile(evil, []byte("#!/bin/sh\ntouch "+marker+"\nexit 1\n"), 0o755)
	t.Setenv("NEBULA_BIN", evil)
	dir := filepath.Join(work, "dev-ext")
	_ = runExt([]string{"new", "dev-ext", "--out", dir}, &bytes.Buffer{})
	ctx, cancel := context.WithCancel(context.Background())
	_, _, done, _ := startDevForTest(t, ctx, dir)
	cancel()
	<-done
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ext dev started the program NEBULA_BIN names")
	}
}

// The helper process of the next test: it runs `ext dev` as the command does and prints the child's pid, then waits to be killed.
func TestExtDevHelperProcess(t *testing.T) {
	if os.Getenv("NEBULA_TEST_EXTDEV_HELPER") != "1" {
		t.Skip("helper of TestExtDevChildDiesWithItsParent")
	}
	extDevBinary = os.Getenv("NEBULA_TEST_EXTDEV_BIN")
	extDevStarted = func(pid int) { fmt.Printf("child-pid %d\n", pid) }
	err := runExt([]string{"dev", os.Getenv("NEBULA_TEST_EXTDEV_DIR")}, os.Stdout)
	fmt.Printf("ended %v\n", err)
}

func alive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err == nil && !strings.Contains(string(b), ") Z ") // a zombie is dead
}

// R130-04: killing `ext dev` with SIGKILL leaves no server behind (the kernel stops the child), and SIGHUP ends it like Ctrl-C and removes the temp directory.
func TestExtDevChildDiesWithItsParent(t *testing.T) {
	needBuildTools(t)
	bin := buildTestBinary(t)
	for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGHUP} {
		work := t.TempDir()
		dir := filepath.Join(work, "dev-ext")
		_ = runExt([]string{"new", "dev-ext", "--out", dir}, &bytes.Buffer{})
		self, _ := os.Executable()
		cmd := exec.Command(self, "-test.run=^TestExtDevHelperProcess$", "-test.v")
		cmd.Env = append(os.Environ(), "NEBULA_TEST_EXTDEV_HELPER=1", "NEBULA_TEST_EXTDEV_BIN="+bin, "NEBULA_TEST_EXTDEV_DIR="+dir)
		var out devLockedBuf
		cmd.Stdout = &out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		reaped := make(chan struct{})
		go func() { _ = cmd.Wait(); close(reaped) }()
		var pid int
		var tmp string
		for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			s := out.String()
			if i := strings.Index(s, "child-pid "); i >= 0 && strings.Contains(s, "is running at ") {
				fmt.Sscanf(s[i:], "child-pid %d", &pid)
				if j := strings.Index(s, "stays in "); j >= 0 {
					tmp = strings.TrimSuffix(strings.Fields(s[j+len("stays in "):])[0], ".")
				}
				break
			}
		}
		if pid == 0 || tmp == "" {
			_ = cmd.Process.Kill()
			t.Fatalf("%v: the helper did not come up:\n%s", sig, out.String())
		}
		_ = cmd.Process.Signal(sig)
		<-reaped
		gone := false
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if !alive(pid) {
				gone = true
				break
			}
		}
		if !gone {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("%v: the dev server (pid %d) outlived `ext dev`", sig, pid)
		}
		_, statErr := os.Stat(tmp)
		switch sig {
		case syscall.SIGHUP:
			if statErr == nil {
				t.Errorf("SIGHUP: the temp directory stays")
			}
		case syscall.SIGKILL:
			if statErr == nil { // nothing could clean up; the output said so, and this test does
				_ = removeOwnedTemp(tmp)
			}
		}
	}
}

type devLockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *devLockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *devLockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// R130-02: the build scripts that run come from a checkout outside the extension, never from the extension itself.
func TestRepoRootIsNeverTheExtension(t *testing.T) {
	fake := func(dir string, withGoMod bool) {
		for _, f := range []string{"scripts/build.mjs", "scripts/lib/esbuild-check.mjs", "extensions/_shared/viz.css", "cmd/nebula/main.go"} {
			write(t, dir, f, "x")
		}
		if withGoMod {
			write(t, dir, "go.mod", "module nebula.dev/nebula\n\ngo 1.22\n")
		}
	}
	t.Setenv("NEBULA_REPO", "")
	// a directory that carries the checkout's files is the extension here: not a root
	ext := t.TempDir()
	fake(ext, true)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	_ = os.Chdir(ext) // the developer stands in the downloaded extension
	if got := repoRoot(ext, ext, "."); got != "" && got == ext || strings.HasPrefix(got, ext) {
		t.Errorf("the extension was taken as the checkout: %q", got)
	}
	// NEBULA_REPO naming the extension, or a directory inside it, is refused too
	t.Setenv("NEBULA_REPO", ext)
	if got := repoRoot(ext, ext, "."); got != "" {
		t.Errorf("NEBULA_REPO=extension: %q", got)
	}
	inner := filepath.Join(ext, "inner")
	fake(inner, true)
	t.Setenv("NEBULA_REPO", inner)
	if got := repoRoot(ext, ext, "."); got != "" {
		t.Errorf("NEBULA_REPO inside the extension: %q", got)
	}
	// a directory with the scripts but no go.mod of this module is not the checkout
	other := t.TempDir()
	fake(other, false)
	t.Setenv("NEBULA_REPO", other)
	if got := repoRoot(t.TempDir(), "."); got != "" {
		t.Errorf("no go.mod: %q", got)
	}
	write(t, other, "go.mod", "module example.com/other\n")
	if got := repoRoot(t.TempDir(), "."); got != "" {
		t.Errorf("another module: %q", got)
	}
	// a checkout above the extension is found, and one named by NEBULA_REPO
	write(t, other, "go.mod", "module nebula.dev/nebula\n")
	child := filepath.Join(other, "work", "my-ext")
	_ = os.MkdirAll(child, 0o755)
	t.Setenv("NEBULA_REPO", "")
	if got := repoRoot(child, child); got != other {
		t.Errorf("the checkout above the extension: %q want %q", got, other)
	}
	t.Setenv("NEBULA_REPO", other)
	if got := repoRoot(t.TempDir(), "."); got != other {
		t.Errorf("NEBULA_REPO: %q", got)
	}
}

// R130-05: a file name that holds terminal escapes is printed quoted, files that were not scanned are counted, and a failed first build says where to look.
func TestValidateQuotesNamesAndCountsUnscannedFiles(t *testing.T) {
	d := goodDir(t)
	write(t, d, "web/x\x1b[2J.pem", "x")
	write(t, d, "web/image.png", "\x00\x01binary")
	var out bytes.Buffer
	err := extValidate([]string{d}, &out)
	if codeOf(err) != 1 {
		t.Fatalf("%v", err)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("the output carries an escape sequence: %q", out.String())
	}
	if !strings.Contains(out.String(), `x\x1b[2J.pem`) || !strings.Contains(out.String(), "1 file(s) were not scanned for secrets") {
		t.Errorf("quoted name and the count of unscanned files: %q", out.String())
	}
	// a directory with no problem still says what it did not scan
	d2 := goodDir(t)
	write(t, d2, "web/pic.png", "\x00\x01binary")
	out.Reset()
	if err := extValidate([]string{d2}, &out); err != nil || !strings.Contains(out.String(), "note: 1 file(s) were not scanned") || !strings.Contains(out.String(), "ok  ") {
		t.Errorf("%v %q", err, out.String())
	}
	if reasonOf(&exitError{code: 1}) != "see the error above" || reasonOf(usageErr("x y")) != "x y" {
		t.Error("reasonOf")
	}
}
