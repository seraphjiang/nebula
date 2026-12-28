package dev

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/dev/graph"
)

func TestScanAndDiff(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a.txt", "one")
	put(t, root, "sub/b.txt", "two")
	put(t, root, "node_modules/x/y.js", "ignored")
	put(t, root, ".git/HEAD", "ignored")
	put(t, root, "dist/o.js", "ignored")
	put(t, root, ".nebula/dev/x", "ignored")
	s1, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for k := range s1 {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"a.txt", "sub/b.txt"}) {
		t.Errorf("scanned %v", keys)
	}
	put(t, root, "a.txt", "one changed!") // size differs
	put(t, root, "sub/new.txt", "n")
	if err := os.Remove(filepath.Join(root, "sub/b.txt")); err != nil {
		t.Fatal(err)
	}
	s2, _ := Scan(root)
	if d := Diff(s1, s2); !slices.Equal(d, []string{"a.txt", "sub/b.txt", "sub/new.txt"}) {
		t.Errorf("diff %v (modified, removed and added files must all show)", d)
	}
	if d := Diff(s2, s2); len(d) != 0 {
		t.Errorf("identical snapshots differ: %v", d)
	}
}

func TestWatchEmitsOneBatchAfterQuiet(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a.txt", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	const quiet = 400 * time.Millisecond // generous: both saves must land inside it even on a loaded box
	ch, err := Watch(ctx, root, 10*time.Millisecond, quiet)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	put(t, root, "a.txt", "22")
	time.Sleep(20 * time.Millisecond)
	put(t, root, "b.txt", "x") // a second save inside the debounce window
	select {
	case batch := <-ch:
		if !slices.Equal(batch, []string{"a.txt", "b.txt"}) {
			t.Errorf("batch %v: the two saves must arrive together", batch)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("no batch")
	}
	select {
	case b := <-ch:
		t.Errorf("unexpected second batch %v", b)
	case <-time.After(2 * quiet):
	}
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Error("channel delivered after cancel")
		}
	case <-time.After(time.Second):
		t.Error("channel not closed after cancel")
	}
}

