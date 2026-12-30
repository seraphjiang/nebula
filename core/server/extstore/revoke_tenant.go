package extstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// R145-01: a tenant's own sources (a center it subscribed to, a registry it added) can revoke what that tenant runs, and only that tenant.
//
// Rules:
//   - the revocation lives in tenant_revocations under the tenant; no other tenant, no platform table, no operator view ever reads it;
//   - a center source revokes only ids inside the namespaces the tenant granted it (never a reserved nebula. or core. id); an entry
//     outside them is ignored and audited once per process as store.revocation.rejected;
//   - a plain registry source has no grants, so it revokes only ids the tenant installed from that very source;
//   - sticky: an entry stays when the source stops listing it; only a withdrawal from the same source lifts it;
//   - an installed copy is blocked at once (the gate answers revoked, so it stops loading), an audit row names what and why, and the
//     tenant's administrators get a notice (a template with the extension and version only; the reason is in the audit row and in
//     GET /v1/store/revocations).

func (s *Service) loadTenantRevocations(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT tenant, ext_id, version, reason FROM tenant_revocations ORDER BY seen_at, registry`)
	if err != nil {
		return err
	}
	defer rows.Close()
	m := map[string]map[string]string{}
	for rows.Next() {
		var tn, id, v, why string
		if err := rows.Scan(&tn, &id, &v, &why); err != nil {
			return err
		}
		if m[tn] == nil {
			m[tn] = map[string]string{}
		}
		m[tn][revKey(id, v)] = why
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.tenRev = m
	s.mu.Unlock()
	return nil
}

// tenantRevoked says whether a source of tenant tn revoked id@version for it (an exact version or "*").
func (s *Service) tenantRevoked(tn, id, version string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.tenRev[tn]
	if len(m) == 0 {
		return "", false
	}
	for _, v := range []string{version, "*"} {
		if why, ok := m[revKey(id, v)]; ok {
			return why, true
		}
	}
	return "", false
}

func (s *Service) tenantRevokedCtx(ctx context.Context, id, version string) (string, bool) {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok || p.TenantID == "" {
		return "", false
	}
	return s.tenantRevoked(p.TenantID, id, version)
}

// tenantSourceMayRevoke is the authority rule for a tenant's own source.
func (s *Service) tenantSourceMayRevoke(ctx context.Context, tn string, src extsrc.Source, id string) bool {
	if manifest.IsReservedID(id) {
		return false
	}
	if g, ok := src.(interface{ Grants() []string }); ok {
		for _, ns := range g.Grants() {
			if ns != "" && strings.HasPrefix(id, ns) && len(id) > len(ns) {
				return true
			}
		}
		return false
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM versions WHERE tenant = ? AND ext_id = ? AND registry = ?`, tn, id, src.Name()).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

