// Package config is Nebula's typed configuration system.
//
// Every setting is a Key declared in a Registry: its type, default, description, whether it is secret, whether
// tenants may override it, whether it can change at runtime, and the environment variable and command-line flag
// that set it. Values resolve in layers, later layers winning:
//
//	defaults < config file (YAML or JSON) < environment < command-line flags < per-tenant overrides
//
// Nothing environment specific (hostnames, account ids, paths) belongs in code: declare a key and let the
// operator set it. Secret values never leave the process in clear text: show, dump, API and log output redact them.
package config

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Type is the value type of a key.
type Type string

const (
	String   Type = "string"
	Bool     Type = "bool"
	Int      Type = "int"
	Duration Type = "duration"
	List     Type = "list" // list of strings; comma separated in env and flags
	Map      Type = "map"  // string to string; "a=1,b=2" in env and flags
	JSON     Type = "json" // arbitrary structure, kept as canonical JSON; JSON text in env and flags
)

// Layer says where an effective value came from.
type Layer string

const (
	LayerDefault Layer = "default"
	LayerFile    Layer = "file"
	LayerEnv     Layer = "env"
	LayerFlag    Layer = "flag"
	LayerTenant  Layer = "tenant"
)

// Key declares one setting.
type Key struct {
	Name        string // dotted lowercase path, e.g. "server.addr"; also the path inside the config file
	Type        Type
	Default     any // typed value (string, bool, int/int64, time.Duration, []string, map[string]string, or JSON text); nil means zero value
	DefaultFunc func() any
	DefaultDoc  string // shown in generated docs instead of the computed default (for machine specific defaults)
	Description string
	Env         string // environment variable name, empty for none
	Flag        string // command-line flag name without dashes, empty for none
	Secret      bool   // redacted everywhere; cannot be tenant overridable; never in generated docs defaults
	Tenant      bool   // tenants (admins) may override it through the API
	// TenantBound limits what a tenant may set relative to the platform value: "max" means the override may not
	// exceed it (limits a tenant can only tighten), "min" means it may not go below it. Needs Tenant, and Int or
	// Duration. A stored override that violates the bound (the platform value was lowered later) is clamped on read.
	TenantBound string
	Repeat      bool // List only: the flag may be given several times and the values are joined
	Hot         bool // may change at runtime (SIGHUP, file change, tenant override); others need a restart
	Bootstrap   bool // read before the file is loaded (the config file path itself); not allowed in the file
	Enum        []string
	Min, Max    *int64            // inclusive bounds for Int (and seconds for Duration)
	Validate    func(v any) error // extra check on the parsed value
}

var keyName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

func (k *Key) defaultValue() any {
	if k.DefaultFunc != nil {
		return k.DefaultFunc()
	}
	if k.Default == nil {
		return zero(k.Type)
	}
	v, err := parseValue(k, k.Default)
	if err != nil {
		panic(fmt.Sprintf("config: key %s has an invalid default: %v", k.Name, err))
	}
	return v
}

func zero(t Type) any {
	switch t {
	case Bool:
		return false
	case Int:
		return int64(0)
	case Duration:
		return time.Duration(0)
	case List:
		return []string{}
	case Map:
		return map[string]string{}
	case JSON:
		return JSONValue("null")
	}
	return ""
}

// Registry holds declared keys. Declare from init() in the package that owns the setting.
type Registry struct {
	mu       sync.RWMutex
	keys     map[string]*Key
	security map[string]Strictness // ratchet list, see security.go
}

// Default is the process-wide registry that packages register their keys on.
var Default = NewRegistry()

func NewRegistry() *Registry { return &Registry{keys: map[string]*Key{}} }

// Register declares a key and panics on programmer errors (bad name, duplicate, secret that tenants may override).
func (r *Registry) Register(keys ...Key) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range keys {
		k := keys[i]
		switch {
		case !keyName.MatchString(k.Name):
			panic("config: invalid key name " + k.Name)
		case k.Type == "":
			panic("config: key " + k.Name + " has no type")
		case k.Description == "":
			panic("config: key " + k.Name + " has no description")
		case k.Secret && k.Tenant:
			panic("config: secret key " + k.Name + " cannot be tenant overridable")
		case k.TenantBound != "" && (!k.Tenant || (k.Type != Int && k.Type != Duration) || (k.TenantBound != "max" && k.TenantBound != "min")):
			panic("config: key " + k.Name + " has an invalid tenant bound")
		case k.Repeat && k.Type != List:
			panic("config: key " + k.Name + ": only list keys can repeat")
		case k.Bootstrap && (k.Tenant || k.Hot):
			panic("config: bootstrap key " + k.Name + " cannot be tenant overridable or hot")
		}
		if _, dup := r.keys[k.Name]; dup {
			panic("config: duplicate key " + k.Name)
		}
		for _, o := range r.keys {
			if k.Env != "" && o.Env == k.Env {
				panic("config: env var " + k.Env + " used by both " + o.Name + " and " + k.Name)
			}
			if k.Flag != "" && o.Flag == k.Flag {
				panic("config: flag --" + k.Flag + " used by both " + o.Name + " and " + k.Name)
			}
		}
		// Validate the default eagerly so a bad declaration fails at startup, not on first read.
		_ = k.defaultValue()
		r.keys[k.Name] = &k
	}
}

// Lookup returns a key by name.
func (r *Registry) Lookup(name string) (*Key, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	k, ok := r.keys[name]
	return k, ok
}

// Keys returns all keys sorted by name.
func (r *Registry) Keys() []*Key {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Key, 0, len(r.keys))
	for _, k := range r.keys {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// suggest returns the closest known key name for a typo, or "".
func (r *Registry) suggest(name string) string {
	best, bestD := "", 4
	for _, k := range r.Keys() {
		if d := editDistance(name, k.Name); d < bestD {
			best, bestD = k.Name, d
		}
		if strings.HasSuffix(k.Name, "."+name) && bestD > 1 {
			best, bestD = k.Name, 1
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev = cur
	}
	return prev[len(b)]
}

// violatesBound reports whether a tenant value breaks the key's bound against the platform value.
func (k *Key) violatesBound(tenantVal, platform any) bool {
	if k.TenantBound == "" {
		return false
	}
	var t, p int64
	switch x := tenantVal.(type) {
	case int64:
		t = x
	case time.Duration:
		t = int64(x)
	default:
		return false
	}
	switch x := platform.(type) {
	case int64:
		p = x
	case time.Duration:
		p = int64(x)
	default:
		return false
	}
	if k.TenantBound == "max" {
		return t > p
	}
	return t < p
}
