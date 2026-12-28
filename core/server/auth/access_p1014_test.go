package auth

import (
	"context"
	"strings"
	"testing"
)

// UX pass 10, P10-14 (X25.86, security): a role with the admin scope and a list of data sources used to make its holder unrestricted, so a
// delegated administrator "limited" to one data source could hand out roles for all of them. The data source list of an administrator role is
// a limit like any other: what a person may grant never exceeds the scopes and the data sources they hold.
func TestDelegatedAdminLimitedToOneDatasourceCannotGrantAll(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	ctx := context.Background()
	if err := e.s.PutRole(ctx, "acme", Role{Name: "delegate", Scopes: []string{"admin", "read", "query"}, Datasources: []string{"prometheus"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.PutRole(ctx, "acme", Role{Name: "prom-reader", Scopes: []string{"read", "query"}, Datasources: []string{"prometheus"}}); err != nil {
		t.Fatal(err)
	}
	e.mkUser(admin, "frank", "delegate")
	e.mkUser(admin, "carol", "viewer")
	e.mkUser(admin, "dave", "viewer")
	frank, r := e.login("frank", "a-long-password-frank")
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	carolID := e.userID("carol")

	// the principal carries the role's list, not "everything"
	me := e.do("GET", "/v1/auth/me", nil, frank.opts()...)
	if ds, ok := me.JSON["datasources"].([]any); !ok || len(ds) != 1 || ds[0] != "prometheus" {
		t.Errorf("a delegated administrator limited to prometheus carries %v (null means every data source)", me.JSON["datasources"])
	}

	refused := func(what string, r resp) {
		t.Helper()
		if r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("%s: %d %s", what, r.Status, r.Raw)
		}
	}
	// every way to hand out all data sources is refused
	refused("bind editor (all data sources)", e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": carolID, "role": "editor"}, frank.opts()...))
	refused("bind admin", e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": carolID, "role": "admin"}, frank.opts()...))
	refused("create a role for all data sources", e.do("PUT", "/v1/access/roles/wide", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"*"}}, frank.opts()...))
	refused("create a role for another data source", e.do("PUT", "/v1/access/roles/other", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"loki"}}, frank.opts()...))
	if r := e.do("POST", "/v1/auth/users", map[string]any{"username": "gina", "password": "long-password-xyz", "roles": []string{"editor"}}, frank.opts()...); r.Status != 403 {
		t.Errorf("create a user with editor: %d %s", r.Status, r.Raw)
	}
	if r := e.do("PATCH", "/v1/auth/users/"+carolID, map[string]any{"roles": []string{"editor"}}, frank.opts()...); r.Status != 403 {
		t.Errorf("give a user editor: %d %s", r.Status, r.Raw)
	}
	e.do("POST", "/v1/access/groups", map[string]any{"name": "g"}, admin.opts()...)
	if err := e.s.insertBindingForTest("acme", "group", "local:g", "editor"); err != nil {
		t.Fatal(err)
	}
	refused("member into a group that carries editor", e.do("PUT", "/v1/access/groups/local:g/members/carol", nil, frank.opts()...))
	// a token cannot widen either
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"loki"}, "ttlSeconds": 600}, frank.opts()...); r.Status != 403 {
		t.Errorf("token for another data source: %d %s", r.Status, r.Raw)
	}

	// what is within the delegate's own set still works
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": carolID, "role": "prom-reader"}, frank.opts()...); r.Status != 200 {
		t.Errorf("a role within the set was refused: %d %s", r.Status, r.Raw)
	}
	if r := e.do("PUT", "/v1/access/roles/prom-only", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"prometheus"}}, frank.opts()...); r.Status != 200 {
		t.Errorf("a role for the own data source was refused: %d %s", r.Status, r.Raw)
	}

	// the built in administrator (all data sources) is not limited by this and can grant anything it holds
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": e.userID("dave"), "role": "editor"}, admin.opts()...); r.Status != 200 {
		t.Errorf("the administrator was refused: %d %s", r.Status, r.Raw)
	}
	if ds := e.do("GET", "/v1/auth/me", nil, admin.opts()...).JSON["datasources"]; ds != nil {
		t.Errorf("the administrator carries %v, want every data source (null)", ds)
	}

	// each refusal left an audit row with its reason
	n := 0
	for _, en := range e.s.cfg.Audit.(*recAudit).es {
		if en.Outcome == "denied" && en.Actor != "" && strings.HasPrefix(en.Action, "access.") {
			n++
		}
	}
	if n < 3 {
		t.Errorf("refusals audited: %d", n)
	}
}

// The data source limit of an administrator role also limits what the person can reach, not only what they can hand on.
func TestAdminRoleWithADatasourceListIsLimited(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "delegate", Scopes: []string{"admin"}, Datasources: []string{"prometheus"}}); err != nil {
		t.Fatal(err)
	}
	e.mkUser(admin, "frank", "delegate")
	u, err := e.s.userByName(context.Background(), "acme", "frank")
	if err != nil || u == nil {
		t.Fatal(err)
	}
	p, err := e.s.effective(context.Background(), u)
	if err != nil {
		t.Fatal(err)
	}
	if p.MayUseDatasource("loki") || !p.MayUseDatasource("prometheus") {
		t.Fatalf("datasources %v", p.Datasources)
	}
	// an administrator who also holds a role for all data sources is unrestricted (the union of what the roles give)
	e.mkUser(admin, "gus", "delegate", "viewer")
	g, _ := e.s.userByName(context.Background(), "acme", "gus")
	pg, _ := e.s.effective(context.Background(), g)
	if !pg.MayUseDatasource("loki") {
		t.Fatalf("a viewer role (all data sources) plus delegate: %v", pg.Datasources)
	}
}

// Upgrade: stored roles are not rewritten. A role with the admin scope and a data source list now means what it says, and the report names
// them so an operator can see which roles changed meaning; the built in administrator and roles with "*" are not listed.
func TestLimitedAdminRolesAreReportedNotRewritten(t *testing.T) {
	e := newEnv(t, opts{})
	ctx := context.Background()
	for _, r := range []Role{
		{Name: "ops-admin", Scopes: []string{"admin"}, Datasources: []string{"prometheus"}},
		{Name: "bare-admin", Scopes: []string{"admin", "read"}, Datasources: []string{}},
		{Name: "wide-admin", Scopes: []string{"admin"}, Datasources: []string{"*"}},
		{Name: "reader", Scopes: []string{"read"}, Datasources: []string{"loki"}},
	} {
		if err := e.s.PutRole(ctx, "acme", r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.s.LimitedAdminRoles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, r := range got {
		names = append(names, r.Role)
	}
	if strings.Join(names, ",") != "bare-admin,ops-admin" {
		t.Fatalf("limited admin roles: %v", names)
	}
	// the stored rows are unchanged
	tab, _ := e.s.roleTable(ctx, "acme")
	if r := tab["ops-admin"]; len(r.Datasources) != 1 || r.Datasources[0] != "prometheus" {
		t.Fatalf("a stored role was rewritten: %+v", r)
	}
}
