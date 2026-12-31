package config

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// Issue is one problem found while loading or validating configuration.
type Issue struct {
	Key     string
	Source  string // for example "environment variable NEBULA_ADDR", "config file /etc/x.yaml", "flag --addr"
	Message string
}

func (i Issue) String() string {
	if i.Source != "" {
		return fmt.Sprintf("%s (from %s): %s", i.Key, i.Source, i.Message)
	}
	return fmt.Sprintf("%s: %s", i.Key, i.Message)
}

// ValidationError lists every problem at once so an operator fixes them in one pass. It never contains secret values.
type ValidationError struct{ Issues []Issue }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Issues))
	for i, is := range e.Issues {
		parts[i] = is.String()
	}
	return "invalid configuration: " + strings.Join(parts, "; ")
}

type entry struct {
	val    any
	src    Layer
	origin string // env var, flag or file path
}

// Options controls Load.
type Options struct {
	Registry *Registry           // default: Default
	Env      func(string) string // default: os.Getenv
	Flags    map[string]string   // flags explicitly set on the command line, by flag name
	ReadFile func(string) ([]byte, error)
}

// Change is delivered to watchers after a hot reload or a tenant override change. Read the new value from the
// Config; the change itself never carries values so secrets cannot leak through it.
type Change struct {
	Key    string
	Source Layer
	Tenant string // set for tenant override changes
}

// ReloadResult says what a reload did.
type ReloadResult struct {
	Applied         []string // hot keys that changed
	RestartRequired []string // non-hot keys that differ from the running value; the old value stays in effect
}

// Config is the resolved configuration. It is safe for concurrent use.
type Config struct {
	reg      *Registry
	opts     Options
	filePath string

	mu       sync.RWMutex
	vals     map[string]entry
	fileMod  fileStamp
	watchers []*watcher
	nextW    int

	tstore TenantStore
	tcache map[string]map[string]any
	tmu    sync.Mutex
	aud    Auditor

	// interim security ratchet (security.go)
	smu       sync.Mutex
	noteFn    func() []Note
	floors    map[string]any
	floorPath string
	// floorKey returns the key that authenticates the floor file (nil: no key, the file is not authenticated); hasHistory says whether the
	// site already holds data from an earlier run (R49-03). Both are set before ApplySecurityFloor.
	floorKey   func() []byte
	hasHistory func() bool
	alarms     map[string]SecurityAlarm
	pending    []AuditEvent
}

type watcher struct {
	id   int
	keys map[string]bool // nil: all
	fn   func(Change)
}

func (o *Options) fill() {
	if o.Registry == nil {
		o.Registry = Default
	}
	if o.Env == nil {
		o.Env = os.Getenv
	}
	if o.ReadFile == nil {
		o.ReadFile = os.ReadFile
	}
}

// BindFlags declares a command-line flag for every key that has a Flag name. Values are only recorded; resolution
// happens in Load, so the flag layer is exactly the flags the operator typed.
func (r *Registry) BindFlags(fs *flag.FlagSet) {
	for _, k := range r.Keys() {
		if k.Flag == "" {
			continue
		}
		usage := k.Description
		if k.Env != "" {
			usage += " (env " + k.Env + ")"
		}
		if k.Type == Bool {
			fs.Bool(k.Flag, k.defaultValue().(bool), usage)
			continue
		}
		if k.Repeat {
			fs.Var(new(repeatFlag), k.Flag, usage+"; repeatable")
			continue
		}
		def := ""
		if !k.Secret && k.DefaultDoc == "" {
			def = format(k.defaultValue())
		}
		fs.String(k.Flag, def, usage)
	}
}

// FlagValues returns the flags the operator set explicitly (name to text).
func FlagValues(fs *flag.FlagSet) map[string]string {
	m := map[string]string{}
	fs.Visit(func(f *flag.Flag) { m[f.Name] = f.Value.String() })
	return m
}

// Load resolves every key. It returns a *ValidationError listing all problems.
func Load(o Options) (*Config, error) {
	o.fill()
	c := &Config{reg: o.Registry, opts: o, aud: NopAuditor{}, tcache: map[string]map[string]any{}}
	// Bootstrap keys (the config file path) come from env and flags only.
	boot, issues := c.layer(nil, "", true)
	for _, k := range c.reg.Keys() {
		if k.Bootstrap {
			if e, ok := boot[k.Name]; ok {
				if s, ok := e.val.(string); ok {
					c.filePath = s
				}
			}
		}
	}
	var fileVals map[string]any
	if c.filePath != "" {
		var fi []Issue
		var stamp fileStamp
		fileVals, stamp, fi = c.readFile(c.filePath)
		issues = append(issues, fi...)
		c.fileMod = stamp
	}
	vals, li := c.layer(fileVals, c.filePath, false)
	issues = append(issues, li...)
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: dedupe(issues)}
	}
	c.vals = vals
	return c, nil
}

