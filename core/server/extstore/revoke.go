package extstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/extsrc"
	"nebula.dev/nebula/core/server/registry"
	"nebula.dev/nebula/core/server/sign"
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
		// Sticky (S-005 gap 2): entries are only ever added or replaced here. A revocation that a registry stops listing stays in
		// force; only an authorized entry marked withdrawn lifts it. Entries the source has no authority for are ignored and audited.
		for _, rv := range revs {
			ok, signed := s.authorizeRevocation(ctx, r, rv)
			if !ok {
				res.Rejected = append(res.Rejected, fmt.Sprintf("%s: %s@%s", r.Name(), rv.ID, rv.Version))
				_ = s.audit.Record(ctx, audit.Entry{Tenant: audit.SystemTenant, Actor: "system", Action: "store.revocation.rejected", Target: revKey(rv.ID, rv.Version), Outcome: "denied",
					Detail: map[string]any{"registry": r.Name(), "reason": "the source has no authority over this id: it is first-party, outside the namespaces the operator granted the registry, and not signed by an advisory or pinned key"}})
				continue
			}
			if rv.Withdrawn {
				q, args := `DELETE FROM revocations WHERE registry = ? AND ext_id = ? AND version = ?`, []any{r.Name(), rv.ID, rv.Version}
				if signed { // an operator or first-party signature withdraws it everywhere
					q, args = `DELETE FROM revocations WHERE ext_id = ? AND version = ?`, []any{rv.ID, rv.Version}
				}
				if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
					return res, err
				}
				if _, err := s.db.ExecContext(ctx, `DELETE FROM revoked_digests WHERE ext_id = ? AND version = ?`, rv.ID, rv.Version); err != nil {
					return res, err
				}
				continue
			}
			if _, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO revocations (registry, ext_id, version, reason, seen_at) VALUES (?,?,?,?,?)`, r.Name(), rv.ID, rv.Version, rv.Reason, now); err != nil {
				return res, err
			}
			// Remember the content too: the same bytes under another version string or from another registry stay refused.
			if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO revoked_digests (digest, ext_id, version, reason, seen_at)
				SELECT DISTINCT digest, ext_id, ?, ?, ? FROM versions WHERE ext_id = ? AND (version = ? OR ? = '*')`, rv.Version, rv.Reason, now, rv.ID, rv.Version, rv.Version); err != nil {
				return res, err
			}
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

// firstPartyKeyring is the ring of the project's own release key(s). Ids in the nebula. namespace can be revoked only by an entry
// signed with one of them. It is compiled into core on purpose: configuration, registries and tenants cannot change it. It is empty in
// a source build (nothing then can revoke a first-party id through an index; operators block a first-party extension per tenant instead);
// release builds fill firstPartyPublicKeys.
var firstPartyPublicKeys = []string{}

func (s *Service) firstPartyKeyring() *sign.Keyring {
	if s.cfg.FirstPartyKeys != nil {
		return s.cfg.FirstPartyKeys
	}
	var keys []sign.PublicKey
	for _, k := range firstPartyPublicKeys {
		if pk, err := sign.ParsePublicKey(k); err == nil {
			keys = append(keys, pk)
		}
	}
	return sign.NewKeyring(keys...)
}

// authorizeRevocation decides whether source src may revoke (or withdraw) rv.ID. ok is the decision; signed says the entry's own
// signature, not the source's grant, was the authority. The rules, in order:
//  1. first-party ids (nebula.): only an entry signed by the first-party key. A registry grant, an advisory key or a pin never reaches them.
//  2. an entry signed by the operator advisory key: any other id.
//  3. an entry signed by the key pinned for the id: a tenant that installed the id from that key (the publisher revokes its own work and nobody else's).
//  4. otherwise an unsigned entry counts only inside an id prefix the operator granted this source (revokeNamespaces); no grant, no effect.
func (s *Service) authorizeRevocation(ctx context.Context, src extsrc.Source, rv extsrc.Revocation) (ok, signed bool) {
	msg := registry.RevocationMessage(rv.ID, rv.Version, rv.Withdrawn)
	verifies := func(ring *sign.Keyring) (sign.PublicKey, bool) {
		if rv.Signature == "" || ring == nil || ring.Len() == 0 {
			return sign.PublicKey{}, false
		}
		_, pk, err := ring.Verify(msg, rv.Signature)
		return pk, err == nil
	}
	if strings.HasPrefix(rv.ID, "nebula.") {
		_, v := verifies(s.firstPartyKeyring())
		return v, v
	}
	if _, v := verifies(s.cfg.AdvisoryKeys); v {
		return true, true
	}
	if rv.Signature != "" && s.pinnedKeySigned(ctx, rv, verifies) {
		return true, true
	}
	if sc, isScoper := src.(extsrc.RevocationScoper); isScoper {
		for _, ns := range sc.RevokeNamespaces() {
			if ns != "" && strings.HasSuffix(ns, ".") && !strings.HasPrefix(ns, "nebula.") && strings.HasPrefix(rv.ID, ns) {
				return true, false
			}
		}
	}
	return false, false
}

// pinnedKeySigned: some tenant that has this id installed trusts the key whose signature is on the entry, and that key is the one that signed the installed version.
func (s *Service) pinnedKeySigned(ctx context.Context, rv extsrc.Revocation, verifies func(*sign.Keyring) (sign.PublicKey, bool)) bool {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT tenant, signer FROM versions WHERE ext_id = ? AND signer <> ''`, rv.ID)
	if err != nil {
		return false
	}
	type pin struct{ tn, signer string }
	var pins []pin
	for rows.Next() {
		var p pin
		if rows.Scan(&p.tn, &p.signer) == nil {
			pins = append(pins, p)
		}
	}
	rows.Close()
	for _, p := range pins {
		ring, err := s.keyring(ctx, p.tn)
		if err != nil {
			continue
		}
		if pk, v := verifies(ring); v && pk.ID.String() == p.signer {
			return true
		}
	}
	return false
}

func (s *Service) digestRevoked(ctx context.Context, digest string) (bool, string) {
	var why string
	err := s.db.QueryRowContext(ctx, `SELECT reason FROM revoked_digests WHERE digest = ? LIMIT 1`, digest).Scan(&why)
	return err == nil, why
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
