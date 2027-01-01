package extensions

import (
	"context"
	"slices"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/tenant"
)

// surfaceHold is a claim an install check made and the install has not written yet. Two installs started together (an administrator and the store path)
// would otherwise both read the installed list before either wrote it and both pass (R185-04), so the check and the claim are one step under surfaceMu and
// the second install sees the first one's claim. A claim that no install follows (a dry run, a failed install) lapses by itself.
type surfaceHold struct {
	ext     string
	cmds    []string
	routes  []string
	expires time.Time
}

const surfaceHoldFor = 20 * time.Second

// surfaceState lives in the Service (zero value ready), so the claims of one workspace store never touch another.
type surfaceState struct {
	mu   sync.Mutex
	held map[string]surfaceHold // key: tenant + "/" + extension id
	now  func() time.Time
}

// CheckSurfaceClash refuses a manifest that breaks the surface rules (manifest.CheckSurfaceRules: plain routes, own-namespace command ids, onRoute tied to the
// extension's own pages) or declares a command id or page route another installed extension already declares (R184-01). Routes are compared in their canonical
// form (manifest.CanonRoute), so `/reports/:id/`, `//reports/:id` and `/Reports/:a` are the same page as `/reports/:id` (R185-01). The shell lists commands and
// opens pages from the manifest before an extension's code has run, so the first declaration would otherwise be decided by load order. The extension being
// replaced (the same id) is skipped, so an update that keeps its own declarations passes. An installed extension whose own version is not in the catalog any more
// (it cannot load) still counts, by the version the catalog has. Registered on every install path (checkInstall, and the extension store's hook in the wiring).
func (s *Service) CheckSurfaceClash(ctx context.Context, m *manifest.Manifest) error {
	if err := m.CheckSurfaceRules(); err != nil {
		return apierr.Validation(err.Error(), "Command ids belong in the extension's own namespace, and pages in plain paths.")
	}
	cmds, routes := m.Surfaces()
	if len(cmds) == 0 && len(routes) == 0 {
		return nil
	}
	tid := ""
	if p, ok := tenant.PrincipalFrom(ctx); ok {
		tid = p.TenantID
	}
	s.surf.mu.Lock()
	defer s.surf.mu.Unlock()
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return err
	}
	clash := func(owner string, oc, or []string) error {
		for _, c := range cmds {
			if slices.Contains(oc, c) {
				return apierr.Conflict("surface_clash", "the command "+c+" is already declared by "+owner,
					"Command ids are unique per workspace. Remove "+owner+" first, or pick an id in your own namespace.")
			}
		}
		for _, r := range routes {
			if slices.Contains(or, r) {
				return apierr.Conflict("surface_clash", "the page "+r+" is already declared by "+owner,
					"Page routes are unique per workspace. Remove "+owner+" first, or pick another route.")
			}
		}
		return nil
	}
	for _, te := range all {
		if te.ID == m.ID {
			continue
		}
		entry, ok := s.entryFor(ctx, te)
		if !ok || entry == nil || entry.Manifest == nil {
			entry, ok = s.cat.Get(te.ID) // installed but not loadable as installed: its claims still count
			if !ok || entry == nil || entry.Manifest == nil {
				continue
			}
		}
		oc, or := entry.Manifest.Surfaces()
		if err := clash(te.ID, oc, or); err != nil {
			return err
		}
	}
	now := time.Now()
	if s.surf.now != nil {
		now = s.surf.now()
	}
	if s.surf.held == nil {
		s.surf.held = map[string]surfaceHold{}
	}
	for k, h := range s.surf.held {
		if !h.expires.After(now) {
			delete(s.surf.held, k)
			continue
		}
		if k != tid+"/"+m.ID && len(k) > len(tid) && k[:len(tid)+1] == tid+"/" {
			if err := clash(h.ext+" (being installed)", h.cmds, h.routes); err != nil {
				return err
			}
		}
	}
	s.surf.held[tid+"/"+m.ID] = surfaceHold{ext: m.ID, cmds: cmds, routes: routes, expires: now.Add(surfaceHoldFor)}
	return nil
}
