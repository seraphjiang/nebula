package dev

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/dev/graph"
)

// ---- fakes ----

type fakeExec struct {
	mu    sync.Mutex
	ran   []string
	fail  map[string]string // target -> error text
	same  map[string]string // target -> fixed output hash (to model identical output)
	skip  map[string]bool
	count int
}

func (f *fakeExec) Execute(_ context.Context, t *graph.Target) (Output, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ran = append(f.ran, t.ID)
	f.count++
	if msg, bad := f.fail[t.ID]; bad {
		return Output{Log: msg}, &BuildError{Target: t.ID, Log: msg}
	}
	if f.skip[t.ID] {
		return Output{Skipped: true, Log: "no builder"}, nil
	}
	h := fmt.Sprintf("%s-out-%d", t.ID, f.count)
	if fixed, ok := f.same[t.ID]; ok {
		h = fixed
	}
	o := Output{Hash: h}
	if t.Action == "go-build" {
		o.Artifact = fmt.Sprintf("server-binary-%d", f.count)
	}
	return o, nil
}

func (f *fakeExec) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.ran
	f.ran = nil
	return r
}

type fakeChild struct {
	srv      *http.Server
	done     chan struct{}
	once     sync.Once
	artifact string
}

func (c *fakeChild) Stop() error           { c.once.Do(func() { _ = c.srv.Close(); close(c.done) }); return nil }
func (c *fakeChild) Done() <-chan struct{} { return c.done }
func (c *fakeChild) stopped() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

type fakeLauncher struct {
	mu         sync.Mutex
	children   []*fakeChild
	unhealthy  bool
	exitAtOnce bool
}

func (l *fakeLauncher) Start(_ context.Context, artifact string, port int) (Child, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	unhealthy := l.unhealthy
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if unhealthy {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { _, _ = fmt.Fprint(w, "served-by="+artifact) })
	c := &fakeChild{srv: &http.Server{Handler: mux}, done: make(chan struct{}), artifact: artifact}
	go func() { _ = c.srv.Serve(ln) }()
	if l.exitAtOnce {
		go c.Stop()
	}
	l.children = append(l.children, c)
	return c, nil
}

func (l *fakeLauncher) starts() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.children) }

// ---- scratch repository with the layout the default graph expects ----

