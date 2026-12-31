package extstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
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

// Fairness (R148-01): one tenant's slow or broken source must never keep another tenant's revocations from being read.
//   - every source fetch has its own deadline (Config.SourceTimeout, default 10 s) and every tenant a budget over all its sources
//     (Config.TenantTimeout, default 20 s), both inside the caller's context;
//   - tenants are read by a small pool (refreshWorkers) that starts at a rotating offset, so no tenant is always last;
//   - an error or timeout of one source or tenant is recorded and the loop goes on; the tenant's stored rows stay in force (rows are only
//     ever added or withdrawn on a successful read);
//   - a source that fails sourceFailLimit refreshes in a row is reported once to that tenant's administrators (audit row and the notice
//     store.source_unreachable) until it answers again.
const (
	refreshWorkers  = 4
	sourceFailLimit = 3
)

func (s *Service) sourceTimeout() time.Duration {
	if s.cfg.SourceTimeout > 0 {
		return s.cfg.SourceTimeout
	}
	return 10 * time.Second
}

func (s *Service) tenantTimeout() time.Duration {
	if s.cfg.TenantTimeout > 0 {
		return s.cfg.TenantTimeout
	}
	return 20 * time.Second
}

// refreshTenants reads the revocations of the tenants' own sources (only one tenant when only is set).
func (s *Service) refreshTenants(ctx context.Context, only string, res *RefreshResult) error {
	tenants, err := s.tenantsWithSources(ctx, only)
	if err != nil {
		return err
	}
	s.mu.Lock()
	tick := s.rotate
	s.rotate++
	s.mu.Unlock()
	tenants = rotateTenants(tenants, tick)
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	sem := make(chan struct{}, refreshWorkers)
	for _, tn := range tenants {
		sem <- struct{}{}
		wg.Add(1)
		go func(tn string) {
			defer wg.Done()
			defer func() { <-sem }()
			local := RefreshResult{Errors: []string{}, Revoked: []Revocation{}, Affected: []string{}}
			err := s.refreshTenant(ctx, tn, &local)
			mu.Lock()
			defer mu.Unlock()
			res.Registries += local.Registries
			res.Errors = append(res.Errors, local.Errors...)
			res.Rejected = append(res.Rejected, local.Rejected...)
			res.Revoked = append(res.Revoked, local.Revoked...)
			res.Affected = append(res.Affected, local.Affected...)
			if err != nil { // a database error of one tenant is reported, the others still run
				res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", tn, err))
			}
		}(tn)
	}
	wg.Wait()
	sort.Strings(res.Errors)
	if err := s.loadTenantRevocations(ctx); err != nil {
		return err
	}
	return nil
}

// rotateTenants starts the list at a different tenant on every tick, so none is always read last.
func rotateTenants(tenants []string, tick uint64) []string {
	n := len(tenants)
	if n < 2 {
		return tenants
	}
	off := int(tick % uint64(n))
	return append(append([]string{}, tenants[off:]...), tenants[:off]...)
}

func (s *Service) refreshTenant(ctx context.Context, tn string, res *RefreshResult) error {
	tctx, cancel := context.WithTimeout(ctx, s.tenantTimeout())
	defer cancel()
	srcs, berrs, err := s.mgr.TenantSources(tctx, tn)
	if err != nil {
		return err
	}
	res.Errors = append(res.Errors, prefixAll(tn+": ", berrs)...)
	for _, src := range srcs {
		rv, ok := src.(extsrc.Revoker)
		if !ok {
			continue
		}
		sctx, scancel := context.WithTimeout(tctx, s.sourceTimeout())
		revs, err := rv.Revocations(sctx)
		scancel()
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: %v", tn, src.Name(), err))
			s.noteSourceFailure(ctx, tn, src.Name(), err)
			continue
		}
		s.noteSourceOK(ctx, tn, src.Name())
		res.Registries++
		if err := s.applyTenantRevocations(ctx, tn, src, revs, res); err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %s: %v", tn, src.Name(), err))
		}
	}
	return nil
}

// noteSourceFailure counts consecutive failed reads of one tenant source and, at the limit, tells that tenant's administrators once.
func (s *Service) noteSourceFailure(ctx context.Context, tn, name string, cause error) {
	k := tn + "|" + name
	s.mu.Lock()
	if s.srcFail == nil {
		s.srcFail = map[string]int{}
	}
	s.srcFail[k]++
	first := s.srcFail[k] == sourceFailLimit
	s.mu.Unlock()
	if !first {
		return
	}
	_ = s.audit.Record(ctx, audit.Entry{Tenant: tn, Actor: "system", Action: "store.source.unreachable", Target: name, Outcome: "failed",
		Detail: map[string]any{"registry": name, "error": cause.Error(), "failures": sourceFailLimit}})
	if s.cfg.Notice != nil {
		s.cfg.Notice(ctx, tn, "store-source-unreachable:"+tn+":"+name, "store.source_unreachable", map[string]any{"source": name, "link": "/admin/extensions?tab=store"})
	}
}

// noteSourceOK ends the failure count and closes the notice of the incident. It closes it on every good read, not only after a failure this
// process counted: the process may have restarted since the notice was raised (R158-01).
func (s *Service) noteSourceOK(ctx context.Context, tn, name string) {
	s.mu.Lock()
	delete(s.srcFail, tn+"|"+name)
	s.mu.Unlock()
	if s.cfg.ResolveNotice != nil {
		s.cfg.ResolveNotice(ctx, tn, "store-source-unreachable:"+tn+":"+name, false)
	}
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
			if s.cfg.ResolveNotice != nil { // the block is lifted: its notice is over
				if rv.Version == "*" { // every version of the extension was blocked: every notice of it is over
					s.cfg.ResolveNotice(ctx, tn, "store-revoked:"+tn+":"+rv.ID+"@", true)
				} else {
					s.cfg.ResolveNotice(ctx, tn, "store-revoked:"+tn+":"+revKey(rv.ID, rv.Version), false)
				}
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
				s.cfg.Notice(ctx, tn, "store-revoked:"+tn+":"+revKey(a.id, h.ver), "store.version_blocked", map[string]any{"extension": a.id, "version": h.ver, "link": "/admin/extensions?tab=revocations"})
			}
		}
	}
	return nil
}
