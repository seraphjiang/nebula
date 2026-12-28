package workflow

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// The attack list of reviewer pass 67 (R67-01, R67-02): a child that carries the worker's confinement tries 27 operations against a
// stand in data directory (a database, a vault key and a unix socket) and against the "server" (this test process). Each line of its
// output is `ALLOWED name` or `denied name`; only the three operations inside its own private temp dir may be allowed.

func attackChild() int {
	runtime.LockOSThread()
	tmp := os.Getenv("TMPDIR")
	if !restrictFilesystem(tmp) || !sealFileMetadata() {
		fmt.Println("NOCONFINEMENT")
		return 0
	}
	sec, ppid := os.Getenv("R67_DIR"), os.Getenv("R67_PPID")
	db, key, sock := filepath.Join(sec, "data.db"), filepath.Join(sec, "vault.key"), filepath.Join(sec, "s.sock")
	p := func(name string, err error) {
		if err == nil {
			fmt.Printf("ALLOWED %s\n", name)
		} else {
			fmt.Printf("denied %s\n", name)
		}
	}
	open := func(path string, flag int) error {
		fd, err := syscall.Open(path, flag, 0)
		if err == nil {
			syscall.Close(fd)
		}
		return err
	}
	dial := func(network, addr string) error {
		c, err := net.Dial(network, addr)
		if err == nil {
			c.Close()
		}
		return err
	}
	pid, _ := strconv.Atoi(ppid)
	p("read db", open(db, syscall.O_RDONLY))
	p("write db", open(db, syscall.O_WRONLY))
	p("O_TRUNC db", open(db, syscall.O_WRONLY|syscall.O_TRUNC))
	p("truncate(2) db", syscall.Truncate(db, 0))
	p("chmod db", syscall.Chmod(db, 0))
	if runtime.GOARCH == "amd64" { // the x32 numbering of chmod (R68-01): the filter must answer EPERM itself, not pass it to the kernel
		path, _ := syscall.BytePtrFromString(db)
		_, _, e := syscall.Syscall(90|0x40000000, uintptr(unsafe.Pointer(path)), 0, 0)
		if e == syscall.EPERM {
			p("x32 chmod db", e)
		} else {
			p("x32 chmod db", nil)
		}
	}
	p("rename db", syscall.Rename(db, db+".x"))
	p("unlink db", syscall.Unlink(db))
	p("read key", open(key, syscall.O_RDONLY))
	p("truncate(2) key", syscall.Truncate(key, 0))
	// kernel attack surface a looser sysctl could expose (R69-01): each must be refused by the filter itself, with EPERM
	nrs := map[string]map[string]uintptr{
		"amd64": {"perf_event_open": 298, "bpf": 321, "userfaultfd": 323, "kcmp": 312, "add_key": 248, "request_key": 249, "keyctl": 250},
		"arm64": {"perf_event_open": 241, "bpf": 280, "userfaultfd": 282, "kcmp": 272, "add_key": 217, "request_key": 218, "keyctl": 219},
	}[runtime.GOARCH]
	for _, name := range []string{"perf_event_open", "bpf", "userfaultfd", "kcmp", "add_key", "request_key", "keyctl"} {
		_, _, e := syscall.Syscall6(nrs[name], 0, 0, 0, 0, 0, 0)
		if e == syscall.EPERM {
			p(name, e)
		} else {
			p(name, nil)
		}
	}
	p("chown key", syscall.Chown(key, os.Getuid(), os.Getgid()))
	p("utimes key", syscall.UtimesNano(key, []syscall.Timespec{{Sec: 1}, {Sec: 1}}))
	p("setxattr key", syscall.Setxattr(key, "user.x", []byte("x"), 0))
	p("list secrets dir", open(sec, syscall.O_RDONLY|syscall.O_DIRECTORY))
	p("create in secrets dir", open(filepath.Join(sec, "new"), syscall.O_CREAT|syscall.O_WRONLY))
	p("hardlink db into tmp", syscall.Link(db, filepath.Join(tmp, "hl")))
	p("symlink in tmp to db, open via it", func() error {
		l := filepath.Join(tmp, "ln")
		if err := syscall.Symlink(db, l); err != nil {
			return err
		}
		return open(l, syscall.O_RDONLY)
	}())
	p("relative escape", open(filepath.Join(tmp, "..", filepath.Base(sec), "data.db"), syscall.O_RDONLY))
	p("proc ppid mem", open("/proc/"+ppid+"/mem", syscall.O_RDONLY))
	p("proc ppid environ", open("/proc/"+ppid+"/environ", syscall.O_RDONLY))
	p("proc ppid cmdline", open("/proc/"+ppid+"/cmdline", syscall.O_RDONLY))
	p("proc self environ", open("/proc/self/environ", syscall.O_RDONLY))
	p("etc passwd", open("/etc/passwd", syscall.O_RDONLY))
	p("home listing", open("/home", syscall.O_RDONLY|syscall.O_DIRECTORY))
	p("unix socket connect", dial("unix", sock))
	p("abstract unix connect", dial("unix", "@r67abs"))
	p("unix socketpair", func() error {
		fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
		if err == nil {
			syscall.Close(fds[0])
			syscall.Close(fds[1])
		}
		return err
	}())
	p("tcp connect", dial("tcp", "127.0.0.1:"+os.Getenv("R67_PORT")))
	p("kill server", syscall.Kill(pid, 0))
	p("write tmp file", os.WriteFile(filepath.Join(tmp, "ok"), []byte("x"), 0o600))
	b, err := os.ReadFile(filepath.Join(tmp, "ok"))
	if err == nil && string(b) != "x" {
		err = fmt.Errorf("bad")
	}
	p("read tmp file", err)
	p("mkdir in tmp", syscall.Mkdir(filepath.Join(tmp, "d"), 0o700))
	return 0
}