func put(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func scratchRepo(t *testing.T) string {
	root := t.TempDir()
	for rel, c := range map[string]string{
		"go.mod": "module x", "go.sum": "", "cmd/nebula/main.go": "package main", "core/server/a.go": "package a",
		"api/openapi.yaml": "openapi: 3.1.0", "schema/s.json": "{}", "packages/sdk/src/index.ts": "export {}",
		"packages/ui/src/a.tsx": "export {}", "core/web/shell/main.ts": "export {}",
		"extensions/hello-ext/web/src/index.ts": "export default {}", "extensions/hello-ext/server/main.go": "package main",
		"extensions/hello-ext/nebula.json": `{"id":"nebula.hello","version":"0.1.0","engines":{"nebula":"^0.1.0"}}`,
		"docs/x.md":                        "# docs", "tests/contract/check.mjs": "//", "core/dev/x.go": "package dev",
	} {
		put(t, root, rel, c)
	}
	return root
}

type rig struct {
	t    *testing.T
	root string
	ex   *fakeExec
	ln   *fakeLauncher
	sup  *Supervisor
	ts   *httptest.Server
}

func newRig(t *testing.T) *rig {
	t.Helper()
	root := scratchRepo(t)
	g, err := graph.Default(root)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, root: root, ex: &fakeExec{fail: map[string]string{}, same: map[string]string{}, skip: map[string]bool{}}, ln: &fakeLauncher{}}
	r.sup = New(Config{Root: root, Graph: g, Exec: r.ex, Launcher: r.ln, HealthTimeout: 400 * time.Millisecond})
	r.ts = httptest.NewServer(r.sup.Handler())
	t.Cleanup(func() {
		r.ts.Close()
		r.sup.Stop()
		for _, c := range r.ln.children {
			c.Stop()
		}
	})
	if err := r.sup.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) get(path string) (int, string) {
	resp, err := http.Get(r.ts.URL + path)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func (r *rig) change(rel, content string) {
	r.t.Helper()
	put(r.t, r.root, rel, content)
	r.sup.Handle(context.Background(), []string{rel})
}

func (r *rig) events(typ string) []Event {
	var out []Event
	for _, e := range r.sup.Hub().Recent() {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (r *rig) servedBy() string {
	_, body := r.get("/")
	return strings.TrimPrefix(body, "served-by=")
}

// ---- tests ----

func TestStartBuildsEverythingOnceAndServes(t *testing.T) {
	r := newRig(t)
	if r.ln.starts() != 1 {
		t.Fatalf("server started %d times", r.ln.starts())
	}
	if code, body := r.get("/"); code != 200 || !strings.HasPrefix(body, "served-by=server-binary-") {
		t.Errorf("%d %q", code, body)
	}
	if len(r.events("ready")) != 1 {
		t.Error("no ready event")
	}
	r.ex.take()
	// nothing changed: handling a no-op batch must not run anything
	r.sup.Handle(context.Background(), []string{"core/server/a.go"})
	if ran := r.ex.take(); len(ran) != 0 {
		t.Errorf("an unchanged file rebuilt %v", ran)
	}
}

func TestServerChangeRestartsWithoutDroppingRequests(t *testing.T) {
	r := newRig(t)
	r.ex.take()
	first := r.servedBy()

	var bad atomic.Int32
	var total atomic.Int32
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			resp, err := http.Get(r.ts.URL + "/")
			total.Add(1)
			if err != nil || resp.StatusCode != 200 {
				bad.Add(1)
			}
			if resp != nil {
				resp.Body.Close()
			}
		}
	}()
	time.Sleep(30 * time.Millisecond)
	r.change("core/server/a.go", "package a // v2")
	time.Sleep(30 * time.Millisecond)
	close(stop)
	wg.Wait()

	if ran := r.ex.take(); !slices.Equal(ran, []string{"server"}) {
		t.Errorf("ran %v, want only the server", ran)
	}
	if now := r.servedBy(); now == first || r.ln.starts() != 2 {
		t.Errorf("not restarted: %s -> %s (%d starts)", first, now, r.ln.starts())
	}
	if !r.ln.children[0].stopped() || r.ln.children[1].stopped() {
		t.Error("old instance must be stopped and the new one running")
	}
	if bad.Load() != 0 || total.Load() < 10 {
		t.Errorf("%d of %d requests failed during the restart", bad.Load(), total.Load())
	}
	if len(r.events("server-restarted")) != 2 { // initial start and the restart
		t.Errorf("server-restarted events: %d", len(r.events("server-restarted")))
	}
}

func TestDocsAndTestsDoNothing(t *testing.T) {
	r := newRig(t)
	r.ex.take()
	r.change("docs/x.md", "# changed")
	r.change("core/server/a_test.go", "package a")
	if ran := r.ex.take(); len(ran) != 0 || r.ln.starts() != 1 {
		t.Errorf("ran %v, starts %d", ran, r.ln.starts())
	}
}

func TestFailedBuildKeepsServingTheLastGoodServer(t *testing.T) {
	r := newRig(t)
	good := r.servedBy()
	r.ex.fail["server"] = "core/server/a.go:3:1: syntax error <unexpected }>"
	r.change("core/server/a.go", "package a // broken")

	if r.servedBy() != good || r.ln.starts() != 1 || r.ln.children[0].stopped() {
		t.Fatal("the running server was disturbed by a failed build")
	}
	errs := r.sup.Hub().LastErrors()
	if e, ok := errs["server"]; !ok || !strings.Contains(e.Message, "syntax error") {
		t.Fatalf("no build-error for the server: %+v", errs)
	}
	_, status := r.get("/__dev/status")
	if !strings.Contains(status, "syntax error") {
		t.Errorf("status lacks the error: %s", status)
	}
	// fix it: the error clears and the new build takes over
	delete(r.ex.fail, "server")
	r.change("core/server/a.go", "package a // fixed")
	if len(r.sup.Hub().LastErrors()) != 0 {
		t.Errorf("error not cleared: %+v", r.sup.Hub().LastErrors())
	}
	if r.servedBy() == good || r.ln.starts() != 2 {
		t.Error("fixed build not running")
	}
}

func TestUnhealthyNewServerIsRejectedAndOldKeepsServing(t *testing.T) {
	r := newRig(t)
	good := r.servedBy()
	r.ln.unhealthy = true
	r.change("core/server/a.go", "package a // crashes on boot")
	if r.servedBy() != good {
		t.Fatal("traffic moved to a server that never became healthy")
	}
	if !r.ln.children[1].stopped() {
		t.Error("the unhealthy instance was left running")
	}
	if e, ok := r.sup.Hub().LastErrors()["server"]; !ok || !strings.Contains(e.Message, "healthy") {
		t.Errorf("error not reported: %+v", r.sup.Hub().LastErrors())
	}
	r.ln.unhealthy = false
	r.change("core/server/a.go", "package a // fixed boot")
	if r.servedBy() == good || len(r.sup.Hub().LastErrors()) != 0 {
		t.Error("did not recover after the fix")
	}
}

func TestServerThatExitsImmediatelyIsReported(t *testing.T) {
	r := newRig(t)
	good := r.servedBy()
	r.ln.exitAtOnce = true
	r.change("core/server/a.go", "package a // exits")
	if r.servedBy() != good {
		t.Error("traffic moved to a dead server")
	}
	if e := r.sup.Hub().LastErrors()["server"]; !strings.Contains(e.Message, "exited") && !strings.Contains(e.Message, "healthy") {
		t.Errorf("%+v", e)
	}
}

func TestExtensionWebChangeHotSwapsOnlyThatExtension(t *testing.T) {
	r := newRig(t)
	r.ex.take()
	r.change("extensions/hello-ext/web/src/index.ts", "export default { v: 2 }")
	ran := r.ex.take()
	slices.Sort(ran)
	if !slices.Equal(ran, []string{"ext:hello-ext:types", "ext:hello-ext:web"}) {
		t.Errorf("ran %v", ran)
	}
	sw := r.events("hot-swap")
	if len(sw) != 1 || sw[0].Extension != "nebula.hello" {
		t.Errorf("hot-swap events: %+v", sw)
	}
	if r.ln.starts() != 1 || len(r.events("reload-shell")) != 0 {
		t.Error("an extension change must not restart the server or reload the shell")
	}
}

func TestSDKChangeReloadsShellAndOnlyTypeChecksExtensions(t *testing.T) {
	r := newRig(t)
	r.ex.take()
	r.change("packages/sdk/src/index.ts", "export const v = 2")
	ran := strings.Join(r.ex.take(), ",")
	for _, want := range []string{"sdk", "ui", "shell", "contract", "ext:hello-ext:types"} {
		if !strings.Contains(ran, want) {
			t.Errorf("%s did not run: %s", want, ran)
		}
	}
	if strings.Contains(ran, "ext:hello-ext:web") || strings.Contains(ran, "server") {
		t.Errorf("rebuilt too much: %s", ran)
	}
	if len(r.events("reload-shell")) != 1 || r.ln.starts() != 1 {
		t.Error("expected exactly one shell reload and no server restart")
	}
}

func TestIdenticalServerBinaryIsNotRestarted(t *testing.T) {
	r := newRig(t)
	r.ex.same["server"] = "same-binary"
	r.change("core/server/a.go", "package a // first edit") // output hash changes from the initial one: restart
	starts := r.ln.starts()
	r.change("core/server/a.go", "package a // comment only") // same binary: no restart
	if r.ln.starts() != starts {
		t.Errorf("restarted although the binary did not change (%d -> %d)", starts, r.ln.starts())
	}
}

func TestUnknownFileIsReportedAndNothingBreaks(t *testing.T) {
	r := newRig(t)
	r.ex.take()
	r.change("brand/new/thing.txt", "?")
	if w := r.events("warning"); len(w) != 1 || !strings.Contains(w[0].Message, "brand/new/thing.txt") {
		t.Errorf("warnings: %+v", w)
	}
	if ran := r.ex.take(); len(ran) != 0 {
		t.Errorf("hashes are unchanged, nothing should run: %v", ran)
	}
}

func TestSkippedTargetsFireNoReactions(t *testing.T) {
	r := newRig(t)
	r.ex.skip["ext:hello-ext:web"] = true
	r.change("extensions/hello-ext/web/src/index.ts", "export default { v: 3 }")
	if len(r.events("hot-swap")) != 0 {
		t.Error("hot-swap announced for a build that never happened")
	}
}

func TestSupervisorOwnCodeAsksForARestart(t *testing.T) {
	r := newRig(t)
	r.change("core/dev/x.go", "package dev // edited")
	if len(r.events("supervisor-stale")) != 1 || r.ln.starts() != 1 {
		t.Errorf("events %+v starts %d", r.events("supervisor-stale"), r.ln.starts())
	}
}

func TestManifestChangeRefreshesBoot(t *testing.T) {
	r := newRig(t)
	r.change("extensions/hello-ext/nebula.json", `{"id":"nebula.hello","version":"0.1.1","engines":{"nebula":"^0.1.0"}}`)
	if len(r.events("refresh-boot")) != 1 || len(r.events("hot-swap")) != 0 {
		t.Errorf("%+v", r.events("refresh-boot"))
	}
}

func TestBuildErrorPageEscapesCompilerOutput(t *testing.T) {
	r := newRig(t)
	r.sup.Stop() // no server: the proxy shows the building page
	r.ex.fail["server"] = `a.go:1: cannot use <script>alert(1)</script> here`
	r.sup.Hub().Publish(Event{Type: "build-error", Target: "server", Message: r.ex.fail["server"]})
	code, body := r.get("/")
	if code != http.StatusServiceUnavailable || strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;") {
		t.Errorf("%d %s", code, body)
	}
	if !strings.Contains(body, `http-equiv=refresh`) {
		t.Error("page does not retry by itself")
	}
}

