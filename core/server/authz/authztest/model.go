package authztest

import (
	"slices"
	"sort"

	"nebula.dev/nebula/core/server/authz"
)

// Model is the test's own record of the policy: plain Go values, no SQL. The reference evaluator reads only this.
type Model struct {
	Types     *authz.Registry
	Resources map[authz.Ref]string // owner
	Grants    map[authz.Ref][]authz.GrantSpec
}

func (m *Model) addResource(r authz.Ref, owner string) {
	if m.Resources == nil {
		m.Resources = map[authz.Ref]string{}
	}
	m.Resources[r] = owner
}

func (m *Model) setGrant(r authz.Ref, k authz.Kind, id, level string) {
	m.dropGrant(r, k, id)
	m.Grants[r] = append(m.Grants[r], authz.GrantSpec{Kind: k, ID: id, Level: level})
}

func (m *Model) dropGrant(r authz.Ref, k authz.Kind, id string) {
	if m.Grants == nil {
		m.Grants = map[authz.Ref][]authz.GrantSpec{}
	}
	m.Grants[r] = slices.DeleteFunc(m.Grants[r], func(g authz.GrantSpec) bool { return g.Kind == k && g.ID == id })
}

// Refs lists the model's resources in a stable order.
func (m *Model) Refs() []authz.Ref {
	out := make([]authz.Ref, 0, len(m.Resources))
	for r := range m.Resources {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		return a.Tenant+"|"+a.Type+"|"+a.ID < b.Tenant+"|"+b.Type+"|"+b.ID
	})
	return out
}