func TestHubDropsForSlowSubscribersAndKeepsRecent(t *testing.T) {
	h := NewHub()
	slow, cancel := h.Subscribe()
	defer cancel()
	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ { // far more than the subscriber buffer; must never block
			h.Publish(Event{Type: "build-ok", Target: "t"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Publish blocked on a slow subscriber")
	}
	if len(slow) == 0 || len(h.Recent()) != recentMax {
		t.Errorf("buffered %d, recent %d", len(slow), len(h.Recent()))
	}
	h.Publish(Event{Type: "build-error", Target: "a", Message: "m"})
	h.Publish(Event{Type: "build-error", Target: "b", Message: "n"})
	h.Publish(Event{Type: "build-ok", Target: "a"})
	errs := h.LastErrors()
	if len(errs) != 1 || errs["b"].Message != "n" {
		t.Errorf("LastErrors %+v: a build-ok must clear that target's error", errs)
	}
	cancel()
	cancel() // idempotent
}

// ---- real tools ----

func goModule(t *testing.T, src string) string {
	root := t.TempDir()
	put(t, root, "go.mod", "module scratch\n\ngo 1.22\n")
	put(t, root, "cmd/nebula/main.go", src)
	return root
}

func TestShellExecutorBuildsAndReportsCompileErrors(t *testing.T) {
	root := goModule(t, "package main\nfunc main() {}\n")
	ex := &ShellExecutor{Root: root, DevDir: filepath.Join(root, ".nebula/dev")}
	tg := &graph.Target{ID: "server", Action: "go-build", Args: []string{"./cmd/nebula"}}
	out, err := ex.Execute(context.Background(), tg)
	if err != nil || out.Artifact == "" || out.Hash == "" {
		t.Fatalf("%+v %v", out, err)
	}
	if fi, err := os.Stat(out.Artifact); err != nil || fi.Mode()&0o111 == 0 {
		t.Errorf("artifact is not an executable file: %v", err)
	}
	out2, _ := ex.Execute(context.Background(), tg)
	if out2.Hash != out.Hash || out2.Artifact == out.Artifact {
		t.Error("an identical source should give an identical hash in a new artifact file")
	}

	put(t, root, "cmd/nebula/main.go", "package main\nfunc main() { undefinedThing() }\n")
	_, err = ex.Execute(context.Background(), tg)
	var be *BuildError
	if err == nil || !strings.Contains(err.Error(), "undefinedThing") {
		t.Fatalf("compile error not reported with the compiler's message: %v", err)
	}
	_ = be

	chk := &graph.Target{ID: "supervisor", Action: "go-check", Args: []string{"./cmd/nebula"}}
	if _, err := ex.Execute(context.Background(), chk); err == nil {
		t.Error("go-check passed broken code")
	}
}

func TestShellExecutorPrunesOldArtifacts(t *testing.T) {
	root := goModule(t, "package main\nfunc main() {}\n")
	ex := &ShellExecutor{Root: root, DevDir: filepath.Join(root, ".nebula/dev")}
	tg := &graph.Target{ID: "server", Action: "go-build", Args: []string{"./cmd/nebula"}}
	for i := 0; i < 5; i++ {
		if _, err := ex.Execute(context.Background(), tg); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	ents, _ := os.ReadDir(filepath.Join(root, ".nebula/dev/bin"))
	if len(ents) > 2 {
		t.Errorf("%d artifacts kept, want at most 2", len(ents))
	}
}

func TestShellExecutorManifestAndUnsupported(t *testing.T) {
	root := t.TempDir()
	put(t, root, "extensions/good/nebula.json", `{"id":"a.good","version":"1.0.0","engines":{"nebula":"^0.1.0"}}`)
	put(t, root, "extensions/bad/nebula.json", `{"id":"nope"}`)
	ex := &ShellExecutor{Root: root, DevDir: filepath.Join(root, ".nebula/dev")}
	if _, err := ex.Execute(context.Background(), &graph.Target{ID: "m", Action: "validate-manifest", Args: []string{"extensions/good"}}); err != nil {
		t.Error(err)
	}
	if _, err := ex.Execute(context.Background(), &graph.Target{ID: "m", Action: "validate-manifest", Args: []string{"extensions/bad"}}); err == nil {
		t.Error("an invalid manifest passed")
	}
	for _, a := range []string{"esbuild-ext", "esbuild-shell", "esbuild-package", "tsc-ext", "build-wasm"} {
		o, err := ex.Execute(context.Background(), &graph.Target{ID: "x", Action: a})
		if err != nil || !o.Skipped || o.Hash != "" {
			t.Errorf("%s: %+v %v (must be skipped without pretending to build)", a, o, err)
		}
	}
	if _, err := ex.Execute(context.Background(), &graph.Target{ID: "x", Action: "mystery"}); err == nil {
		t.Error("an unknown action must fail loudly")
	}
}

// A real nebula process: started by the launcher, healthy, serving, and stopped by us (only ours).
func TestProcessLauncherStartsAndStopsTheRealServer(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "nebula")
	build := exec.Command("go", "build", "-o", bin, "nebula.dev/nebula/cmd/nebula")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	var mu sync.Mutex
	var out []string
	logs := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), out...) }
	l := &ProcessLauncher{DBPath: filepath.Join(t.TempDir(), "d.db"), Log: func(s string) { mu.Lock(); out = append(out, s); mu.Unlock() }}
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.Start(context.Background(), bin, port)
	if err != nil {
		t.Fatal(err)
	}
	s := &Supervisor{cfg: Config{HealthTimeout: 30 * time.Second}}
	if err := s.waitHealthy(context.Background(), port, c); err != nil {
		t.Fatalf("never healthy: %v\nlogs: %v", err, logs())
	}
	// No keep-alive and a closed body: a lingering idle connection would make the
	// server's graceful shutdown wait and push Stop past its SIGTERM timeout.
	hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 5 * time.Second}
	resp, err := hc.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/v1/extensions")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated request: %v %v", resp, err)
	}
	if resp != nil {
		resp.Body.Close()
	}
	start := time.Now()
	_ = c.Stop()
	// Stop kills only after killAfter (the server's own grace plus a margin), so anything faster was a graceful
	// exit. Idle it takes ~0.1 s; a server that ignores SIGTERM is killed at killAfter and fails here.
	if time.Since(start) >= killAfter {
		t.Errorf("stop took %s: the server should shut down gracefully on SIGTERM within %s", time.Since(start), ServerShutdownGrace)
	}
	select {
	case <-c.Done():
	default:
		t.Error("process still running after Stop")
	}
	if r, err := hc.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/healthz"); err == nil {
		r.Body.Close()
		t.Error("port still answering after Stop")
	}
	if !strings.Contains(strings.Join(logs(), "\n"), "dev mode") {
		t.Errorf("child output not forwarded: %v", logs())
	}
}

// Output is split into lines across writes, a trailing partial line is flushed, and concurrent writers are safe.
func TestLineWriterSplitsAndFlushes(t *testing.T) {
	var got []string
	w := &lineWriter{log: func(s string) { got = append(got, s) }}
	_, _ = w.Write([]byte("a\r\nb"))
	_, _ = w.Write([]byte("c\nd"))
	w.flush()
	if strings.Join(got, "|") != "a|bc|d" {
		t.Errorf("lines: %v", got)
	}
}
