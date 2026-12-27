package journey

import "sync"

// Field classes (docs/REPLAY.md 2.4). Anything not registered for a route is never recorded.
const (
	ClassEnum   = "enum"
	ClassNumber = "number"
	ClassIDHash = "id-hash"
	ClassPublic = "public"
)

// Field is one registered parameter of a route.
type Field struct {
	Class  string
	Values []string // enum
	Min    float64  // number
	Max    float64  // number
}

// Registry maps a route template to its registered parameters. The server enforces it, so a client that sends more
// than it registered (or lies about the class) records nothing extra.
type Registry struct {
	mu sync.RWMutex
	m  map[string]map[string]Field
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{m: map[string]map[string]Field{}} }

// Add registers a parameter. Banned names (see bannedName) cannot be registered; the call is ignored.
func (r *Registry) Add(route, name string, f Field) {
	if bannedName(name) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m[route] == nil {
		r.m[route] = map[string]Field{}
	}
	r.m[route][name] = f
}

// Lookup returns the registration of a route parameter.
func (r *Registry) Lookup(route, name string) (Field, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.m[route][name]
	return f, ok
}

var ranges = []string{"5m", "15m", "30m", "1h", "3h", "6h", "12h", "24h", "7d", "30d"}

// DefaultFields are the parameters the first-party extensions register (the worked example, docs/TRACE.md). Extension
// supplied registration through the manifest (`contributes.journeyFields`) arrives with the extension bridge (X32.2).
func DefaultFields() *Registry {
	r := NewRegistry()
	for _, route := range []string{"/explorer", "/metrics", "/traces", "/dashboards", "/search"} {
		r.Add(route, "range", Field{Class: ClassEnum, Values: ranges})
	}
	r.Add("/explorer", "limit", Field{Class: ClassNumber, Min: 1, Max: 1000})
	r.Add("/traces", "limit", Field{Class: ClassNumber, Min: 1, Max: 200})
	r.Add("/traces/:id", "id", Field{Class: ClassIDHash})
	r.Add("/dashboards/:id", "id", Field{Class: ClassIDHash})
	r.Add("/metrics", "template", Field{Class: ClassEnum, Values: []string{"latency", "errors", "throughput", "saturation", "custom"}})
	r.Add("/metrics", "groupBy", Field{Class: ClassEnum, Values: []string{"service", "route", "status", "none"}})
	return r
}