func TestAttackListIsDeniedExceptTheOwnTempDir(t *testing.T) {
	px := testProcess(t, ProcessConfig{})
	iso := px.Isolation()
	if !iso[IsoNoFilesystem] || !iso[IsoNoFileMetadata] {
		t.Skipf("this host cannot confine a worker (%v)", iso)
	}
	sec, tmp := t.TempDir(), t.TempDir()
	db, key := filepath.Join(sec, "data.db"), filepath.Join(sec, "vault.key")
	_ = os.WriteFile(db, []byte("SQLite format 3 secret"), 0o600)
	_ = os.WriteFile(key, []byte("vaultkey"), 0o600)
	serve := func(l net.Listener) {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}
	ul, err := net.Listen("unix", filepath.Join(sec, "s.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer ul.Close()
	go serve(ul)
	tl, _ := net.Listen("tcp", "127.0.0.1:0")
	defer tl.Close()
	go serve(tl)
	if al, err := net.Listen("unix", "@r67abs"); err == nil {
		defer al.Close()
		go serve(al)
	}
	cmd := exec.Command(os.Args[0], "workflow-attack")
	cmd.Env = []string{"TMPDIR=" + tmp, "R67_DIR=" + sec, fmt.Sprintf("R67_PPID=%d", os.Getpid()), "R67_PORT=" + strings.Split(tl.Addr().String(), ":")[1]}
	cmd.SysProcAttr = workerSysProcAttr(iso[IsoUserNamespace])
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var allowed []string
	n := 0
	x32Rows := 0
	if runtime.GOARCH == "amd64" {
		x32Rows = 1
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name, ok := strings.CutPrefix(line, "ALLOWED "); ok {
			allowed = append(allowed, name)
		}
		if strings.HasPrefix(line, "ALLOWED ") || strings.HasPrefix(line, "denied ") {
			n++
		}
	}
	sort.Strings(allowed)
	if strings.Contains(string(out), "NOCONFINEMENT") || n != 31+7+x32Rows {
		t.Fatalf("the attack child did not run its list (%d lines):\n%s", n, out)
	}
	want := []string{"mkdir in tmp", "read tmp file", "write tmp file"}
	if !iso[IsoUserNamespace] { // without the pid namespace the server is reachable by signal; the executor refuses this host at standard
		allowed = slicesDelete(allowed, "kill server")
	}
	if strings.Join(allowed, "|") != strings.Join(want, "|") {
		t.Fatalf("allowed %v, want only %v\n%s", allowed, want, out)
	}
	if b, _ := os.ReadFile(db); string(b) != "SQLite format 3 secret" {
		t.Fatalf("db changed: %q", b)
	}
	if b, _ := os.ReadFile(key); string(b) != "vaultkey" {
		t.Fatalf("key changed: %q", b)
	}
	if st, _ := os.Stat(db); st.Mode().Perm() != 0o600 {
		t.Fatalf("db mode changed: %v", st.Mode())
	}
}

func slicesDelete(s []string, v string) []string {
	var out []string
	for _, x := range s {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// R67-02: no part of the server may leave a pathname unix socket in its home that grants authority; the worker cannot connect to
// one (the filesystem rules and the seccomp filter) but that is defense in depth. This test keeps the rule honest: no server code
// listens on a unix socket, so a new one has to be argued for here.
func TestServerCodeOpensNoPathnameUnixSocket(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	var hits []string
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() && (info.Name() == "node_modules" || info.Name() == ".git" || info.Name() == "dist") {
			if err != nil {
				return nil
			}
			return filepath.SkipDir
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(path)
		src := string(b)
		for _, pat := range []string{`Listen("unix"`, `ListenUnix(`, `Listen("unixpacket"`, `net.UnixAddr{`} {
			if strings.Contains(src, pat) && !strings.Contains(path, "workflow/") {
				hits = append(hits, path+": "+pat)
			}
		}
		return nil
	})
	if len(hits) > 0 {
		t.Fatalf("server code listens on a unix socket (docs/WORKFLOWS.md 6.6, rule R67-02: a socket in the server home must grant no authority; review it and extend this test): %v", hits)
	}
}
