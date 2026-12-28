package auth

import (
	"context"
	"testing"
)

// R86-02: a restricted administrator could take away what he cannot give (overwrite or delete a role for other data sources, remove the
// binding of a full administrator, remove group members, delete a group). The hold check applies to the EXISTING role, binding and target too,
// like disabling a person (holdsTargetQ).
func TestRestrictedAdminCannotTakeAwayWhatHeDoesNotHold(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	ctx := context.Background()
	for _, r := range []Role{
		{Name: "delegate", Scopes: []string{"admin", "read", "query"}, Datasources: []string{"prometheus"}},
		{Name: "ops", Scopes: []string{"admin", "read", "query"}, Datasources: []string{"*"}},
		{Name: "loki-reader", Scopes: []string{"read", "query"}, Datasources: []string{"loki"}},
		{Name: "prom-reader", Scopes: []string{"read", "query"}, Datasources: []string{"prometheus"}},
		{Name: "prom-two", Scopes: []string{"read", "query"}, Datasources: []string{"prometheus"}},
	} {
		if err := e.s.PutRole(ctx, "acme", r); err != nil {
			t.Fatal(err)
		}
	}
	e.mkUser(admin, "frank", "delegate")
	e.mkUser(admin, "alice", "viewer")
	e.mkUser(admin, "bob", "viewer")
	e.mkUser(admin, "carol", "viewer")
	frank, r := e.login("frank", "a-long-password-frank")
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	alice, bob, carol := e.userID("alice"), e.userID("bob"), e.userID("carol")
	bind := func(who, role string) {
		t.Helper()
		if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": who, "role": role}, admin.opts()...); r.Status != 200 {
			t.Fatalf("bind %s: %d %s", role, r.Status, r.Raw)
		}
	}
	bind(alice, "ops")
	bind(alice, "admin")
	bind(bob, "editor")
	bind(carol, "prom-reader")
	e.do("POST", "/v1/access/groups", map[string]any{"name": "wide"}, admin.opts()...)
	e.do("POST", "/v1/access/groups", map[string]any{"name": "narrow"}, admin.opts()...)
	if err := e.s.insertBindingForTest("acme", "group", "local:wide", "editor"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.insertBindingForTest("acme", "group", "local:narrow", "prom-reader"); err != nil {
		t.Fatal(err)
	}
	for _, g := range []string{"wide", "narrow"} {
		if r := e.do("PUT", "/v1/access/groups/local:"+g+"/members/carol", nil, admin.opts()...); r.Status/100 != 2 {
			t.Fatalf("member %s: %d %s", g, r.Status, r.Raw)
		}
	}
	refused := func(what string, r resp) {
		t.Helper()
		if r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("%s: %d %s", what, r.Status, r.Raw)
		}
	}
	refused("overwrite the role ops (admin, all data sources) held by alice", e.do("PUT", "/v1/access/roles/ops", map[string]any{"scopes": []string{"read"}, "datasources": []string{"prometheus"}}, frank.opts()...))
	refused("delete the role loki-reader (another data source)", e.do("DELETE", "/v1/access/roles/loki-reader", nil, frank.opts()...))
	refused("remove the admin binding of alice", e.do("DELETE", "/v1/access/bindings?kind=user&principal="+alice+"&role=admin", nil, frank.opts()...))
	refused("remove the editor binding of bob", e.do("DELETE", "/v1/access/bindings?kind=user&principal="+bob+"&role=editor", nil, frank.opts()...))
	refused("remove a member of a group that carries editor", e.do("DELETE", "/v1/access/groups/local:wide/members/carol", nil, frank.opts()...))
	refused("delete a group that carries editor", e.do("DELETE", "/v1/access/groups/local:wide", nil, frank.opts()...))
	refused("remove the editor binding of a group", e.do("DELETE", "/v1/access/bindings?kind=group&principal=local:wide&role=editor", nil, frank.opts()...))
	// dry runs are refused the same way, so the screen can tell before the person confirms
	refused("dry run of the role delete", e.do("DELETE", "/v1/access/roles/loki-reader?dryRun=true", nil, frank.opts()...))
	// nothing changed
	if got, _ := e.s.roleTable(ctx, "acme"); len(got["ops"].Scopes) != 3 || got["loki-reader"].Name == "" {
		t.Fatalf("a refused change was applied: %+v", got["ops"])
	}

	// within the delegate's own hold it all still works
	if r := e.do("PUT", "/v1/access/roles/prom-two", map[string]any{"scopes": []string{"read"}, "datasources": []string{"prometheus"}}, frank.opts()...); r.Status != 200 {
		t.Errorf("overwrite a role within the hold: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/bindings?kind=user&principal="+carol+"&role=prom-reader", nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("remove a binding within the hold: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/groups/local:narrow/members/carol", nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("remove a member of a group within the hold: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/groups/local:narrow", nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("delete a group within the hold: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/roles/prom-two", nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("delete a role within the hold: %d %s", r.Status, r.Raw)
	}

	// an unrestricted administrator may do every one of them
	if r := e.do("DELETE", "/v1/access/bindings?kind=user&principal="+bob+"&role=editor", nil, admin.opts()...); r.Status/100 != 2 {
		t.Errorf("administrator removes a binding: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/groups/local:wide/members/carol", nil, admin.opts()...); r.Status/100 != 2 {
		t.Errorf("administrator removes a member: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/access/roles/loki-reader", nil, admin.opts()...); r.Status/100 != 2 {
		t.Errorf("administrator deletes a role: %d %s", r.Status, r.Raw)
	}
	if r := e.do("PUT", "/v1/access/roles/ops", map[string]any{"scopes": []string{"read"}, "datasources": []string{"prometheus"}}, admin.opts()...); r.Status != 200 {
		t.Errorf("administrator overwrites a role: %d %s", r.Status, r.Raw)
	}
}
