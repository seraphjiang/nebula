package config

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// TenantStore persists per-tenant overrides. The SQL implementation lives in the module database "config".
type TenantStore interface {
	Load(ctx context.Context, tenantID string) (map[string]json.RawMessage, error)
	Put(ctx context.Context, tenantID, key string, value json.RawMessage, by string) error
	Delete(ctx context.Context, tenantID, key string) (bool, error)
	Close() error
}

var tenantMigrations = []string{
	`CREATE TABLE tenant_override (
		tenant     TEXT NOT NULL,
		key        TEXT NOT NULL,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		updated_by TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (tenant, key)
	)`,
}

type sqlTenantStore struct{ db *sql.DB }

// OpenTenantStore opens the per-tenant override database (module "config") in dir; empty dir is in-memory.
func OpenTenantStore(dir string) (TenantStore, error) {
	db, err := store.OpenModuleDB(dir, "config", tenantMigrations)
	if err != nil {
		return nil, err
	}
	return &sqlTenantStore{db}, nil
}

func (s *sqlTenantStore) Close() error { return s.db.Close() }

func (s *sqlTenantStore) Load(ctx context.Context, t string) (map[string]json.RawMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM tenant_override WHERE tenant = ?`, t)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = json.RawMessage(v)
	}
	return out, rows.Err()
}

func (s *sqlTenantStore) Put(ctx context.Context, t, key string, v json.RawMessage, by string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO tenant_override (tenant, key, value, updated_at, updated_by) VALUES (?,?,?,?,?)
		ON CONFLICT(tenant, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		t, key, string(v), time.Now().UTC().Format(time.RFC3339), by)
	return err
}

func (s *sqlTenantStore) Delete(ctx context.Context, t, key string) (bool, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM tenant_override WHERE tenant = ? AND key = ?`, t, key)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	return n > 0, nil
}

// AttachTenantStore enables per-tenant overrides. Values stored for keys that no longer exist or are no longer
// overridable are ignored on read, so removing a key from code never breaks startup.
func (c *Config) AttachTenantStore(s TenantStore) { c.tstore = s }

