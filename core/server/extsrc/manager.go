package extsrc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// Config is a stored source instance.
type Config struct {
	Name      string          `json:"name"`
	Type      string          `json:"type"`
	Scope     Scope           `json:"scope"`
	Settings  json.RawMessage `json:"settings"`
	CreatedBy string          `json:"createdBy,omitempty"`
	CreatedAt time.Time       `json:"createdAt,omitempty"`
}

// ConfigStore persists tenant scoped source configuration (extstore keeps it in its database).
type ConfigStore interface {
	ListTenantSources(ctx context.Context, tenant string) ([]Config, error)
}

// UploadName is the reserved instance name of the per tenant upload source.
const UploadName = "upload"

// TenantNameChecker is an optional ConfigStore capability: whether any tenant has a source with this name. AddPlatform uses it so an
// operator registry never takes the name of an existing tenant source (R45-03): installs recorded under that name would otherwise be
// read as operator trusted.
type TenantNameChecker interface {
	TenantSourceNameUsed(ctx context.Context, name string) (bool, error)
}

// Manager resolves a source name to an instance for the calling tenant. Platform sources (operator configuration)
// come first and cannot be shadowed by a tenant; tenant sources are built on demand from the config store and cached
// by their settings so index caches and replay state survive between requests.
type Manager struct {
	env      Env
	configs  ConfigStore
	mu       sync.Mutex
	platform map[string]Source
	order    []string
	cache    map[string]Source // tenant|name|hash(settings)
	uploads  map[string]*UploadSource
}

func NewManager(env Env, configs ConfigStore) *Manager {
	return &Manager{env: env, configs: configs, platform: map[string]Source{}, cache: map[string]Source{}, uploads: map[string]*UploadSource{}}
}

// Env returns the environment sources are built with (with Scope and Tenant filled per instance).
func (m *Manager) Env() Env { return m.env }

// AddPlatform registers an operator configured source. The first one added is the default.
func (m *Manager) AddPlatform(s Source) error {
	if err := ValidName(s.Name()); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if s.Name() == UploadName || s.Name() == "local" {
		return fmt.Errorf("%w: %q is a reserved source name", ErrInvalid, s.Name())
	}
	if _, dup := m.platform[s.Name()]; dup {
		return fmt.Errorf("%w: duplicate source %q", ErrInvalid, s.Name())
	}
	if c, ok := m.configs.(TenantNameChecker); ok {
		used, err := c.TenantSourceNameUsed(context.Background(), s.Name())
		if err != nil {
			return fmt.Errorf("source %q: checking tenant sources: %w", s.Name(), err)
		}
		if used {
			return fmt.Errorf("%w: %q is already the name of a tenant source; rename or delete that tenant source before the operator adds a platform source of this name", ErrConflict, s.Name())
		}
	}
	m.platform[s.Name()] = s
	m.order = append(m.order, s.Name())
	return nil
}

// BuildPlatform builds a source from operator configuration and registers it.
func (m *Manager) BuildPlatform(typ, name string, settings json.RawMessage) error {
	env := m.env
	env.Scope = ScopePlatform
	s, err := NewSource(env, typ, name, settings)
	if err != nil {
		return fmt.Errorf("source %q: %w", name, err)
	}
	return m.AddPlatform(s)
}

// Platform returns the operator configured sources in configuration order.
func (m *Manager) Platform() []Source {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Source, 0, len(m.order))
	for _, n := range m.order {
		out = append(out, m.platform[n])
	}
	return out
}

// Default is the first platform source (the registry used when a request names none).
func (m *Manager) Default() (Source, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.order) == 0 {
		return nil, false
	}
	return m.platform[m.order[0]], true
}

func tenantNS(tn string) string {
	sum := sha256.Sum256([]byte(tn))
	return "t-" + hex.EncodeToString(sum[:10])
}

