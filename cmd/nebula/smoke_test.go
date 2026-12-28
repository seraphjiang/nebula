package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestBinarySmoke builds the real binary with the release flags (static, -trimpath, version ldflag), starts it on
// an ephemeral loopback port with telemetry on, checks /healthz, `nebula healthcheck` and `nebula version`, then
// sends SIGTERM and requires a clean exit (status 0) and that spans reached a fake OTLP collector.
// Set NEBULA_BIN to test an already built binary (make smoke) instead of building one.
func TestBinarySmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary")
	}
	bin := os.Getenv("NEBULA_BIN")
	if bin == "" {
		bin = filepath.Join(t.TempDir(), "nebula")
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -X main.version=9.8.7-smoke", "-o", bin, ".")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
	}

	var mu sync.Mutex
	var got []string
	col := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.URL.Path+" "+string(b))
		mu.Unlock()
	}))
	defer col.Close()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	var stderr bytes.Buffer
	srv := exec.Command(bin, "serve", "--dev", "--dev-local-only", "--addr", addr, "--home", t.TempDir(), "--telemetry", "--otlp-endpoint", col.URL)
	srv.Stderr = &stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	defer func() { _ = srv.Process.Kill() }()

	deadline := time.Now().Add(15 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server never answered /healthz; stderr:\n%s", stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	if out, err := exec.Command(bin, "healthcheck", "--addr", addr).CombinedOutput(); err != nil {
		t.Fatalf("healthcheck against live server: %v %s", err, out)
	}
	if out, err := exec.Command(bin, "version").Output(); err != nil || !strings.Contains(string(out), "9.8.7-smoke") && os.Getenv("NEBULA_BIN") == "" {
		t.Fatalf("version = %q err=%v", out, err)
	}

	if err := srv.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("not a clean exit after SIGTERM: %v\nstderr:\n%s", err, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("did not exit after SIGTERM; stderr:\n%s", stderr.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 || !strings.HasPrefix(got[0], "/v1/traces ") || !strings.Contains(got[0], "GET /healthz") {
		t.Fatalf("collector did not receive healthz spans on shutdown flush: %v", got)
	}

	// After shutdown the healthcheck must fail (nothing listening).
	if err := exec.Command(bin, "healthcheck", "--addr", addr, "--timeout", "1s").Run(); err == nil {
		t.Fatal("healthcheck should fail when the server is down")
	}
}