func (c *Config) tenantOverrides(ctx context.Context, tenantID string) (map[string]any, error) {
	c.tmu.Lock()
	if m, ok := c.tcache[tenantID]; ok {
		c.tmu.Unlock()
		return m, nil
	}
	c.tmu.Unlock()
	raw, err := c.tstore.Load(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	for name, rv := range raw {
		k, ok := c.reg.Lookup(name)
		if !ok || !k.Tenant {
			continue
		}
		var in any
		if json.Unmarshal(rv, &in) != nil {
			continue
		}
		if v, err := parseValue(k, in); err == nil {
			// A restored or hand edited override that loosens a security key is ignored with a tenant alarm (S-049).
			if e, _ := c.entry(name); c.securityEnforced() && c.Looser(name, v, e.val) {
				c.smu.Lock()
				c.setAlarm(SecurityAlarm{Key: name, Tenant: tenantID, Requested: jsonOf(v), Kept: jsonOf(e.val), Source: LayerTenant})
				c.smu.Unlock()
				continue
			}
			m[name] = v
		}
	}
	c.tmu.Lock()
	c.tcache[tenantID] = m
	c.tmu.Unlock()
	return m, nil
}

func (c *Config) dropCache(tenantID string) {
	c.tmu.Lock()
	delete(c.tcache, tenantID)
	c.tmu.Unlock()
}

// Patch is a set of tenant override changes.
type Patch struct {
	Set   map[string]any `json:"set,omitempty"`
	Unset []string       `json:"unset,omitempty"`
}

// ChangeResult describes what a patch changes (or changed).
type ChangeResult struct {
	Key    string `json:"key"`
	Before any    `json:"before"`
	After  any    `json:"after"`
	Source Layer  `json:"source"` // layer in effect after the change
}

// PatchTenant validates a patch for the caller's tenant and, unless dryRun, applies it, notifies watchers and audits.
// Validation is all or nothing.
func (c *Config) PatchTenant(ctx context.Context, p Patch, dryRun bool) ([]ChangeResult, error) {
	pr, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return nil, tenant.ErrNoTenant
	}
	if c.tstore == nil {
		return nil, fmt.Errorf("config: tenant overrides are not enabled")
	}
	var issues []Issue
	typed := map[string]any{}
	for name, raw := range p.Set {
		k, ok := c.reg.Lookup(name)
		switch {
		case !ok:
			issues = append(issues, Issue{Key: name, Message: "unknown setting"})
		case !k.Tenant:
			issues = append(issues, Issue{Key: name, Message: "this setting cannot be overridden per tenant"})
		default:
			v, err := parseValue(k, raw)
			if err != nil {
				issues = append(issues, Issue{Key: name, Message: err.Error()})
				continue
			}
			if e, _ := c.entry(name); k.violatesBound(v, e.val) {
				word := "at most"
				if k.TenantBound == "min" {
					word = "at least"
				}
				issues = append(issues, Issue{Key: name, Message: fmt.Sprintf("must be %s %s, the platform limit; a tenant can only tighten it", word, format(e.val))})
				continue
			}
			typed[name] = v
		}
	}
	for _, name := range p.Unset {
		if k, ok := c.reg.Lookup(name); !ok || !k.Tenant {
			issues = append(issues, Issue{Key: name, Message: "not a tenant overridable setting"})
		}
		if _, dup := p.Set[name]; dup {
			issues = append(issues, Issue{Key: name, Message: "cannot be set and unset in one patch"})
		}
	}
	if len(issues) > 0 {
		return nil, &ValidationError{Issues: dedupe(issues)}
	}
	cur, err := c.tenantOverrides(ctx, pr.TenantID)
	if err != nil {
		return nil, err
	}
	base := func(name string) (any, Layer) {
		if v, ok := cur[name]; ok {
			return v, LayerTenant
		}
		e, _ := c.entry(name)
		return e.val, e.src
	}
	var res []ChangeResult
	for _, name := range sortedKeys(typed) {
		before, _ := base(name)
		res = append(res, ChangeResult{Key: name, Before: jsonOf(before), After: jsonOf(typed[name]), Source: LayerTenant})
	}
	unset := append([]string(nil), p.Unset...)
	for _, name := range unset {
		before, _ := cur[name]
		e, _ := c.entry(name)
		if before == nil {
			before = e.val
		}
		res = append(res, ChangeResult{Key: name, Before: jsonOf(before), After: jsonOf(e.val), Source: e.src})
	}
	if c.securityEnforced() {
		var loosened []string
		for _, r := range res {
			if c.Looser(r.Key, fromJSON(c.reg, r.Key, r.After), fromJSON(c.reg, r.Key, r.Before)) {
				loosened = append(loosened, r.Key)
			}
		}
		if len(loosened) > 0 {
			for _, name := range loosened {
				c.auditRecord(ctx, AuditEvent{Time: time.Now().UTC(), Tenant: pr.TenantID, User: pr.UserID, Action: "config.security.denied", Target: name,
					Before: format(valueOf(res, name, true)), After: format(valueOf(res, name, false)), Outcome: "denied", Source: tenant.SourceFrom(ctx)})
			}
			return nil, &LoosenError{Keys: loosened}
		}
	}
	if dryRun {
		return res, nil
	}
	var changes []Change
	for name, v := range typed {
		b, _ := json.Marshal(jsonOf(v))
		if err := c.tstore.Put(ctx, pr.TenantID, name, b, pr.UserID); err != nil {
			return nil, err
		}
		changes = append(changes, Change{Key: name, Source: LayerTenant, Tenant: pr.TenantID})
		c.auditRecord(ctx, AuditEvent{Time: time.Now().UTC(), Tenant: pr.TenantID, User: pr.UserID, Action: c.auditAction("config.set", name), Target: name,
			Before: format(valueOf(res, name, true)), After: format(v), Outcome: "ok", Source: tenant.SourceFrom(ctx)})
	}
	for _, name := range unset {
		if _, err := c.tstore.Delete(ctx, pr.TenantID, name); err != nil {
			return nil, err
		}
		changes = append(changes, Change{Key: name, Source: LayerTenant, Tenant: pr.TenantID})
		c.auditRecord(ctx, AuditEvent{Time: time.Now().UTC(), Tenant: pr.TenantID, User: pr.UserID, Action: c.auditAction("config.unset", name), Target: name,
			Before: format(valueOf(res, name, true)), Outcome: "ok", Source: tenant.SourceFrom(ctx)})
	}
	c.dropCache(pr.TenantID)
	c.notify(changes)
	return res, nil
}

func valueOf(res []ChangeResult, name string, before bool) any {
	for _, r := range res {
		if r.Key == name {
			if before {
				return r.Before
			}
			return r.After
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sortStrings(out)
	return out
}

// fromJSON turns a ChangeResult value (the jsonOf rendering) back into the typed value for comparison.
func fromJSON(r *Registry, name string, v any) any {
	k, ok := r.Lookup(name)
	if !ok {
		return v
	}
	if t, err := parseValue(k, v); err == nil {
		return t
	}
	return v
}

func (c *Config) auditRecord(ctx context.Context, e AuditEvent) {
	c.smu.Lock()
	a := c.aud
	c.smu.Unlock()
	a.Record(ctx, e)
}

// auditAction names the row: registered security keys get config.security.set / .unset so their history is one filter.
func (c *Config) auditAction(base, key string) string {
	if _, ok := c.reg.strictness(key); ok {
		return strings.Replace(base, "config.", "config.security.", 1)
	}
	return base
}