// Uploads returns the calling tenant's upload source (nil when no upload store is configured).
func (m *Manager) Uploads(ctx context.Context) (*UploadSource, error) {
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	if m.env.Uploads == nil {
		return nil, fmt.Errorf("%w: uploads are not configured", ErrInvalid)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.uploads[tn]; ok {
		return u, nil
	}
	store := m.env.Uploads
	if ns, ok := store.(Namespacer); ok {
		var err error
		if store, err = ns.Namespace(tenantNS(tn)); err != nil {
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("%w: the upload store cannot isolate tenants", ErrInvalid)
	}
	u := NewUploads(UploadName, store)
	m.uploads[tn] = u
	return u, nil
}

// Resolve returns the named source for the calling tenant. "" means the default platform source.
func (m *Manager) Resolve(ctx context.Context, name string) (Source, error) {
	if name == "" {
		if s, ok := m.Default(); ok {
			return s, nil
		}
		return nil, fmt.Errorf("%w: no registry is configured", ErrNotFound)
	}
	if name == UploadName {
		return m.Uploads(ctx)
	}
	m.mu.Lock()
	s, ok := m.platform[name]
	m.mu.Unlock()
	if ok {
		return s, nil
	}
	tn, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	if m.configs == nil {
		return nil, fmt.Errorf("%w: registry %s", ErrNotFound, name)
	}
	cfgs, err := m.configs.ListTenantSources(ctx, tn)
	if err != nil {
		return nil, err
	}
	for _, c := range cfgs {
		if c.Name == name {
			return m.tenantSource(tn, c)
		}
	}
	return nil, fmt.Errorf("%w: registry %s", ErrNotFound, name)
}

// TenantSources builds (or returns the cached) sources a tenant configured. A source that cannot be built is reported in errs by
// name and skipped, so one bad setting never hides the others.
func (m *Manager) TenantSources(ctx context.Context, tn string) (out []Source, errs []string, err error) {
	if m.configs == nil {
		return nil, nil, nil
	}
	cfgs, err := m.configs.ListTenantSources(ctx, tn)
	if err != nil {
		return nil, nil, err
	}
	for _, c := range cfgs {
		s, serr := m.tenantSource(tn, c)
		if serr != nil {
			errs = append(errs, c.Name+": "+serr.Error())
			continue
		}
		out = append(out, s)
	}
	return out, errs, nil
}

func (m *Manager) tenantSource(tn string, c Config) (Source, error) {
	sum := sha256.Sum256(append([]byte(c.Type+"\x00"), c.Settings...))
	key := tn + "|" + c.Name + "|" + hex.EncodeToString(sum[:8])
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.cache[key]; ok {
		return s, nil
	}
	env := m.env
	env.Scope, env.Tenant = ScopeTenant, tn
	s, err := NewSource(env, c.Type, c.Name, c.Settings)
	if err != nil {
		return nil, err
	}
	m.cache[key] = s
	return s, nil
}

// Validate checks that a new tenant source can be built (type known, settings valid, name free, type allowed).
func (m *Manager) Validate(ctx context.Context, c Config) error {
	if err := ValidName(c.Name); err != nil {
		return err
	}
	if c.Name == UploadName || c.Name == "local" {
		return fmt.Errorf("%w: %q is a reserved name", ErrInvalid, c.Name)
	}
	m.mu.Lock()
	_, taken := m.platform[c.Name]
	m.mu.Unlock()
	if taken {
		return fmt.Errorf("%w: %q is a platform registry and cannot be shadowed", ErrConflict, c.Name)
	}
	t, ok := SourceTypeInfo(c.Type)
	if !ok {
		return fmt.Errorf("%w: unknown source type %q (known: %s)", ErrInvalid, c.Type, knownSource())
	}
	if t.Platform && c.Scope != ScopePlatform {
		return fmt.Errorf("%w: source type %q can only be configured by the operator", ErrInvalid, c.Type)
	}
	env := m.env
	env.Scope = c.Scope
	if tn, err := tenant.ID(ctx); err == nil && c.Scope == ScopeTenant {
		env.Tenant = tn
	}
	_, err := NewSource(env, c.Type, c.Name, c.Settings)
	return err
}

// Info describes a source for listings.
type Info struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Scope Scope  `json:"scope"`
}

// Names lists every source visible to the tenant: upload, platform, then tenant ones.
func (m *Manager) Names(ctx context.Context) ([]Info, error) {
	var out []Info
	if m.env.Uploads != nil {
		out = append(out, Info{Name: UploadName, Type: "uploads", Scope: ScopeTenant})
	}
	for _, s := range m.Platform() {
		out = append(out, Info{Name: s.Name(), Type: s.Type(), Scope: ScopePlatform})
	}
	if m.configs != nil {
		if tn, err := tenant.ID(ctx); err == nil {
			cfgs, err := m.configs.ListTenantSources(ctx, tn)
			if err != nil {
				return nil, err
			}
			for _, c := range cfgs {
				out = append(out, Info{Name: c.Name, Type: c.Type, Scope: ScopeTenant})
			}
		}
	}
	return out, nil
}
