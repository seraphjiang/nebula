package wasmhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/manifest"
)

func ceilingManifest(t *testing.T, lim map[string]int) (*manifest.Manifest, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "s.wasm"), hostileWasm, 0o600); err != nil {
		t.Fatal(err)
	}
	m := &manifest.Manifest{ID: "t.limits", Server: &manifest.Server{Wasm: "s.wasm"}}
	m.Server.Limits.MemoryMb, m.Server.Limits.TimeoutMs = lim["memoryMb"], lim["timeoutMs"]
	m.Server.Limits.MaxConcurrent, m.Server.Limits.MaxResponseKb = lim["maxConcurrent"], lim["maxResponseKb"]
	return m, dir
}

// R143-04: a manifest asks for what its author likes; the host grants up to the operator's ceilings (defaults 256 MB, 30 s, 32 calls,
// 4096 KB). Above them it is refused with a plain message that names the limit and the setting, never clamped silently.
func TestManifestLimitsAboveTheCeilingAreRefused(t *testing.T) {
	h, _, _ := newHost(t, nil)
	for name, lim := range map[string]map[string]int{
		"the reviewer's probe": {"memoryMb": 4095, "timeoutMs": 3600000},
		"memory":               {"memoryMb": 257},
		"timeout":              {"timeoutMs": 30001},
		"concurrency":          {"maxConcurrent": 33},
		"response":             {"maxResponseKb": 4097},
	} {
		m, dir := ceilingManifest(t, lim)
		_, err := h.LoadManifest(t.Context(), m, dir)
		if err == nil || !strings.Contains(err.Error(), "wasm.max_") || !strings.Contains(err.Error(), "t.limits") {
			t.Errorf("%s: want a refusal naming the setting, got %v", name, err)
		}
		if _, ok := h.Get("t.limits"); ok {
			t.Errorf("%s: a refused manifest must not be loaded", name)
		}
	}
	m, dir := ceilingManifest(t, map[string]int{"memoryMb": 4095, "timeoutMs": 3600000})
	_, err := h.LoadManifest(t.Context(), m, dir)
	if err == nil || !strings.Contains(err.Error(), "memoryMb 4095 MB") || !strings.Contains(err.Error(), "timeoutMs 3600000 ms") {
		t.Errorf("the message lists each limit: %v", err)
	}
}

func TestManifestLimitsAtTheCeilingAreAccepted(t *testing.T) {
	h, _, _ := newHost(t, nil)
	m, dir := ceilingManifest(t, map[string]int{"memoryMb": 256, "timeoutMs": 30000, "maxConcurrent": 32, "maxResponseKb": 4096})
	e, err := h.LoadManifest(t.Context(), m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.lim.MemoryPages != 256*16 || e.lim.Timeout != 30*time.Second || e.lim.MaxConcurrent != 32 || e.lim.MaxResponseBytes != 4096<<10 {
		t.Fatalf("limits as declared: %+v", e.lim)
	}
}

func TestOperatorRaisedCeilingIsHonoured(t *testing.T) {
	h, _, _ := newHost(t, func(o *Options) {
		o.Ceilings = manifest.ServerCeilings{MemoryMb: 1024, TimeoutMs: 120000, MaxConcurrent: 64, MaxResponseKb: 16384}
	})
	m, dir := ceilingManifest(t, map[string]int{"memoryMb": 1024, "timeoutMs": 120000, "maxConcurrent": 64, "maxResponseKb": 16384})
	e, err := h.LoadManifest(t.Context(), m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.lim.MemoryPages != 1024*16 || e.lim.Timeout != 2*time.Minute {
		t.Fatalf("%+v", e.lim)
	}
	m2, dir2 := ceilingManifest(t, map[string]int{"memoryMb": 1025})
	if _, err := h.LoadManifest(t.Context(), m2, dir2); err == nil {
		t.Fatal("above the raised ceiling is still refused")
	}
}

// A ceiling below the built-in defaults also caps what an unset limit gets.
func TestLowCeilingCapsUnsetLimits(t *testing.T) {
	h, _, _ := newHost(t, func(o *Options) {
		o.Ceilings = manifest.ServerCeilings{MemoryMb: 16, TimeoutMs: 1000, MaxConcurrent: 2, MaxResponseKb: 64}
	})
	m, dir := ceilingManifest(t, nil)
	e, err := h.LoadManifest(t.Context(), m, dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.lim.MemoryPages != 16*16 || e.lim.Timeout != time.Second || e.lim.MaxConcurrent != 2 || e.lim.MaxResponseBytes != 64<<10 {
		t.Fatalf("%+v", e.lim)
	}
}
