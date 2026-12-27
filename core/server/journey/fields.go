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

// relRanges are the relative time ranges the pickers offer ("from" in a deep link; "to" is "now").
var relRanges = []string{"now-5m", "now-15m", "now-30m", "now-1h", "now-3h", "now-6h", "now-12h", "now-24h", "now-2d", "now-7d", "now-30d"}

// DefaultFields are the parameters the first-party extensions register (the worked example, docs/TRACE.md): the relative time range of the
// data pages and the ids of traces and dashboards (as a keyed hash). Query text (`q`), service names and datasource ids are not registered,
// so they are never recorded. Extension supplied registration through the manifest (`contributes.journeyFields`) arrives with the extension
// bridge (X32.2); until then a third party's parameters are not recorded on the server.
func DefaultFields() *Registry {
	r := NewRegistry()
	for _, route := range []string{"/explorer", "/metrics", "/traces"} {
		r.Add(route, "from", Field{Class: ClassEnum, Values: relRanges})
		r.Add(route, "to", Field{Class: ClassEnum, Values: []string{"now"}})
	}
	r.Add("/traces/:id", "id", Field{Class: ClassIDHash})
	r.Add("/dashboards/:id", "id", Field{Class: ClassIDHash})
	return r
}