func dedupe(in []Issue) []Issue {
	seen := map[string]bool{}
	var out []Issue
	for _, i := range in {
		if s := i.String(); !seen[s] {
			seen[s] = true
			out = append(out, i)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Key < out[b].Key })
	return out
}

// layer computes the value of every key from default, file, env and flags. With bootOnly only bootstrap keys are
// resolved (env and flags).
func (c *Config) layer(file map[string]any, filePath string, bootOnly bool) (map[string]entry, []Issue) {
	out := map[string]entry{}
	var issues []Issue
	for _, k := range c.reg.Keys() {
		if bootOnly && !k.Bootstrap {
			continue
		}
		e := entry{val: k.defaultValue(), src: LayerDefault}
		try := func(raw any, src Layer, origin, human string) {
			v, err := parseValue(k, raw)
			if err != nil {
				issues = append(issues, Issue{Key: k.Name, Source: human, Message: scrub(k, err.Error())})
				return
			}
			e = entry{val: v, src: src, origin: origin}
		}
		if raw, ok := file[k.Name]; ok && !k.Bootstrap {
			try(raw, LayerFile, filePath, "config file "+filePath)
		}
		if k.Env != "" {
			if v := c.opts.Env(k.Env); v != "" {
				try(v, LayerEnv, k.Env, "environment variable "+k.Env)
			}
		}
		if k.Flag != "" {
			if v, ok := c.opts.Flags[k.Flag]; ok {
				try(v, LayerFlag, k.Flag, "flag --"+k.Flag)
			}
		}
		out[k.Name] = e
	}
	return out, issues
}

// scrub keeps secret values out of error text (parse errors quote the offending input).
func scrub(k *Key, msg string) string {
	if k.Secret {
		return "value is not valid for this setting"
	}
	return msg
}

// Registry returns the registry the config was loaded with.
func (c *Config) Registry() *Registry { return c.reg }

// FilePath is the config file in use, or "".
func (c *Config) FilePath() string { return c.filePath }

func (c *Config) entry(name string) (entry, *Key) {
	k, ok := c.reg.Lookup(name)
	if !ok {
		panic("config: unknown key " + name)
	}
	c.mu.RLock()
	e := c.vals[name]
	c.mu.RUnlock()
	return e, k
}

// Source reports which layer supplied the base value of a key (tenant overrides excluded).
func (c *Config) Source(name string) Layer { e, _ := c.entry(name); return e.src }

func (c *Config) get(name string, want Type) any {
	e, k := c.entry(name)
	if k.Type != want {
		panic(fmt.Sprintf("config: key %s is a %s, not a %s", name, k.Type, want))
	}
	return e.val
}

func (c *Config) String(name string) string          { return c.get(name, String).(string) }
func (c *Config) Bool(name string) bool              { return c.get(name, Bool).(bool) }
func (c *Config) Int(name string) int64              { return c.get(name, Int).(int64) }
func (c *Config) Duration(name string) time.Duration { return c.get(name, Duration).(time.Duration) }
func (c *Config) List(name string) []string {
	return append([]string(nil), c.get(name, List).([]string)...)
}
func (c *Config) JSON(name string) JSONValue { return c.get(name, JSON).(JSONValue) }
func (c *Config) Map(name string) map[string]string {
	m := map[string]string{}
	for k, v := range c.get(name, Map).(map[string]string) {
		m[k] = v
	}
	return m
}

// Secret returns a secret key's value wrapped so it cannot be printed by accident.
func (c *Config) Secret(name string) Secret {
	e, k := c.entry(name)
	if !k.Secret || k.Type != String {
		panic("config: key " + name + " is not a secret string")
	}
	return Secret(e.val.(string))
}

// Watch calls fn after a change to any of the named keys (all keys if none are named). It returns a function that
// stops the subscription. Callbacks run on the goroutine that caused the change, outside any lock.
func (c *Config) Watch(fn func(Change), keys ...string) (cancel func()) {
	w := &watcher{fn: fn}
	if len(keys) > 0 {
		w.keys = map[string]bool{}
		for _, k := range keys {
			if _, ok := c.reg.Lookup(k); !ok {
				panic("config: watching unknown key " + k)
			}
			w.keys[k] = true
		}
	}
	c.mu.Lock()
	c.nextW++
	w.id = c.nextW
	c.watchers = append(c.watchers, w)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, x := range c.watchers {
			if x.id == w.id {
				c.watchers = append(c.watchers[:i], c.watchers[i+1:]...)
				return
			}
		}
	}
}

func (c *Config) notify(changes []Change) {
	c.mu.RLock()
	ws := append([]*watcher(nil), c.watchers...)
	c.mu.RUnlock()
	for _, ch := range changes {
		for _, w := range ws {
			if w.keys == nil || w.keys[ch.Key] {
				func() {
					defer func() { _ = recover() }() // a bad watcher must not break reload
					w.fn(ch)
				}()
			}
		}
	}
}

