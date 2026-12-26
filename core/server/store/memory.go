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

type Memory struct {
	mu    sync.RWMutex
	exts  map[string]map[string]TenantExt // tenant -> id
	prefs map[string]map[string]bool      // tenant|user|ext
}

func NewMemory() *Memory {
	return &Memory{exts: map[string]map[string]TenantExt{}, prefs: map[string]map[string]bool{}}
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
	if pm := m.prefs[t]; pm != nil {
		for k := range pm {
			if len(k) > len(id) && k[len(k)-len(id)-1:] == "|"+id {
				delete(pm, k)
			}
		}
	}
	return nil
}

func prefKey(ctx context.Context, ext string) (string, string, error) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return "", "", tenant.ErrNoTenant
	}
	return p.TenantID, p.UserID + "|" + ext, nil
}

func (m *Memory) UserPref(ctx context.Context, extID string) (bool, bool, error) {
	t, k, err := prefKey(ctx, extID)
	if err != nil {
		return false, false, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.prefs[t][k]
	return ok, v, nil
}

func (m *Memory) SetUserPref(ctx context.Context, extID string, enabled bool) error {
	t, k, err := prefKey(ctx, extID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prefs[t] == nil {
		m.prefs[t] = map[string]bool{}
	}
	m.prefs[t][k] = enabled
	return nil
}
