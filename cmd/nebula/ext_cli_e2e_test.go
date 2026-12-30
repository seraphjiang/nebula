package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// buildTestBinary builds the binary once for a test and makes the harness and `ext dev` use it (NEBULA_BIN).
func buildTestBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and starts the real binary")
	}
	bin := filepath.Join(t.TempDir(), "nebula")
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-o", bin, ".")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Setenv("NEBULA_BIN", bin) // the harness
	extDevBinary = bin          // `ext dev` never reads NEBULA_BIN (R130-01)
	t.Cleanup(func() { extDevBinary = "" })
	return bin
}

func needBuildTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("needs Node.js for `nebula ext build`")
	}
	if repoRoot("", ".") == "" {
		t.Skip("needs the Nebula checkout for `nebula ext build`")
	}
}

// X5 end to end: scaffold an extension, validate (it needs its build), build it with the repository's esbuild, validate again, pack, sign with a key file, verify,
// and install the result on a real test server that trusts the publisher key. The directory is made by this test and nothing else is removed.
func TestExtAuthorFlowOnARealServer(t *testing.T) {
	needBuildTools(t)
	buildTestBinary(t)
	work := t.TempDir()
	var out bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		return runExt(args, &out)
	}
	dir := filepath.Join(work, "flow-ext")
	if err := run("new", "flow-ext", "--publisher", "acme", "--out", dir); err != nil {
		t.Fatal(err)
	}
	if err := run("validate", dir); codeOf(err) != 1 || !strings.Contains(out.String(), "run nebula ext build first") {
		t.Fatalf("an unbuilt scaffold must fail validation with the way out: %v %s", err, out.String())
	}
	if err := run("build", dir); err != nil || !strings.Contains(out.String(), "index.js") {
		t.Fatalf("build: %v %s", err, out.String())
	}
	if err := run("validate", dir); err != nil {
		t.Fatalf("validate after build: %v %s", err, out.String())
	}
	prefix := filepath.Join(work, "pub")
	if err := run("keygen", "--out", prefix); err != nil {
		t.Fatal(err)
	}
	arch, arch2 := filepath.Join(work, "a.nebulaext"), filepath.Join(work, "b.nebulaext")
	if err := run("pack", dir, "--out", arch); err != nil {
		t.Fatal(err)
	}
	if err := run("pack", dir, "--out", arch2); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(arch)
	b, _ := os.ReadFile(arch2)
	if !bytes.Equal(a, b) {
		t.Fatal("pack is not deterministic")
	}
	if err := run("sign", arch, "--key", prefix+".key"); err != nil {
		t.Fatal(err)
	}
	if err := run("verify", arch, "--trust", prefix+".pub"); err != nil || !strings.Contains(out.String(), "signature ok") {
		t.Fatalf("verify: %v %s", err, out.String())
	}
	if err := run("scan", dir); err != nil {
		t.Logf("scan: %v", err) // informational: the scanner has its own tests
	}

	s := startAuthzServer(t)
	admin := s.Login("admin", "local")
	pub, _ := os.ReadFile(prefix + ".pub")
	lines := strings.Split(strings.TrimSpace(string(pub)), "\n")
	key := strings.TrimSpace(lines[len(lines)-1])
	s.mustStatus(t, "trust the publisher key", s.Do("POST", "/v1/store/trust", admin, map[string]any{"publicKey": key, "label": "acme"}), 201)
	t.Setenv("NEBULA_TOKEN", admin)
	t.Setenv("NEBULA_URL", s.Base)
	if err := run("publish", arch); err != nil || !strings.Contains(out.String(), "dry run") {
		t.Fatalf("publish dry run: %v %s", err, out.String())
	}
	if r := s.Do("GET", "/v1/extensions/acme.flow-ext", admin, nil); r.Status != 404 {
		t.Fatalf("a dry run must not install or upload anything: %d", r.Status)
	}
	if err := run("install", "--server", s.Base, "--file", arch, "--sig", arch+".minisig", "--grant", "kv"); err != nil || !strings.Contains(out.String(), "installed acme.flow-ext@0.1.0") || !strings.Contains(out.String(), "signed=true") {
		t.Fatalf("install: %v %s", err, out.String())
	}
	if r := s.Do("GET", "/v1/extensions/acme.flow-ext", admin, nil); r.Status != 200 {
		t.Fatalf("the installed extension: %d %s", r.Status, r.Raw)
	}
	// and a tampered package is refused by the same server
	a[len(a)/2] ^= 0xff
	bad := filepath.Join(work, "bad.nebulaext")
	_ = os.WriteFile(bad, a, 0o644)
	_ = os.WriteFile(bad+".minisig", readFileT(t, arch+".minisig"), 0o644)
	if err := run("install", "--server", s.Base, "--file", bad, "--sig", bad+".minisig"); err == nil {
		t.Fatal("a tampered package was installed")
	}
}

func readFileT(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// ext dev: a throw away server with the extension enabled, its URL printed, stopped and cleaned up on interrupt (here: the context), and only the temp directory
// it made removed.
func TestExtDevServesAndCleansUp(t *testing.T) {
	needBuildTools(t)
	buildTestBinary(t)
	work := t.TempDir()
	dir := filepath.Join(work, "dev-ext")
	if err := runExt([]string{"new", "dev-ext", "--out", dir}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	before := tempDevDirs(t)
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var out bytes.Buffer
	w := writerFunc(func(p []byte) (int, error) { mu.Lock(); defer mu.Unlock(); return out.Write(p) })
	done := make(chan error, 1)
	go func() { done <- extDev(ctx, []string{dir}, w) }()
	var url string
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		mu.Lock()
		s := out.String()
		mu.Unlock()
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
		cancel()
		<-done
		t.Fatalf("no URL printed:\n%s", out.String())
	}
	if !strings.HasPrefix(url, "http://127.0.0.1:") || !strings.HasSuffix(url, "/dev-ext") {
		t.Errorf("url %q", url)
	}
	req, _ := http.NewRequest("GET", strings.TrimSuffix(url, "/dev-ext")+"/v1/extensions/acme.dev-ext", nil)
	req.Header.Set("Authorization", "Bearer dev-admin")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"enabled"`) {
		t.Errorf("the extension is not enabled on the dev server: %d %s", resp.StatusCode, body)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stop: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("ext dev did not stop")
	}
	if _, err := http.Get(strings.TrimSuffix(url, "/dev-ext") + "/healthz"); err == nil {
		t.Error("the server it started is still running")
	}
	if after := tempDevDirs(t); len(after) > len(before) {
		t.Errorf("temp data left behind: %v", after)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Error("the extension directory must stay")
	}
	// refuses a non loopback address
	if err := extDev(context.Background(), []string{dir, "--addr", "0.0.0.0:0"}, io.Discard); codeOf(err) != 2 {
		t.Errorf("non loopback: %v", err)
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func tempDevDirs(t *testing.T) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(os.TempDir(), extDevTmpPrefix+"*"))
	return m
}
