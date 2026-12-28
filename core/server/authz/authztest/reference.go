package authztest

import (
	"slices"

	"nebula.dev/nebula/core/server/authz"
)

// Reference is the deliberately naive evaluator (docs/TESTING-SECURITY.md T3): it reads the rules literally from the Model, has no
// cache, no SQL and no shortcuts, and the engine must agree with it on every randomised world. Keep it short and obvious; if it grows
// clever it proves nothing.
func Reference(m *Model, everyoneWrite bool, p authz.Principal, action string, ref authz.Ref) (allow, hidden bool) {
	if p.Tenant == "" || p.ID == "" || p.Kind != authz.KindUser || ref.Tenant != p.Tenant {
		return false, true
	}
	td, ok := m.Types.Get(ref.Type)
	if !ok {
		return false, true
	}
	all := []string{"visible", "read", "write", "delete", "share", "admin"}
	for _, ts := range []string{authz.Execute, authz.Use} {
		if slices.Contains(td.Actions, ts) {
			all = append(all, ts)
		}
	}
	if (action == authz.Execute || action == authz.Use) && !slices.Contains(all, action) {
		return false, true // the type has no such action
	}
	need := "write"
	if action == authz.Visible || action == authz.Read {
		need = "read"
	}
	if action == authz.CreateShared {
		need = "admin"
	}
	if action == authz.Execute {
		need = "run"
	}
	if action == authz.Use {
		need = "admin"
	}
	if !p.HasScope(need) && !((action == authz.Execute || action == authz.Use) && p.Session) {
		return false, false
	}
	typeLevel := action == authz.Create || action == authz.CreateShared
	owner, exists := m.Resources[ref]
	if !typeLevel && !exists {
		return false, true
	}
	set := map[string]bool{}
	for _, rp := range td.RolePerms {
		if !p.HasScope(rp.Scope) {
			continue
		}
		if !typeLevel && (rp.Applies == authz.AppliesUnowned && owner != "" || rp.Applies == authz.AppliesOwn && owner != p.ID) {
			continue
		}
		for _, a := range rp.Actions {
			if a == "*" {
				for _, x := range []string{"visible", "read", "write", "delete", "share", "admin"} { // never execute
					set[x] = true
				}
			} else {
				set[a] = true
			}
		}
	}
	if typeLevel {
		return set[action], false
	}
	if owner != "" && owner == p.ID {
		for _, x := range all {
			set[x] = true
		}
	}
	for _, g := range m.Grants[ref] {
		match := g.Kind == authz.KindUser && g.ID == p.ID || g.Kind == authz.KindGroup && slices.Contains(p.Groups, g.ID) || g.Kind == authz.KindEveryone
		if !match {
			continue
		}
		acts := authz.LevelActions(g.Level)
		if g.Kind == authz.KindEveryone {
			max := td.Sharing.Everyone
			if max == "write" && !everyoneWrite {
				max = "read"
			}
			acts = slices.DeleteFunc(acts, func(a string) bool {
				return max == "none" || max == "read" && a == "write" || a == "delete" || a == "share" || a == "admin" || a == authz.Execute || a == authz.Use
			})
		}
		for _, a := range acts {
			set[a] = true
		}
	}
	if set[action] || set["admin"] {
		return true, false
	}
	return false, !set["visible"]
}
