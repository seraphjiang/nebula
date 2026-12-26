package extstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/store"
)

func revKey(id, version string) string { return id + "@" + version }

func (s *Service) loadRevocations(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT ext_id, version, reason FROM revocations`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]string{}
	for rows.Next() {
		var id, v, why string
		if err := rows.Scan(&id, &v, &why); err != nil {
			return err
		}
		m[revKey(id, v)] = why
	}
	s.mu.Lock()
	s.revoked = m
	s.mu.Unlock()
	return rows.Err()
}

func (s *Service) isRevoked(id, version string) (bool, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if why, ok := s.revoked[revKey(id, version)]; ok {
		return true, why
	}
	if why, ok := s.revoked[revKey(id, "*")]; ok {
		return true, why
	}
	return false, ""
}

// Revoked implements extensions.Gate: a revoked version never loads, whichever tenant installed it and
// whichever registry or local directory it came from.
func (s *Service) Revoked(id, version string) (string, bool) {
	rv, why := s.isRevoked(id, version)
	return why, rv
}

// Refresh re-reads every registry index and replaces the stored revocations of each registry that answered.
// ctx may be a background context (no principal): the scheduled refresh runs that way.
func (s *Service) Refresh(ctx context.Context) (RefreshResult, error) {
	res := RefreshResult{Errors: []string{}, Revoked: []Revocation{}, Affected: []string{}}
	before := map[string]bool{}
	s.mu.RLock()
	for k := range s.revoked {
		before[k] = true
	}
	s.mu.RUnlock()
	for _, r := range s.mgr.Platform() { // only operator sources can revoke fleet-wide; a tenant's own registry cannot affect others
		rv, ok := r.(extsrc.Revoker)
		if !ok {
			continue
		}
		revs, err := rv.Revocations(ctx)
		if err != nil {
			res.Errors = append(res.Errors, err.Error())
			continue
		}
		res.Registries++
		now := s.now().UTC().Format(time.RFC3339Nano)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return res, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM revocations WHERE registry = ?`, r.Name()); err != nil {
			tx.Rollback()
			return res, err
		}
		for _, rv := range revs {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO revocations (registry, ext_id, version, reason, seen_at) VALUES (?,?,?,?,?)`, r.Name(), rv.ID, rv.Version, rv.Reason, now); err != nil {
				tx.Rollback()
				return res, err
			}
		}
		if err := tx.Commit(); err != nil {
			return res, err
		}
	}
	if err := s.loadRevocations(ctx); err != nil {
		return res, err
	}
	s.mu.RLock()
	var fresh []string
	for k := range s.revoked {
		if !before[k] {
			fresh = append(fresh, k)
		}
	}
	s.mu.RUnlock()
	sort.Strings(fresh)
	for _, k := range fresh {
		id, v, _ := strings.Cut(k, "@")
		_, why := s.isRevoked(id, v)
		res.Revoked = append(res.Revoked, Revocation{ID: id, Version: v, Reason: why})
		rows, err := s.db.QueryContext(ctx, `SELECT tenant, version, status FROM versions WHERE ext_id = ? AND status IN ('active','pending','previous')`, id)
		if err != nil {
			return res, err
		}
		type hit struct{ tn, ver, status string }
		var hits []hit
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.tn, &h.ver, &h.status); err != nil {
				rows.Close()
				return res, err
			}
			if v == "*" || v == h.ver {
				hits = append(hits, h)
			}
		}
		rows.Close()
		seen := map[string]bool{}
		for _, h := range hits {
			seen[h.tn+"|"+h.ver] = true
		}
		// Installs that did not come through the store (the local registry) have no version rows; find them in
		// the tenant store so every affected tenant gets an audit row, not only registry installs.
		if lister, ok := s.st.(store.AllTenantLister); ok {
			all, err := lister.ListAllExt(ctx)
			if err != nil {
				return res, err
			}
			for _, ti := range all {
				if ti.Ext.ID == id && (v == "*" || v == ti.Ext.Version) && !seen[ti.Tenant+"|"+ti.Ext.Version] {
					seen[ti.Tenant+"|"+ti.Ext.Version] = true
					hits = append(hits, hit{ti.Tenant, ti.Ext.Version, "installed"})
				}
			}
		}
		for _, h := range hits {
			res.Affected = append(res.Affected, fmt.Sprintf("%s: %s@%s", h.tn, id, h.ver))
			if err := s.audit.Record(ctx, audit.Entry{Tenant: h.tn, Actor: "system", Action: "extension.revoked", Target: revKey(id, h.ver), Detail: map[string]any{"reason": why, "status": h.status}}); err != nil {
				return res, err
			}
		}
	}
	if len(fresh) > 0 || len(res.Errors) > 0 {
		out := "ok"
		if len(res.Errors) > 0 {
			out = "failed"
		}
		if err := s.audit.Record(ctx, audit.Entry{Action: "store.revocations.refresh", Target: "*", Outcome: out, Detail: map[string]any{"newlyRevoked": fresh, "errors": res.Errors}}); err != nil {
			return res, err
		}
	}
	return res, nil
}

// RefreshAs is Refresh for an admin request: only admins may trigger it, and the result is audited for them too.
func (s *Service) RefreshAs(ctx context.Context) (RefreshResult, error) {
	if _, err := admin(ctx); err != nil {
		return RefreshResult{}, err
	}
	res, err := s.Refresh(ctx)
	if err == nil {
		err = s.record(ctx, "store.revocations.requested", "*", nil, map[string]any{"registries": res.Registries, "newlyRevoked": len(res.Revoked)})
	}
	return res, err
}

func (s *Service) ListRevocations(ctx context.Context) ([]Revocation, error) {
	if _, err := admin(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT registry, ext_id, version, reason, seen_at FROM revocations ORDER BY ext_id, version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Revocation{}
	for rows.Next() {
		var r Revocation
		var at string
		if err := rows.Scan(&r.Registry, &r.ID, &r.Version, &r.Reason, &at); err != nil {
			return nil, err
		}
		r.SeenAt, _ = time.Parse(time.RFC3339Nano, at)
		out = append(out, r)
	}
	return out, rows.Err()
}