func (s *Service) tenantsWithSources(ctx context.Context, only string) ([]string, error) {
	if only != "" {
		return []string{only}, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT tenant FROM sources ORDER BY tenant`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var tn string
		if err := rows.Scan(&tn); err != nil {
			return nil, err
		}
		out = append(out, tn)
	}
	return out, rows.Err()
}

// refreshTenants reads the revocations of the tenants' own sources (only one tenant when only is set).
func (s *Service) refreshTenants(ctx context.Context, only string, res *RefreshResult) error {
	tenants, err := s.tenantsWithSources(ctx, only)
	if err != nil {
		return err
	}
	for _, tn := range tenants {
		srcs, berrs, err := s.mgr.TenantSources(ctx, tn)
		if err != nil {
			return err
		}
		res.Errors = append(res.Errors, prefixAll(tn+": ", berrs)...)
		for _, src := range srcs {
			rv, ok := src.(extsrc.Revoker)
			if !ok {
				continue
			}
			revs, err := rv.Revocations(ctx)
			if err != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: %v", tn, src.Name(), err))
				continue
			}
			res.Registries++
			if err := s.applyTenantRevocations(ctx, tn, src, revs, res); err != nil {
				return err
			}
		}
	}
	return s.loadTenantRevocations(ctx)
}

func prefixAll(p string, in []string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = p + v
	}
	return out
}

func (s *Service) applyTenantRevocations(ctx context.Context, tn string, src extsrc.Source, revs []extsrc.Revocation, res *RefreshResult) error {
	now := s.now().UTC().Format(time.RFC3339Nano)
	type fresh struct{ id, version, reason string }
	var added []fresh
	for _, rv := range revs {
		if !s.tenantSourceMayRevoke(ctx, tn, src, rv.ID) {
			k := tn + "|" + src.Name() + "|" + revKey(rv.ID, rv.Version)
			s.mu.Lock()
			if s.rejSeen == nil {
				s.rejSeen = map[string]bool{}
			}
			first := !s.rejSeen[k]
			s.rejSeen[k] = true
			s.mu.Unlock()
			if first {
				res.Rejected = append(res.Rejected, fmt.Sprintf("%s: %s: %s@%s", tn, src.Name(), rv.ID, rv.Version))
				_ = s.audit.Record(ctx, audit.Entry{Tenant: tn, Actor: "system", Action: "store.revocation.rejected", Target: revKey(rv.ID, rv.Version), Outcome: "denied",
					Detail: map[string]any{"registry": src.Name(), "reason": "the source has no authority over this id: it is outside the namespaces granted to the source (or reserved), so the entry was ignored"}})
			}
			continue
		}
		if rv.Withdrawn {
			if _, err := s.db.ExecContext(ctx, `DELETE FROM tenant_revocations WHERE tenant = ? AND registry = ? AND ext_id = ? AND version = ?`, tn, src.Name(), rv.ID, rv.Version); err != nil {
				return err
			}
			continue
		}
		var had int
		_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tenant_revocations WHERE tenant = ? AND registry = ? AND ext_id = ? AND version = ?`, tn, src.Name(), rv.ID, rv.Version).Scan(&had)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO tenant_revocations (tenant, registry, ext_id, version, reason, seen_at) VALUES (?,?,?,?,?,?)
			ON CONFLICT (tenant, registry, ext_id, version) DO UPDATE SET reason = excluded.reason`, tn, src.Name(), rv.ID, rv.Version, rv.Reason, now); err != nil {
			return err
		}
		if had == 0 {
			added = append(added, fresh{rv.ID, rv.Version, rv.Reason})
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].id+"@"+added[i].version < added[j].id+"@"+added[j].version })
	for _, a := range added {
		res.Revoked = append(res.Revoked, Revocation{Registry: src.Name(), ID: a.id, Version: a.version, Reason: a.reason})
		rows, err := s.db.QueryContext(ctx, `SELECT version, status FROM versions WHERE tenant = ? AND ext_id = ? AND status IN ('active','pending','previous')`, tn, a.id)
		if err != nil {
			return err
		}
		type hit struct{ ver, status string }
		var hits []hit
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.ver, &h.status); err != nil {
				rows.Close()
				return err
			}
			if a.version == "*" || a.version == h.ver {
				hits = append(hits, h)
			}
		}
		rows.Close()
		for _, h := range hits {
			res.Affected = append(res.Affected, fmt.Sprintf("%s: %s@%s", tn, a.id, h.ver))
			if err := s.audit.Record(ctx, audit.Entry{Tenant: tn, Actor: "system", Action: "extension.revoked", Target: revKey(a.id, h.ver),
				Detail: map[string]any{"reason": a.reason, "status": h.status, "source": src.Name(), "scope": "tenant"}}); err != nil {
				return err
			}
			if s.cfg.Notice != nil && h.status == "active" {
				s.cfg.Notice(ctx, tn, "store-revoked:"+tn+":"+revKey(a.id, h.ver), "store.version_blocked", map[string]any{"extension": a.id, "version": h.ver, "link": "/store"})
			}
		}
	}
	return nil
}
