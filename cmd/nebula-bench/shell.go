package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ShellResult is about the web shell that ships inside the binary.
type ShellResult struct {
	Files         int     `json:"files"`
	RawBytes      int64   `json:"rawBytes"`
	GzipBytes     int64   `json:"gzipBytes"`
	Largest       string  `json:"largestFile,omitempty"`
	BootMs        *BootMs `json:"boot,omitempty"`
	BootSkipped   string  `json:"bootSkipped,omitempty"`
	BundleSkipped string  `json:"bundleSkipped,omitempty"`
}

// BootMs is the time from navigation start to the shell's ready marker in headless Chromium.
type BootMs struct {
	Runs   int     `json:"runs"`
	Median float64 `json:"median"`
	P95    float64 `json:"p95"`
	Min    float64 `json:"min"`
}

func gzipSize(b []byte) int64 {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return int64(buf.Len())
}

// bundleSizes measures the embedded shell assets (the files the binary serves under /_shell/ and as index.html).
func bundleSizes(distDir string) ShellResult {
	var r ShellResult
	var biggest int64
	err := filepath.WalkDir(distDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".gitkeep" || strings.HasSuffix(p, ".map") {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		r.Files++
		r.RawBytes += int64(len(b))
		r.GzipBytes += gzipSize(b)
		if int64(len(b)) > biggest {
			biggest = int64(len(b))
			r.Largest, _ = filepath.Rel(distDir, p)
		}
		return nil
	})
	if err != nil || r.Files == 0 {
		r.BundleSkipped = "no built shell found in " + distDir + " (run: npm run build:shell)"
	}
	return r
}

// bootTime runs tests/perf/shell-boot.mjs (Playwright, headless Chromium) against a fresh server. It is optional:
// without node, Playwright or a Chromium build it reports why it was skipped.
func bootTime(root, bin string, runs int) (*BootMs, string) {
	node, err := exec.LookPath("node")
	if err != nil {
		return nil, "node is not installed"
	}
	script := filepath.Join(root, "tests", "perf", "shell-boot.mjs")
	home, err := os.MkdirTemp("", "nebula-bench-")
	if err != nil {
		return nil, err.Error()
	}
	defer os.RemoveAll(home)
	s, err := startServer(bin, home)
	if err != nil {
		return nil, err.Error()
	}
	defer s.Stop()
	cmd := exec.Command(node, script, s.Base+"/#token=dev-user", itoa(runs))
	cmd.Dir = root
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return nil, err.Error()
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return nil, "shell-boot.mjs: " + firstLine(errb.String())
		}
	case <-time.After(90 * time.Second):
		_ = cmd.Process.Kill()
		return nil, "shell-boot.mjs timed out"
	}
	var res struct {
		Skipped string    `json:"skipped"`
		Samples []float64 `json:"samplesMs"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		return nil, "shell-boot.mjs printed no JSON"
	}
	if res.Skipped != "" {
		return nil, res.Skipped
	}
	return bootStats(res.Samples), ""
}

func bootStats(samples []float64) *BootMs {
	if len(samples) == 0 {
		return nil
	}
	d := make([]time.Duration, len(samples))
	for i, s := range samples {
		d[i] = time.Duration(s * float64(time.Millisecond))
	}
	st := summarize(d, 0, time.Second)
	return &BootMs{Runs: len(samples), Median: st.P50Ms, P95: st.P95Ms, Min: func() float64 {
		m := samples[0]
		for _, s := range samples {
			if s < m {
				m = s
			}
		}
		return m
	}()}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
