// Package store holds tenant-scoped state. Every method takes a context and fails with tenant.ErrNoTenant without one.
package store

import (
	"context"
	"sort"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// TenantExt is one extension installed in one tenant.
type TenantExt struct {
	ID          string    `json:"id"`
	Version     string    `json:"version"`
	Policy      string    `json:"policy"` // blocked | opt-in | default-on | required
	Granted     []string  `json:"granted"`
	PinVersion  string    `json:"pinVersion,omitempty"`
	InstalledAt time.Time `json:"installedAt"`
}

type Store interface {
	GetExt(ctx context.Context, id string) (TenantExt, bool, error)
	ListExt(ctx context.Context) ([]TenantExt, error) // sorted by id
	PutExt(ctx context.Context, e TenantExt) error
	DeleteExt(ctx context.Context, id string) error
	// UserPref reports whether the current user explicitly chose a state for an extension, and which.
	UserPref(ctx context.Context, extID string) (set, enabled bool, err error)
	SetUserPref(ctx context.Context, extID string, enabled bool) error
}

// TenantInstall is one install row with its tenant, for system jobs that must look across tenants (revocation audit).
type TenantInstall struct {
	Tenant string
	Ext    TenantExt
}

// AllTenantLister is implemented by stores that can list installs across tenants. It is for system jobs only:
// request handlers must keep using the tenant-scoped methods.
type AllTenantLister interface {
	ListAllExt(ctx context.Context) ([]TenantInstall, error)
}

func (m *Memory) ListAllExt(ctx context.Context) ([]TenantInstall, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []TenantInstall
	for t, exts := range m.exts {
		for _, e := range exts {
			out = append(out, TenantInstall{Tenant: t, Ext: e})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tenant != out[j].Tenant {
			return out[i].Tenant < out[j].Tenant
		}
		return out[i].Ext.ID < out[j].Ext.ID
	})
	return out, nil
}

type Memory struct {
	mu    sync.RWMutex
	exts  map[string]map[string]TenantExt // tenant -> id
	prefs map[string]map[prefKey]bool     // tenant -> (user, ext)
}

func NewMemory() *Memory {
	return &Memory{exts: map[string]map[string]TenantExt{}, prefs: map[string]map[prefKey]bool{}}
}

func (m *Memory) GetExt(ctx context.Context, id string) (TenantExt, bool, error) {
	t, err := tenant.ID(ctx)
	if err != nil {
		return TenantExt{}, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	e, ok := m.exts[t][id]
	return e, ok, nil
}

func (m *Memory) ListExt(ctx context.Context) ([]TenantExt, error) {
	t, err := tenant.ID(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]TenantExt, 0, len(m.exts[t]))
	for _, e := range m.exts[t] {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *Memory) PutExt(ctx context.Context, e TenantExt) error {
	t, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.exts[t] == nil {
		m.exts[t] = map[string]TenantExt{}
	}
	m.exts[t][e.ID] = e
	return nil
}

func (m *Memory) DeleteExt(ctx context.Context, id string) error {
	t, err := tenant.ID(ctx)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.exts[t], id)
	for k := range m.prefs[t] {
		if k.ext == id {
			delete(m.prefs[t], k)
		}
	}
	return nil
}

type prefKey struct{ user, ext string }

func keyFor(ctx context.Context, ext string) (string, prefKey, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return "", prefKey{}, tenant.ErrNoTenant
	}
	return p.TenantID, prefKey{p.UserID, ext}, nil
}

func (m *Memory) UserPref(ctx context.Context, extID string) (bool, bool, error) {
	t, k, err := keyFor(ctx, extID)
	if err != nil {
		return false, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.prefs[t][k]
	return ok, v, nil
}

func (m *Memory) SetUserPref(ctx context.Context, extID string, enabled bool) error {
	t, k, err := keyFor(ctx, extID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prefs[t] == nil {
		m.prefs[t] = map[prefKey]bool{}
	}
	m.prefs[t][k] = enabled
	return nil
}

// EraseUser deletes a removed person's extension preferences (the erasure hook, S-029).
func (m *Memory) EraseUser(ctx context.Context, tenantID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.prefs[tenantID] {
		if k.user == userID {
			delete(m.prefs[tenantID], k)
		}
	}
	return nil
}