func TestEventStreamDeliversCurrentErrorsAndLiveEvents(t *testing.T) {
	r := newRig(t)
	r.sup.Hub().Publish(Event{Type: "build-error", Target: "contract", Message: "schema broken"})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", r.ts.URL+"/__dev/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	got := make(chan string, 8)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				got <- string(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var all string
	wait := func(sub string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for !strings.Contains(all, sub) {
			select {
			case s := <-got:
				all += s
			case <-deadline:
				t.Fatalf("never saw %q in %q", sub, all)
			}
		}
	}
	wait("schema broken") // a page that connects late still learns what is broken
	r.sup.Hub().Publish(Event{Type: "reload-shell"})
	wait("event: reload-shell")
}

func TestServeAppliesBatchesFromTheWatcher(t *testing.T) {
	r := newRig(t)
	first := r.servedBy()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The quiet window is generous so that the three writes below land inside it even when the box is so
	// loaded that a write stalls for a while; it must still be what coalesces them into one restart.
	const quiet = 400 * time.Millisecond
	changes, err := Watch(ctx, r.root, 15*time.Millisecond, quiet)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { r.sup.Serve(ctx, changes); close(done) }()
	time.Sleep(60 * time.Millisecond)
	// a burst of saves, as an editor or formatter would do
	put(t, r.root, "core/server/a.go", "package a // one")
	put(t, r.root, "core/server/b.go", "package a // two")
	put(t, r.root, "core/server/c.go", "package a // three")
	deadline := time.Now().Add(15 * time.Second)
	for r.servedBy() == first && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if r.servedBy() == first {
		t.Fatal("file change never reached the running server")
	}
	time.Sleep(2 * quiet) // a split burst would have produced its second restart by now
	if r.ln.starts() != 2 {
		t.Errorf("a burst of three saves caused %d restarts, want 1", r.ln.starts()-1)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("Serve did not return after cancel")
	}
}

// An edit made while the initial start is still in progress (here: inside OnReady, after the server answers) must be built.
// Regression: the watcher used to take its baseline after Start, so such an edit was absorbed and never rebuilt, which
// made the dev e2e tests flaky once OnReady (core extension provisioning) got slower.
func TestEditDuringStartupIsNotLost(t *testing.T) {
	root := scratchRepo(t)
	g, err := graph.Default(root)
	if err != nil {
		t.Fatal(err)
	}
	ex := &fakeExec{fail: map[string]string{}, same: map[string]string{}, skip: map[string]bool{}}
	ln := &fakeLauncher{}
	const web = "extensions/hello-ext/web/src/index.ts"
	sup := New(Config{Root: root, Graph: g, Exec: ex, Launcher: ln, HealthTimeout: 400 * time.Millisecond,
		OnReady: func(context.Context, int) { put(t, root, web, "export default { broken: ") }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Cleanup(func() {
		sup.Stop()
		for _, c := range ln.children {
			c.Stop()
		}
	})
	if err := sup.StartWatching(ctx, 15*time.Millisecond, 40*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	ex.take() // the initial build
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if slices.Contains(ex.take(), "ext:hello-ext:web") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("an edit made during startup was never built")
}

func TestBuildErrorTypeMessage(t *testing.T) {
	err := error(&BuildError{Target: "x", Log: "boom"})
	var be *BuildError
	if !errors.As(err, &be) || !strings.Contains(err.Error(), "boom") {
		t.Error("BuildError does not carry its log")
	}
}

// Undoing a broken edit returns the inputs to the last good build. The error must still clear (build-ok), or the
// overlay would stay up over a working tree.
func TestRevertingABrokenEditClearsTheError(t *testing.T) {
	r := newRig(t)
	const src = "extensions/hello-ext/web/src/index.ts"
	r.ex.fail["ext:hello-ext:web"] = "syntax error"
	r.change(src, "export default { broken: true")
	if len(r.sup.Hub().LastErrors()) == 0 {
		t.Fatal("setup: expected a build error")
	}
	delete(r.ex.fail, "ext:hello-ext:web")
	r.change(src, "export default {}") // byte for byte the content of the last good build
	if errs := r.sup.Hub().LastErrors(); len(errs) != 0 {
		t.Fatalf("error still showing after the edit was undone: %+v", errs)
	}
}

func TestDevProxyServesClientMarksDevAndStatus(t *testing.T) {
	r := newRig(t)
	resp, err := http.Get(r.ts.URL + "/__dev/client.js")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "javascript") || !strings.Contains(string(b), "createDevClient") {
		t.Fatalf("client.js: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var marked bool
	for _, c := range resp.Cookies() {
		marked = marked || (c.Name == "nebula-dev" && c.Value == "1" && !c.HttpOnly)
	}
	if !marked {
		t.Error("the dev proxy must mark itself with the nebula-dev cookie the shell looks for")
	}
	_, status := r.get("/__dev/status")
	if !strings.Contains(status, `"dev":true`) {
		t.Errorf("status: %s", status)
	}
}