// Entry is one effective value as shown to humans and the API. Secret values are redacted.
type Entry struct {
	Key         string `json:"key"`
	Type        Type   `json:"type"`
	Value       any    `json:"value"`
	Default     any    `json:"default"`
	Source      Layer  `json:"source"`
	Origin      string `json:"origin,omitempty"` // env var, flag name or file; empty for default and tenant
	Description string `json:"description"`
	Secret      bool   `json:"secret"`
	Tenant      bool   `json:"tenantOverridable"`
	Hot         bool   `json:"hotReloadable"`
	Env         string `json:"env,omitempty"`
	Flag        string `json:"flag,omitempty"`
}

// Describe lists every key with its effective value. When ctx carries a principal, that tenant's overrides apply.
func (c *Config) Describe(ctx context.Context) ([]Entry, error) {
	over, err := c.overridesFor(ctx)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, k := range c.reg.Keys() {
		e, _ := c.entry(k.Name)
		src, origin, val := e.src, e.origin, e.val
		if ov, ok := over[k.Name]; ok && k.Tenant && !k.violatesBound(ov, val) {
			src, origin, val = LayerTenant, "", ov
		}
		def := k.defaultValue()
		item := Entry{Key: k.Name, Type: k.Type, Source: src, Origin: origin, Description: k.Description,
			Secret: k.Secret, Tenant: k.Tenant, Hot: k.Hot, Env: k.Env, Flag: k.Flag}
		if k.Secret {
			item.Value, item.Default = redactedOrEmpty(val), redactedOrEmpty(def)
		} else {
			item.Value, item.Default = jsonOf(val), jsonOf(def)
		}
		out = append(out, item)
	}
	return out, nil
}

func redactedOrEmpty(v any) string {
	if isZero(v) {
		return ""
	}
	return Redacted
}

// Display renders one key's effective value for a log line or terminal, redacted when secret.
func (c *Config) Display(name string) string {
	e, k := c.entry(name)
	if k.Secret {
		return redactedOrEmpty(e.val)
	}
	return format(e.val)
}

// String implements fmt.Stringer: a redacted dump of every value, safe to log.
func (c *Config) Dump() string {
	var b strings.Builder
	for _, k := range c.reg.Keys() {
		e, _ := c.entry(k.Name)
		fmt.Fprintf(&b, "%s=%s (%s)\n", k.Name, c.Display(k.Name), e.src)
	}
	return b.String()
}

// ---- tenant overrides ----

var (
	ErrNotOverridable = errors.New("config: key cannot be overridden per tenant")
	ErrUnknownKey     = errors.New("config: unknown key")
)

func (c *Config) overridesFor(ctx context.Context) (map[string]any, error) {
	if c.tstore == nil {
		return nil, nil
	}
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, nil
	}
	return c.tenantOverrides(ctx, p.TenantID)
}

// For returns a view of the configuration for the caller's tenant. Without a principal it is the base config.
func (c *Config) For(ctx context.Context) View {
	over, err := c.overridesFor(ctx)
	if err != nil {
		over = nil // storage trouble must not take the product down: fall back to the base value
	}
	return View{c: c, over: over}
}

// View reads values with a tenant's overrides applied (only for keys declared tenant overridable).
type View struct {
	c    *Config
	over map[string]any
}

func (v View) raw(name string, want Type) any {
	e, k := v.c.entry(name)
	if k.Type != want {
		panic(fmt.Sprintf("config: key %s is a %s, not a %s", name, k.Type, want))
	}
	if ov, ok := v.over[name]; ok && k.Tenant {
		if k.violatesBound(ov, e.val) {
			return e.val // the platform limit was lowered after the override was stored
		}
		return ov
	}
	return e.val
}

// Overridden reports whether the caller's tenant has stored its own value for a tenant overridable key.
func (v View) Overridden(name string) bool {
	_, k := v.c.entry(name)
	_, ok := v.over[name]
	return ok && k.Tenant
}

func (v View) String(name string) string          { return v.raw(name, String).(string) }
func (v View) Bool(name string) bool              { return v.raw(name, Bool).(bool) }
func (v View) Int(name string) int64              { return v.raw(name, Int).(int64) }
func (v View) Duration(name string) time.Duration { return v.raw(name, Duration).(time.Duration) }
func (v View) List(name string) []string {
	return append([]string(nil), v.raw(name, List).([]string)...)
}
func (v View) JSON(name string) JSONValue { return v.raw(name, JSON).(JSONValue) }

// repeatFlag collects a flag given several times into one comma separated value.
type repeatFlag []string

func (r *repeatFlag) String() string     { return strings.Join(*r, ",") }
func (r *repeatFlag) Set(v string) error { *r = append(*r, v); return nil }
