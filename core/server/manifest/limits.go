package manifest

import "fmt"

// ServerCeilings are the host's upper bounds for the limits a manifest declares for its server (wasm) part (R143-04). The manifest
// is written by the extension's author, so it can ask for anything the schema allows; these are what this server grants. They come
// from operator configuration (wasm.max_memory_mb, wasm.max_timeout, wasm.max_concurrent, wasm.max_response_kb). A manifest above a
// ceiling is refused with a plain message, never clamped silently, so the author and the admin both see what was asked.
type ServerCeilings struct {
	MemoryMb      int // memory the guest may own
	TimeoutMs     int // wall clock per call
	MaxConcurrent int // calls in flight per extension
	MaxResponseKb int // response body the host returns
}

// DefaultServerCeilings are the ceilings until the operator sets others.
func DefaultServerCeilings() ServerCeilings {
	return ServerCeilings{MemoryMb: 256, TimeoutMs: 30000, MaxConcurrent: 32, MaxResponseKb: 4096}
}

// WithDefaults fills every field that is not positive from DefaultServerCeilings.
func (c ServerCeilings) WithDefaults() ServerCeilings {
	d := DefaultServerCeilings()
	if c.MemoryMb <= 0 {
		c.MemoryMb = d.MemoryMb
	}
	if c.TimeoutMs <= 0 {
		c.TimeoutMs = d.TimeoutMs
	}
	if c.MaxConcurrent <= 0 {
		c.MaxConcurrent = d.MaxConcurrent
	}
	if c.MaxResponseKb <= 0 {
		c.MaxResponseKb = d.MaxResponseKb
	}
	return c
}

// Check returns a plain error naming every limit of s that is above the ceiling, or nil. An unset limit (zero) takes the host default,
// which Check does not judge.
func (c ServerCeilings) Check(id string, s *Server) error {
	if s == nil {
		return nil
	}
	c = c.WithDefaults()
	l := s.Limits
	var over []string
	add := func(name string, asked, max int, unit, key string) {
		if asked > max {
			over = append(over, fmt.Sprintf("%s %d %s (this server allows at most %d %s; the operator setting is %s)", name, asked, unit, max, unit, key))
		}
	}
	add("memoryMb", l.MemoryMb, c.MemoryMb, "MB", "wasm.max_memory_mb")
	add("timeoutMs", l.TimeoutMs, c.TimeoutMs, "ms", "wasm.max_timeout")
	add("maxConcurrent", l.MaxConcurrent, c.MaxConcurrent, "calls", "wasm.max_concurrent")
	add("maxResponseKb", l.MaxResponseKb, c.MaxResponseKb, "KB", "wasm.max_response_kb")
	if len(over) == 0 {
		return nil
	}
	msg := id + " asks for more than this server grants an extension: "
	for i, o := range over {
		if i > 0 {
			msg += "; "
		}
		msg += o
	}
	return fmt.Errorf("%s. Ask the author to lower the limits in server.limits, or ask your operator to raise the ceiling", msg)
}

// Manifest caps (R197-01). MaxNavEntries equals the shell's per-extension registration cap (R196-02), so a manifest cannot fill the sidebar either.
// MaxManifestBytes applies to every extension: the manifest rides in the boot payload every user loads, and the largest first-party manifest is about
// 40 KB, so 256 KB leaves generous room while stopping a multi-megabyte manifest. An already installed manifest over a cap still loads (clamped, logged once).
const (
	MaxNavEntries    = 24
	MaxNavTitle      = 120
	MaxNavSection    = 60
	MaxNavRoute      = 200
	MaxNavID         = 64
	MaxManifestBytes = 256 << 10
)
