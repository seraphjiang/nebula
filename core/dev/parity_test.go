package dev

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/dev/graph"
)

// M1a.4: what `nebula dev` builds must be what `npm run build` builds. Two scratch copies of the repository: one
// built the way a release is built (scripts/build.mjs + go build), one by the dev executor into .nebula/dev. The
// frontend output, the shell embedded in the binary and the extension assets must be byte identical; the only
// differences are the documented dev-only additions below.

// devOnly is the complete list of differences, each with the reason. The test fails if the dev layout gains or
// loses anything not listed here.
var devOnly = map[string]string{
	"dist/sdk/index.js":  "package build of @nebula/sdk, used to type check extensions; releases bundle the SDK into dist/shell/sdk.js",
	"dist/ui/index.js":   "package build of @nebula/ui, same reason",
	".nebula/dev/bin/":   "the dev server binary (unstripped, one numbered file per build) instead of bin/nebula",
	".nebula/dev/dev.db": "dev state that survives server restarts (created when the server runs)",
}

func repoRootForParity(t *testing.T) string {
	_, f, _, _ := runtime.Caller(0)
	return filepath.Clean(filepath.Join(filepath.Dir(f), "..", ".."))
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	skip := map[string]bool{"node_modules": true, ".git": true, ".claude": true, "dist": true, "bin": true, ".nebula": true, "reports": true, "test-results": true} // reports/ is written by other test groups while this one copies (docs/TEST-RUNNER.md)
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if rel == "." {
			return nil
		}
		top := strings.Split(filepath.ToSlash(rel), "/")[0]
		r := filepath.ToSlash(rel)
		if skip[top] || (strings.HasPrefix(r, "core/server/shellassets/dist/") && !strings.HasSuffix(r, ".gitkeep")) ||
			(strings.HasPrefix(r, "extensions/") && strings.HasSuffix(r, "/web/index.js")) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil // symlinks (including dangling ones) are not part of the build inputs
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, "node_modules"), filepath.Join(dst, "node_modules")); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// hashTree maps slash relative paths under dir to sha256 of their content.
func hashTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		s := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(s[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameTree(t *testing.T, what string, a, b map[string]string) {
	t.Helper()
	var diffs []string
	for k, v := range a {
		if w, ok := b[k]; !ok {
			diffs = append(diffs, k+": only in release")
		} else if w != v {
			diffs = append(diffs, k+": content differs")
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			diffs = append(diffs, k+": only in dev")
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		t.Errorf("%s differs between release and dev builds:\n  %s", what, strings.Join(diffs, "\n  "))
	}
}

func startServer(t *testing.T, bin, home, extDir string, extra ...string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	args := append([]string{"serve", "--dev", "--dev-local-only", "--addr", fmt.Sprintf("127.0.0.1:%d", port), "--home", home, "--extensions", extDir}, extra...)
	cmd := exec.Command(bin, args...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() })
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	for i := 0; i < 100; i++ {
		if r, err := http.Get(url + "/healthz"); err == nil {
			r.Body.Close()
			return url
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("server did not start")
	return ""
}

// approveHello installs the sample extension for the dev tenant: /ext/ serves only what the caller's tenant runs (S-001).
func approveHello(t *testing.T, base string) {
	t.Helper()
	call := func(method, path, body string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer dev-admin")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", fmt.Sprint(time.Now().UnixNano()))
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		if r.StatusCode >= 300 {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("%s %s: %d %s", method, path, r.StatusCode, b)
		}
	}
	call("POST", "/v1/extensions", `{"id":"nebula.hello"}`)
	call("PATCH", "/v1/extensions/nebula.hello", `{"policy":"required","grantPermissions":["kv"]}`)
}

func fetch(t *testing.T, url string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", "Bearer dev-admin")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 {
		t.Fatalf("%s: %d", url, r.StatusCode)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestDevArtifactsMatchTheReleaseBuild(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two copies of the repository")
	}
	root := repoRootForParity(t)
	if _, err := os.Stat(filepath.Join(root, "node_modules", "esbuild")); err != nil {
		t.Skip("node_modules (esbuild) not installed")
	}
	for _, tool := range []string{"node", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not on PATH")
		}
	}
	tmp := t.TempDir()
	rel, dev := filepath.Join(tmp, "release"), filepath.Join(tmp, "dev")
	copyTree(t, root, rel)
	copyTree(t, root, dev)

	// release: exactly what `npm run build` and `npm run build:ext` do
	run(t, rel, "node", "scripts/build.mjs", "shell")
	run(t, rel, "node", "scripts/build.mjs", "ext", "extensions/hello-ext")
	run(t, rel, "go", "build", "-ldflags", "-s -w", "-o", "bin/nebula", "./cmd/nebula")

	// dev: the supervisor's own executor, targets in dependency order
	g, err := graph.Default(dev)
	if err != nil {
		t.Fatal(err)
	}
	ex := &ShellExecutor{Root: dev, DevDir: filepath.Join(dev, ".nebula", "dev")}
	var serverArtifact string
	for _, id := range []string{"sdk", "ui", "shell", "ext:hello-ext:web", "server"} {
		tg, ok := g.Target(id)
		if !ok {
			t.Fatalf("no target %s", id)
		}
		out, err := ex.Execute(context.Background(), tg)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if out.Skipped {
			t.Fatalf("%s was skipped: %s", id, out.Log)
		}
		if id == "server" {
			serverArtifact = out.Artifact
		}
	}

	// 1. same frontend output, same embedded copy, same extension bundle and manifest
	relShell, devShell := hashTree(t, filepath.Join(rel, "dist/shell")), hashTree(t, filepath.Join(dev, "dist/shell"))
	sameTree(t, "dist/shell", relShell, devShell)
	if len(relShell) < 4 {
		t.Fatalf("release shell looks empty: %v", relShell)
	}
	sameTree(t, "embedded shell (core/server/shellassets/dist)", hashTree(t, filepath.Join(rel, "core/server/shellassets/dist")), hashTree(t, filepath.Join(dev, "core/server/shellassets/dist")))
	for _, f := range []string{"extensions/hello-ext/web/index.js", "extensions/hello-ext/nebula.json", "extensions/hello-ext/web/style.css"} {
		a, b := hashTree(t, filepath.Dir(filepath.Join(rel, f))), hashTree(t, filepath.Dir(filepath.Join(dev, f)))
		if a[filepath.Base(f)] == "" || a[filepath.Base(f)] != b[filepath.Base(f)] {
			t.Errorf("%s differs between release and dev (%q vs %q)", f, a[filepath.Base(f)], b[filepath.Base(f)])
		}
	}

	// 2. the dev layout contains nothing beyond the documented additions
	extra := map[string]bool{}
	for p := range hashTree(t, filepath.Join(dev, "dist")) {
		if !strings.HasPrefix(p, "shell/") {
			extra["dist/"+p] = true
		}
	}
	for p := range hashTree(t, filepath.Join(dev, ".nebula")) {
		if strings.HasPrefix(p, "dev/bin/") {
			extra[".nebula/dev/bin/"] = true
		} else {
			extra[".nebula/"+p] = true
		}
	}
	// the dev server also creates dev.db when it runs; it is listed as documented but only appears after a run
	delete(devOnly, ".nebula/dev/dev.db")
	for p := range extra {
		if _, ok := devOnly[p]; !ok {
			t.Errorf("dev layout has an undocumented addition: %s", p)
		}
	}
	for p := range devOnly {
		if !extra[p] {
			t.Errorf("documented dev-only entry %s is not produced any more; update devOnly", p)
		}
	}
	if _, err := os.Stat(filepath.Join(rel, "bin/nebula")); err != nil {
		t.Fatal(err)
	}

	// 3. the two binaries serve the same shell and extension assets, whether the shell is embedded or read from disk
	relURL := startServer(t, filepath.Join(rel, "bin/nebula"), t.TempDir(), filepath.Join(rel, "extensions"))
	devEmbedded := startServer(t, serverArtifact, t.TempDir(), filepath.Join(dev, "extensions"))
	devLive := startServer(t, serverArtifact, t.TempDir(), filepath.Join(dev, "extensions"), "--shell-dir", filepath.Join(dev, "dist/shell"))
	for _, u := range []string{relURL, devEmbedded, devLive} {
		approveHello(t, u)
	}
	paths := []string{"/", "/ext/nebula.hello/0.1.0/web/index.js", "/ext/nebula.hello/0.1.0/web/style.css"}
	for name := range relShell {
		if name != "index.html" {
			paths = append(paths, "/_shell/"+name)
		}
	}
	sort.Strings(paths)
	for _, p := range paths {
		want := fetch(t, relURL+p)
		if got := fetch(t, devEmbedded+p); got != want {
			t.Errorf("%s: dev binary (embedded shell) serves different bytes than the release binary", p)
		}
		if got := fetch(t, devLive+p); got != want {
			t.Errorf("%s: dev server with --shell-dir serves different bytes than the release binary", p)
		}
	}
}
