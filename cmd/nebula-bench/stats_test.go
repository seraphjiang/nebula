package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPercentileNearestRank(t *testing.T) {
	var s []time.Duration
	for i := 1; i <= 100; i++ {
		s = append(s, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[float64]time.Duration{50: 50, 95: 95, 99: 99, 100: 100, 1: 1} {
		if got := percentile(s, p); got != want*time.Millisecond {
			t.Errorf("p%v = %v, want %vms", p, got, want)
		}
	}
	if percentile(nil, 50) != 0 {
		t.Error("empty input must be 0")
	}
}

func TestSummarize(t *testing.T) {
	lat := []time.Duration{40 * time.Millisecond, 10 * time.Millisecond, 30 * time.Millisecond, 20 * time.Millisecond}
	st := summarize(lat, 1, 2*time.Second)
	if st.Requests != 4 || st.Errors != 1 || st.ErrorRate != 0.25 || st.RPS != 2 {
		t.Errorf("%+v", st)
	}
	if st.P50Ms != 20 || st.MaxMs != 40 || st.P99Ms != 40 {
		t.Errorf("%+v", st)
	}
	if lat[0] != 40*time.Millisecond {
		t.Error("summarize must not reorder the caller's slice")
	}
}

func TestBundleSizesCountsAssetsAndIgnoresMapsAndGitkeep(t *testing.T) {
	dir := t.TempDir()
	big := make([]byte, 5000) // compresses to almost nothing
	for name, b := range map[string][]byte{"app.js": big, "x.css": []byte("a{}"), "app.js.map": big, ".gitkeep": nil} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := bundleSizes(dir)
	if r.Files != 2 || r.RawBytes != 5003 || r.Largest != "app.js" || r.GzipBytes <= 0 || r.GzipBytes >= 500 {
		t.Errorf("%+v", r)
	}
	if e := bundleSizes(t.TempDir()); e.BundleSkipped == "" {
		t.Error("an empty dist must be reported as skipped, not as a zero-byte bundle")
	}
}

func TestBootStats(t *testing.T) {
	b := bootStats([]float64{50, 40, 60, 45, 100})
	if b.Runs != 5 || b.Median != 50 || b.Min != 40 || b.P95 != 100 {
		t.Errorf("%+v", b)
	}
	if bootStats(nil) != nil {
		t.Error("no samples must give nil")
	}
}
