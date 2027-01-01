package extensions

import (
	"context"
	"slices"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/manifest"
)

// CheckSurfaceClash refuses a manifest that declares a command id (contributes.commands) or a page route (contributes.nav) another installed
// extension already declares (R184-01). The shell lists commands and opens pages from the manifest before an extension's code has run, so the first
// declaration would otherwise be decided by load order and one manifest string could take another extension's command or page. The extension being
// replaced (the same id) is skipped, so an update that keeps its own declarations passes. Registered on every install path (checkInstall, and the
// extension store's hook in the wiring).
func (s *Service) CheckSurfaceClash(ctx context.Context, m *manifest.Manifest) error {
	cmds, routes := m.Surfaces()
	if len(cmds) == 0 && len(routes) == 0 {
		return nil
	}
	all, err := s.st.ListExt(ctx)
	if err != nil {
		return err
	}
	for _, te := range all {
		if te.ID == m.ID {
			continue
		}
		entry, ok := s.entryFor(ctx, te)
		if !ok || entry == nil || entry.Manifest == nil {
			continue
		}
		oc, or := entry.Manifest.Surfaces()
		for _, c := range cmds {
			if slices.Contains(oc, c) {
				return apierr.Conflict("surface_clash", "the command "+c+" is already declared by "+te.ID,
					"Command ids are unique per workspace. Remove that extension or pick an id in your own namespace.")
			}
		}
		for _, r := range routes {
			if slices.Contains(or, r) {
				return apierr.Conflict("surface_clash", "the page "+r+" is already declared by "+te.ID,
					"Page routes are unique per workspace. Remove that extension or pick another route.")
			}
		}
	}
	return nil
}
