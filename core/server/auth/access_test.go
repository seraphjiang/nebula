package auth

import (
	"context"
	"encoding/json"
	"errors"
	"nebula.dev/nebula/core/server/apierr"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// X36.3b: local groups, bindings, escalation refusal, last administrator guard, ghost principals, identity provider groups.

func (e *env) userID(name string) string {
	e.t.Helper()
	var id string
	if err := e.s.db.QueryRow(`SELECT id FROM users WHERE username=?`, name).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func scopesOf(e *env, s session) []string {
	e.t.Helper()
	return strs(e.do("GET", "/v1/auth/me", nil, s.opts()...).JSON["scopes"])
}

func TestGroupsBindingsGiveAndTakeRolesAtOnce(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	vi, _ := e.login("vi", "a-long-password-vi")
	viID := e.userID("vi")

	// a local group, a binding of editor to it, nobody in it yet
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "ops", "description": "on call"}, admin.opts()...); r.Status != 201 || r.JSON["id"] != "local:ops" {
		t.Fatalf("create group: %d %s", r.Status, r.Raw)
	}
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "ops"}, admin.opts()...); r.Status != 409 {
		t.Fatalf("duplicate group: %d", r.Status)
	}
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "local:ops", "role": "editor"}, admin.opts()...); r.Status != 200 {
		t.Fatalf("bind: %d %s", r.Status, r.Raw)
	}
	if slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("write before membership")
	}
	// dry run changes nothing
	if r := e.do("PUT", "/v1/access/groups/local:ops/members/vi?dryRun=true", nil, admin.opts()...); r.Status != 200 {
		t.Fatalf("dry add: %d %s", r.Status, r.Raw)
	}
	if slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("a dry run added the member")
	}
	if r := e.do("PUT", "/v1/access/groups/local:ops/members/vi", nil, admin.opts()...); r.Status != 200 || !strings.Contains(string(r.Raw), `"memberCount":1`) {
		t.Fatalf("add member: %d %s", r.Status, r.Raw)
	}
	if !slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("membership did not give the bound role at once")
	}
	// the principal a request builds carries the group (the engine's groups)
	p, ok := tenant.PrincipalFrom(ctxOf(e, vi))
	_ = p
	_ = ok
	u, _ := e.s.userByID(context.Background(), "acme", viID)
	eff, err := e.s.effective(context.Background(), u)
	if err != nil || !slices.Contains(eff.Groups, "local:ops") {
		t.Fatalf("effective groups: %v %v", eff.Groups, err)
	}
	// removing the member takes it away at once; so does removing the binding
	if r := e.do("DELETE", "/v1/access/groups/local:ops/members/"+viID, nil, admin.opts()...); r.Status != 200 {
		t.Fatalf("remove member: %d %s", r.Status, r.Raw)
	}
	if slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("still has the role after leaving the group")
	}
	e.do("PUT", "/v1/access/groups/local:ops/members/vi", nil, admin.opts()...)
	if r := e.do("DELETE", "/v1/access/bindings?kind=group&principal=local:ops&role=editor", nil, admin.opts()...); r.Status != 204 {
		t.Fatalf("unbind: %d %s", r.Status, r.Raw)
	}
	if slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("still has the role after the binding went")
	}
	if r := e.do("DELETE", "/v1/access/bindings?kind=group&principal=local:ops&role=editor", nil, admin.opts()...); r.Status != 404 {
		t.Fatalf("unbind twice: %d", r.Status)
	}
	// a binding to a person directly
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": viID, "role": "editor"}, admin.opts()...); r.Status != 200 || r.JSON["principalName"] != "vi" {
		t.Fatalf("bind user: %d %s", r.Status, r.Raw)
	}
	if !slices.Contains(scopesOf(e, vi), "write") {
		t.Fatal("user binding did not apply")
	}
	// delete the group: memberships and bindings go with it
	e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "local:ops", "role": "editor"}, admin.opts()...)
	if r := e.do("DELETE", "/v1/access/groups/local:ops", nil, admin.opts()...); r.Status != 204 {
		t.Fatalf("delete group: %d %s", r.Status, r.Raw)
	}
	if bs := e.do("GET", "/v1/access/bindings?role=editor", nil, admin.opts()...).JSON["items"].([]any); len(bs) != 1 {
		t.Fatalf("a group binding outlived its group: %v", bs)
	}
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM local_group_members`).Scan(&n)
	if n != 0 {
		t.Fatalf("membership outlived the group: %d", n)
	}
	// the groups listing and the role listing
	if r := e.do("GET", "/v1/access/groups", nil, admin.opts()...); r.Status != 200 {
		t.Fatalf("list groups: %d", r.Status)
	}
	r := e.do("GET", "/v1/access/roles", nil, admin.opts()...)
	if r.Status != 200 || !strings.Contains(string(r.Raw), `"bindings":1`) {
		t.Fatalf("roles: %d %s", r.Status, r.Raw)
	}
	if r := e.do("GET", "/v1/access/role-templates", nil, admin.opts()...); r.Status != 200 || !strings.Contains(string(r.Raw), "dashboard-author") {
		t.Fatalf("templates: %d %s", r.Status, r.Raw)
	}
}

func ctxOf(e *env, s session) context.Context { return context.Background() }

func TestGhostPrincipalsAreRefused(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "gone", "viewer")
	goneID := e.userID("gone")
	e.do("POST", "/v1/access/groups", map[string]any{"name": "g1"}, admin.opts()...)
	for name, c := range map[string]struct {
		method, path string
		body         any
	}{
		"binding to an unknown person":      {"PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": "u_0000000000000000", "role": "editor"}},
		"binding to an unknown local group": {"PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "local:nope", "role": "editor"}},
		"member that does not exist":        {"PUT", "/v1/access/groups/local:g1/members/nobody", nil},
		"member into a group that is gone":  {"PUT", "/v1/access/groups/local:nope/members/gone", nil},
	} {
		r := e.do(c.method, c.path, c.body, admin.opts()...)
		if r.Status != 422 && r.Status != 404 {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "local:g1", "role": "no-such-role"}, admin.opts()...); r.Status != 422 {
		t.Errorf("unknown role: %d", r.Status)
	}
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "everyone", "principal": "*", "role": "viewer"}, admin.opts()...); r.Status != 422 {
		t.Errorf("everyone is not bindable: %d %s", r.Status, r.Raw)
	}
	// a disabled person cannot be given a role; deleting a person removes memberships and bindings
	e.do("PUT", "/v1/access/groups/local:g1/members/gone", nil, admin.opts()...)
	e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": goneID, "role": "editor"}, admin.opts()...)
	if err := e.s.DeleteUser(context.Background(), "acme", goneID); err != nil {
		t.Fatal(err)
	}
	var m, b int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM local_group_members`).Scan(&m)
	e.s.db.QueryRow(`SELECT COUNT(*) FROM bindings WHERE kind='user'`).Scan(&b)
	if m != 0 || b != 0 {
		t.Fatalf("a deleted person left %d memberships and %d bindings", m, b)
	}
	e.mkUser(admin, "off", "viewer")
	offID := e.userID("off")
	e.do("PATCH", "/v1/auth/users/"+offID, map[string]any{"disabled": true}, admin.opts()...)
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": offID, "role": "editor"}, admin.opts()...); r.Status != 422 {
		t.Errorf("a disabled person was given a role: %d", r.Status)
	}
	if r := e.do("PUT", "/v1/access/groups/local:g1/members/off", nil, admin.opts()...); r.Status != 422 {
		t.Errorf("a disabled person was added to a group: %d", r.Status)
	}
	// a group name cannot imitate an identity provider group, a role, or contain odd characters
	for _, n := range []string{"idp:ops", "local:ops", "../x", "a b", "", strings.Repeat("a", 65)} {
		if r := e.do("POST", "/v1/access/groups", map[string]any{"name": n}, admin.opts()...); r.Status != 422 {
			t.Errorf("group name %q accepted: %d", n, r.Status)
		}
	}
	// a read only identity provider group cannot be changed through the local group routes
	if r := e.do("DELETE", "/v1/access/groups/idp:corp", nil, admin.opts()...); r.Status != 409 && r.Status != 404 {
		t.Errorf("deleting an idp group: %d", r.Status)
	}
}

func TestEscalationIsRefused(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "ed", "editor")
	// a role that carries scopes the administrators do not hold, put in the way an operator would (no actor)
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "runner", Scopes: []string{"read", "run"}, Datasources: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "auto", Scopes: []string{"read", "approve:auto"}, Datasources: []string{}}); err != nil {
		t.Fatal(err)
	}
	if sc := scopesOf(e, admin); slices.Contains(sc, "run") || slices.Contains(sc, "approve:auto") {
		t.Fatalf("admin holds %v", sc)
	}
	edID := e.userID("ed")
	for _, scope := range []string{"run", "approve:auto"} {
		if r := e.do("PUT", "/v1/access/roles/mine", map[string]any{"scopes": []string{"read", scope}}, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("role with %s: %d %s", scope, r.Status, r.Raw)
		}
		if r := e.do("PUT", "/v1/auth/roles/mine2", map[string]any{"scopes": []string{"read", scope}}, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("legacy role route with %s: %d %s", scope, r.Status, r.Raw)
		}
	}
	for _, role := range []string{"runner", "auto"} {
		if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": edID, "role": role}, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("binding %s: %d %s", role, r.Status, r.Raw)
		}
		if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "ops", "role": role}, admin.opts()...); r.Status != 403 {
			t.Errorf("group mapping %s: %d %s", role, r.Status, r.Raw)
		}
		if r := e.do("POST", "/v1/auth/users", map[string]any{"username": "x" + role, "password": "long-password-xyz", "roles": []string{role}}, admin.opts()...); r.Status != 403 {
			t.Errorf("create user with %s: %d", role, r.Status)
		}
		if r := e.do("PATCH", "/v1/auth/users/"+edID, map[string]any{"roles": []string{role}}, admin.opts()...); r.Status != 403 {
			t.Errorf("give user %s: %d", role, r.Status)
		}
	}
	// adding a person to a group that already carries such a role is the same grant
	e.do("POST", "/v1/access/groups", map[string]any{"name": "g"}, admin.opts()...)
	if err := e.s.insertBindingForTest("acme", "group", "local:g", "runner"); err != nil {
		t.Fatal(err)
	}
	if r := e.do("PUT", "/v1/access/groups/local:g/members/ed", nil, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
		t.Errorf("member into a group with a role the actor lacks: %d %s", r.Status, r.Raw)
	}
	if scopesOf(e, mustLogin(e, "ed"))[0] == "" {
		t.Fatal("unreachable")
	}
	// nothing was written by any refusal, and each refusal left an audit row
	if bs := e.do("GET", "/v1/access/bindings", nil, admin.opts()...).JSON["items"].([]any); len(bs) != 1 {
		t.Fatalf("a refused binding was stored: %v", bs)
	}
	denied := 0
	for _, en := range e.s.cfg.Audit.(*recAudit).es {
		if en.Outcome == "denied" && strings.HasPrefix(en.Action, "access.") {
			denied++
			if b, _ := en.Detail["reason"].(string); b != "escalation_refused" {
				t.Errorf("denied row without the reason: %+v", en)
			}
		}
	}
	if denied < 4 {
		t.Errorf("refusals audited: %d", denied)
	}
	// an actor who holds the scope may hand it on (the rule is "what you hold", not "nobody")
	holder := tenant.Principal{TenantID: "acme", UserID: "op", Scopes: []string{"admin", "run"}, AuthMethod: tenant.AuthSession}
	if _, err := e.s.PutBinding(context.Background(), holder, Binding{Kind: "user", Principal: edID, Role: "runner"}, true); err != nil {
		t.Fatalf("a holder was refused: %v", err)
	}
}

func mustLogin(e *env, name string) session {
	s, _ := e.login(name, "a-long-password-"+name)
	return s
}

func (s *Service) insertBindingForTest(tenantID, kind, principal, role string) error {
	_, err := s.db.Exec(`INSERT INTO bindings(tenant_id,kind,principal,role,created_by,created_at) VALUES(?,?,?,?,'test',1)`, tenantID, kind, principal, role)
	return err
}

func TestHoldsRoleDatasources(t *testing.T) {
	limited := tenant.Principal{TenantID: "t", UserID: "u", Scopes: []string{"read", "query"}, Datasources: []string{"prom"}}
	unrestricted := tenant.Principal{TenantID: "t", UserID: "u", Scopes: []string{"read", "query"}}
	for name, c := range map[string]struct {
		p    tenant.Principal
		r    Role
		fail bool
	}{
		"own data source":          {limited, Role{Name: "r", Scopes: []string{"read"}, Datasources: []string{"prom"}}, false},
		"someone else's":           {limited, Role{Name: "r", Scopes: []string{"read"}, Datasources: []string{"loki"}}, true},
		"wildcard from limited":    {limited, Role{Name: "r", Scopes: []string{"read"}, Datasources: []string{"*"}}, true},
		"wildcard from open":       {unrestricted, Role{Name: "r", Scopes: []string{"read"}, Datasources: []string{"*"}}, false},
		"scope above own":          {limited, Role{Name: "r", Scopes: []string{"write"}}, true},
		"empty role":               {limited, Role{Name: "r", Scopes: []string{"read"}, Datasources: []string{}}, false},
		"admin implies standard":   {tenant.Principal{Scopes: []string{"admin"}}, Role{Name: "r", Scopes: []string{"write", "agent", "query"}}, false},
		"admin does not imply run": {tenant.Principal{Scopes: []string{"admin"}}, Role{Name: "r", Scopes: []string{"run"}}, true},
	} {
		if err := holdsRole(c.p, c.r); (err != nil) != c.fail {
			t.Errorf("%s: err=%v want fail=%v", name, err, c.fail)
		}
	}
}

func TestLastAdministratorGuard(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	rootID := e.userID("root")
	refused := func(what string, r resp) {
		t.Helper()
		if r.Status != 409 || r.code() != "last_admin" {
			t.Errorf("%s: %d %s", what, r.Status, r.Raw)
		}
	}
	// root is the only administrator
	refused("disable", e.do("PATCH", "/v1/auth/users/"+rootID, map[string]any{"disabled": true}, admin.opts()...))
	refused("demote", e.do("PATCH", "/v1/auth/users/"+rootID, map[string]any{"roles": []string{"viewer"}}, admin.opts()...))
	if err := e.s.DeleteUser(context.Background(), "acme", rootID); err == nil {
		t.Error("the last administrator was deleted")
	}
	// a second administrator through a group makes root removable, and then that one is the last
	e.mkUser(admin, "boss", "viewer")
	e.do("POST", "/v1/access/groups", map[string]any{"name": "admins"}, admin.opts()...)
	e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "local:admins", "role": "admin"}, admin.opts()...)
	e.do("PUT", "/v1/access/groups/local:admins/members/boss", nil, admin.opts()...)
	if r := e.do("PATCH", "/v1/auth/users/"+rootID, map[string]any{"roles": []string{"viewer"}}, admin.opts()...); r.Status != 200 {
		t.Fatalf("demoting root while boss is an administrator: %d %s", r.Status, r.Raw)
	}
	boss, _ := e.login("boss", "a-long-password-boss")
	if !slices.Contains(scopesOf(e, boss), "admin") {
		t.Fatal("boss is not an administrator through the group")
	}
	bossID := e.userID("boss")
	refused("remove the member", e.do("DELETE", "/v1/access/groups/local:admins/members/"+bossID, nil, boss.opts()...))
	refused("unbind the role", e.do("DELETE", "/v1/access/bindings?kind=group&principal=local:admins&role=admin", nil, boss.opts()...))
	refused("delete the group", e.do("DELETE", "/v1/access/groups/local:admins", nil, boss.opts()...))
	refused("disable boss", e.do("PATCH", "/v1/auth/users/"+bossID, map[string]any{"disabled": true}, boss.opts()...))
	if err := e.s.DeleteUser(context.Background(), "acme", bossID); err == nil {
		t.Error("the last administrator was deleted through the service")
	}
	// a custom role with the admin scope counts, and deleting it is guarded
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "superuser", Scopes: []string{"admin"}, Datasources: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "user", "principal": bossID, "role": "superuser"}, boss.opts()...)
	e.do("DELETE", "/v1/access/bindings?kind=group&principal=local:admins&role=admin", nil, boss.opts()...) // another source remains: allowed
	refused("delete the role", e.do("DELETE", "/v1/access/roles/superuser", nil, boss.opts()...))
	refused("legacy role delete", e.do("DELETE", "/v1/auth/roles/superuser", nil, boss.opts()...))
	// the guard held: boss is still an administrator, and the refusal left audit rows
	if !slices.Contains(scopesOf(e, boss), "admin") {
		t.Fatal("boss lost admin")
	}
	found := false
	for _, en := range e.s.cfg.Audit.(*recAudit).es {
		found = found || en.Outcome == "denied" && en.Detail["reason"] == "last_admin"
	}
	if !found {
		t.Error("a refused last administrator change left no audit row")
	}
	// a dry run reports the refusal too
	refused("dry run", e.do("DELETE", "/v1/access/roles/superuser?dryRun=true", nil, boss.opts()...))
	// with nobody an administrator at all (an operator started with static tokens) the guard does not lock changes
	e2 := newEnv(t, opts{})
	a2 := e2.adminSession()
	e2.s.db.Exec(`UPDATE users SET disabled=1`)
	if r := e2.do("POST", "/v1/access/groups", map[string]any{"name": "ok"}, a2.opts()...); r.Status == 409 {
		t.Errorf("guard locked a tenant that has no active administrator: %s", r.Raw)
	}
}

func TestWritesNeedASessionAndAnAuditWriter(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"admin"}}, admin.opts()...).JSON["token"].(string)
	// the token reads (admin scope) but cannot change who has access, even with admin
	if r := e.do("GET", "/v1/access/groups", nil, withBearer(tok)); r.Status != 200 {
		t.Fatalf("token read: %d %s", r.Status, r.Raw)
	}
	for name, c := range map[string][3]string{
		"create group": {"POST", "/v1/access/groups", `{"name":"x"}`},
		"bind":         {"PUT", "/v1/access/bindings", `{"kind":"user","principal":"u_1","role":"viewer"}`},
		"put role":     {"PUT", "/v1/access/roles/x", `{"scopes":["read"]}`},
		"unbind":       {"DELETE", "/v1/access/bindings?kind=user&principal=u_1&role=viewer", ""},
	} {
		var body any
		if c[2] != "" {
			body = map[string]any{}
			_ = jsonUnmarshal(c[2], &body)
		}
		if r := e.do(c[0], c[1], body, withBearer(tok)); r.Status != 403 || r.code() != "session_required" {
			t.Errorf("%s with a token: %d %s", name, r.Status, r.Raw)
		}
	}
	// lower scopes cannot even read
	rd := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...).JSON["token"].(string)
	if r := e.do("GET", "/v1/access/groups", nil, withBearer(rd)); r.Status != 403 {
		t.Errorf("read token lists groups: %d", r.Status)
	}
	if r := e.do("GET", "/v1/access/groups", nil); r.Status != 401 {
		t.Errorf("anonymous: %d", r.Status)
	}

	// no audit writer or a failing one: no change at all (fail closed)
	failing := &failAudit{}
	e.s.cfg.Audit = failing
	failing.fail.Store(true)
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "nope"}, admin.opts()...); r.Status != 503 {
		t.Errorf("group created while the audit log is down: %d %s", r.Status, r.Raw)
	}
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM local_groups`).Scan(&n)
	if n != 0 {
		t.Fatalf("a change was committed without its audit row")
	}
	e.s.cfg.Audit = nil
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "nope"}, admin.opts()...); r.Status != 503 {
		t.Errorf("group created with no audit writer: %d", r.Status)
	}
}

type failAudit struct{ fail atomic.Bool }

func (f *failAudit) Record(context.Context, audit.Entry) error {
	if f.fail.Load() {
		return errors.New("down")
	}
	return nil
}

func TestAccessChangesAreAuditedAndBumpTheEpoch(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	var bumps atomic.Int32
	e.s.OnAccessChange(func(_ context.Context, tn string) error {
		if tn == "acme" {
			bumps.Add(1)
		}
		return nil
	})
	var gone []string
	e.s.OnGroupRemoved(func(_ context.Context, _, id string) error { gone = append(gone, id); return nil })
	e.do("POST", "/v1/access/groups", map[string]any{"name": "a"}, admin.opts()...)
	e.do("POST", "/v1/access/groups?dryRun=true", map[string]any{"name": "dry"}, admin.opts()...)
	e.do("PUT", "/v1/access/roles/r1", map[string]any{"scopes": []string{"read"}, "datasources": []string{"p"}}, admin.opts()...)
	e.do("DELETE", "/v1/access/groups/local:a", nil, admin.opts()...)
	if bumps.Load() != 3 {
		t.Errorf("epoch bumps %d, want 3 (a dry run must not bump)", bumps.Load())
	}
	if len(gone) != 2 || gone[0] != "local:a" || gone[1] != "local:a" { // cleaned when created (stale grants) and when deleted
		t.Errorf("group removed hook: %v", gone)
	}
	got := e.s.cfg.Audit.(*recAudit).actions()
	for _, want := range []string{"access.group.create:ok", "access.role.put:ok", "access.group.delete:ok"} {
		if !strings.Contains(got, want) {
			t.Errorf("audit %q lacks %s", got, want)
		}
	}
	if strings.Contains(got, "dry") {
		t.Error("dry run audited")
	}
	for _, en := range e.s.cfg.Audit.(*recAudit).es {
		if en.Actor == "" || en.Tenant != "acme" {
			t.Errorf("audit row without actor or tenant: %+v", en)
		}
	}
}

func TestCrossTenantAccessIsInvisible(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	e.do("POST", "/v1/access/groups", map[string]any{"name": "ops"}, admin.opts()...)
	e.do("PUT", "/v1/access/groups/local:ops/members/vi", nil, admin.opts()...)
	viID := e.userID("vi")
	ctx := context.Background()
	other := tenant.Principal{TenantID: "globex", UserID: "root2", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	if _, err := e.s.GetGroup(ctx, "globex", "local:ops"); err == nil {
		t.Error("globex sees acme's group")
	}
	if gs, _ := e.s.ListGroups(ctx, "globex"); len(gs) != 0 {
		t.Errorf("globex lists %v", gs)
	}
	if err := e.s.AddMember(ctx, other, "local:ops", viID, false); err == nil {
		t.Error("globex added acme's person to acme's group")
	}
	if _, err := e.s.CreateGroup(ctx, other, "ops", "", false); err != nil {
		t.Fatalf("globex may have its own ops: %v", err)
	}
	if err := e.s.AddMember(ctx, other, "local:ops", viID, false); err == nil {
		t.Error("globex put acme's person into its group")
	}
	if _, err := e.s.PutBinding(ctx, other, Binding{Kind: "user", Principal: viID, Role: "editor"}, true); err == nil {
		t.Error("globex bound a role to acme's person")
	}
	if bs, _ := e.s.ListBindings(ctx, "globex", "", ""); len(bs) != 0 {
		t.Errorf("globex lists %v", bs)
	}
	if err := e.s.DeleteBinding(ctx, other, Binding{Kind: "group", Principal: "local:ops", Role: "editor"}, true); err == nil {
		t.Error("globex deleted something that is not its own")
	}
	// the ops group of acme still has its member
	g, err := e.s.GetGroup(ctx, "acme", "local:ops")
	if err != nil || len(g.Members) != 1 {
		t.Fatalf("acme's group: %v %v", g, err)
	}
	// ResolveGroup answers per tenant too
	if _, ok, _ := e.s.ResolveGroup(ctx, "globex", "local:nope"); ok {
		t.Error("resolves a group that does not exist")
	}
	if id, ok, _ := e.s.ResolveGroup(ctx, "acme", "ops"); !ok || id != "local:ops" {
		t.Errorf("bare local name: %q %v", id, ok)
	}
	if id, ok, _ := e.s.ResolveGroup(ctx, "acme", "editor"); !ok || id != "editor" {
		t.Errorf("role name: %q %v", id, ok)
	}
}

func TestRunScopeIsNotImpliedByAdmin(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if (tenant.Principal{Scopes: []string{"admin"}}).HasScope("run") || (tenant.Principal{Scopes: []string{"write"}}).HasScope("run") {
		t.Fatal("admin or write implies run")
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"run"}}, admin.opts()...); r.Status != 403 || r.code() != "scope_escalation" {
		t.Errorf("an admin minted a run token: %d %s", r.Status, r.Raw)
	}
	// somebody whose role carries run may mint one; it never exceeds the owner
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "runner", Scopes: []string{"read", "run"}, Datasources: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateUser(context.Background(), "acme", "rn", "a-long-password-rn", []string{"runner"}); err != nil {
		t.Fatal(err)
	}
	rn, _ := e.login("rn", "a-long-password-rn")
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"run"}}, rn.opts()...)
	if r.Status != 201 {
		t.Fatalf("a runner could not mint a run token: %d %s", r.Status, r.Raw)
	}
	tok := r.JSON["token"].(string)
	if me := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); me.Status != 403 { // run reads nothing and writes nothing
		t.Errorf("a run token reached read: %d", me.Status)
	}
	if w := e.do("POST", "/v1/access/groups", map[string]any{"name": "x"}, withBearer(tok)); w.Status != 403 {
		t.Errorf("a run token reached admin: %d", w.Status)
	}
	if !slices.Contains(oauthScopes(), "read") || slices.Contains(oauthScopes(), "run") || slices.Contains(oauthScopes(), "approve:auto") {
		t.Errorf("oauth offers %v", oauthScopes())
	}
}

func TestGroupMappingsStayAnAliasOfBindings(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "Domain Admins", "role": "editor"}, admin.opts()...); r.Status != 200 {
		t.Fatalf("alias put: %d %s", r.Status, r.Raw)
	}
	bs := e.do("GET", "/v1/access/bindings?role=editor", nil, admin.opts()...).JSON["items"].([]any)
	if len(bs) != 1 || bs[0].(map[string]any)["principal"] != "idp:Domain Admins" || bs[0].(map[string]any)["kind"] != "group" {
		t.Fatalf("binding from the alias: %v", bs)
	}
	if r := e.do("PUT", "/v1/access/bindings", map[string]any{"kind": "group", "principal": "idp:corp", "role": "viewer"}, admin.opts()...); r.Status != 200 {
		t.Fatalf("bind an idp group before anyone logged in: %d %s", r.Status, r.Raw)
	}
	ms := e.do("GET", "/v1/auth/group-mappings", nil, admin.opts()...).JSON["items"].([]any)
	if len(ms) != 2 {
		t.Fatalf("alias list: %v", ms)
	}
	for _, m := range ms {
		if strings.HasPrefix(m.(map[string]any)["group"].(string), "idp:") {
			t.Errorf("alias shows the prefix: %v", m)
		}
	}
	if r := e.do("DELETE", "/v1/auth/group-mappings?group=corp&role=viewer", nil, admin.opts()...); r.Status != 204 {
		t.Fatalf("alias delete: %d", r.Status)
	}
	if r := e.do("DELETE", "/v1/auth/group-mappings?group=corp&role=viewer", nil, admin.opts()...); r.Status != 404 {
		t.Fatalf("alias delete twice: %d", r.Status)
	}
	if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "bad\nname", "role": "editor"}, admin.opts()...); r.Status != 422 {
		t.Fatalf("control characters in a group name: %d", r.Status)
	}
	// the declared group is listed (read only) and cannot be deleted or edited through the local group routes
	g := e.do("GET", "/v1/access/groups", nil, admin.opts()...)
	if !strings.Contains(string(g.Raw), `"id":"idp:Domain Admins"`) {
		t.Fatalf("declared idp group not listed: %s", g.Raw)
	}
	if r := e.do("PATCH", "/v1/access/groups/idp:Domain%20Admins", map[string]any{"description": "x"}, admin.opts()...); r.Status != 409 {
		t.Errorf("edit an idp group: %d %s", r.Status, r.Raw)
	}
	if r := e.do("PUT", "/v1/access/groups/idp:Domain%20Admins/members/root", nil, admin.opts()...); r.Status != 422 && r.Status != 400 && r.Status != 409 {
		t.Errorf("add a member to an idp group: %d %s", r.Status, r.Raw)
	}
}

func TestMigrationTurnsGroupMappingsIntoBindings(t *testing.T) {
	dir := t.TempDir()
	old, err := store.OpenModuleDB(dir, "auth", migrations[:4])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO group_roles(tenant_id,grp,role) VALUES('acme','ops','editor'),('acme','Domain Admins','viewer'),('globex','ops','viewer')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	db, err := OpenDB(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(Config{DB: db, DefaultTenant: "acme", HashParams: &fastHash, Audit: &recAudit{}})
	if err != nil {
		t.Fatal(err)
	}
	ms, _ := s.ListGroupMappings(context.Background(), "acme")
	if len(ms) != 2 || ms[0].Group != "Domain Admins" || ms[1].Group != "ops" || ms[1].Role != "editor" {
		t.Fatalf("mappings after migration: %v", ms)
	}
	if other, _ := s.ListGroupMappings(context.Background(), "globex"); len(other) != 1 || other[0].Role != "viewer" {
		t.Fatalf("tenants stay apart: %v", other)
	}
	gs, _ := s.ListGroups(context.Background(), "acme")
	if len(gs) != 2 || gs[0].Source != "idp" {
		t.Fatalf("idp groups after migration: %v", gs)
	}
	// a person whose login claim carries "ops" gets the role
	u := &User{ID: "u1", Username: "x", Groups: []string{"ops"}, tenantID: "acme", Roles: []string{}}
	p, err := s.effective(context.Background(), u)
	if err != nil || !slices.Contains(p.Roles, "editor") || !slices.Contains(p.Groups, "idp:ops") {
		t.Fatalf("effective after migration: %+v %v", p, err)
	}
}

func TestIdPGroupsComeFromTheVerifiedClaimOnly(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	b := pxBase + "/v1/access"
	boss := proxyHdr("boss@example.com")
	// the group claim of the proxy is imported at login and listed, read only
	e.get(pxBase+"/v1/auth/me", proxyHdr("pat@example.com", httpapi.HeaderGroups, "ops, Domain Admins"))
	gs := e.get(b+"/groups", boss)
	if gs.status != 200 || !strings.Contains(gs.raw, `"idp:ops"`) || !strings.Contains(gs.raw, `"idp:Domain Admins"`) {
		t.Fatalf("idp groups not imported: %d %s", gs.status, gs.raw)
	}
	// binding a role to the idp group gives it to the people the claim names, and only them
	if r := e.call("PUT", b+"/bindings", map[string]any{"kind": "group", "principal": "idp:ops", "role": "editor"}, boss); r.status != 200 {
		t.Fatalf("bind: %d %s", r.status, r.raw)
	}
	sc := func(h map[string]string) []string { return strs(e.get(pxBase+"/v1/auth/me", h).json["scopes"]) }
	if !slices.Contains(sc(proxyHdr("pat@example.com", httpapi.HeaderGroups, "ops")), "write") {
		t.Error("a member of the idp group did not get the role")
	}
	if slices.Contains(sc(proxyHdr("pat@example.com")), "write") {
		t.Error("the role stayed after the claim dropped the group")
	}
	// a local group called ops is another thing: it neither confers the idp binding nor can it be made to look like it
	if r := e.call("POST", b+"/groups", map[string]any{"name": "ops"}, boss); r.status != 201 || r.json["id"] != "local:ops" {
		t.Fatalf("local ops: %d %s", r.status, r.raw)
	}
	if r := e.call("PUT", b+"/groups/local:ops/members/pat@example.com", nil, boss); r.status != 200 {
		t.Fatalf("add pat: %d %s", r.status, r.raw)
	}
	if slices.Contains(sc(proxyHdr("pat@example.com")), "write") {
		t.Error("a local group named like an idp group conferred its role")
	}
	if r := e.call("PUT", b+"/groups/idp:ops/members/pat@example.com", nil, boss); r.status == 200 {
		t.Errorf("a member was added to a read only group: %d", r.status)
	}
	// a person whose claim says "local:ops" gets the idp group "idp:local:ops", never the local group
	if r := e.call("PUT", b+"/bindings", map[string]any{"kind": "group", "principal": "local:ops", "role": "admin"}, boss); r.status != 200 {
		t.Fatalf("bind local ops to admin: %d %s", r.status, r.raw)
	}
	if slices.Contains(sc(proxyHdr("eve@example.com", httpapi.HeaderGroups, "local:ops")), "admin") {
		t.Fatal("a forged claim reached a local group")
	}
	// a forwarded header only counts with the proxy secret
	if r := e.get(pxBase+"/v1/auth/me", map[string]string{httpapi.HeaderUser: "mallory", httpapi.HeaderGroups: "ops"}); r.status != 401 {
		t.Errorf("forwarded identity without the secret: %d", r.status)
	}
	// oversize and odd group names are not imported into the listing
	e.get(pxBase+"/v1/auth/me", proxyHdr("pat@example.com", httpapi.HeaderGroups, strings.Repeat("x", 300)+",ok1"))
	if gs := e.get(b+"/groups", boss); strings.Contains(gs.raw, strings.Repeat("x", 300)) || !strings.Contains(gs.raw, `"idp:ok1"`) {
		t.Errorf("group names are not bounded: %s", tail(gs.raw))
	}
}

func tail(s string) string {
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }

// X25.p27a (R129-02): adding a person to a group is checked by the member gate (what the group lends that only an owner may hand out). A refusal is audited as
// denied and nobody is added; an allowed addition says in its audit row what the group lends; no gate set, no change in behaviour.
func TestAddMemberGate(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	e.do("POST", "/v1/access/groups", map[string]any{"name": "ops"}, admin.opts()...)
	viID := e.userID("vi")
	ctx := context.Background()
	actor := func(id string) tenant.Principal {
		return tenant.Principal{TenantID: "acme", UserID: id, Scopes: []string{"admin"}, Roles: []string{"admin"}, AuthMethod: tenant.AuthSession}
	}
	members := func() int {
		g, err := e.s.GetGroup(ctx, "acme", "local:ops")
		if err != nil {
			t.Fatal(err)
		}
		return len(g.Members)
	}
	var asked []string
	e.s.SetMemberGate(func(_ context.Context, tn, actorID, groupID string) ([]string, error) {
		asked = append(asked, tn+"|"+actorID+"|"+groupID)
		if actorID != "owner" {
			return nil, apierr.Forbidden("owner_only_grant", "only the owner can lend this access to others or take it back", "Ask the owner.")
		}
		return []string{"core.serviceidentity/si_1"}, nil
	})
	err := e.s.AddMember(ctx, actor("root"), "local:ops", viID, false)
	if ae := apierr.From(err); err == nil || ae.Code != "owner_only_grant" {
		t.Fatalf("a non-owner adds to a group that lends use: %v", err)
	}
	if members() != 0 {
		t.Fatal("the person was added in spite of the refusal")
	}
	if err := e.s.AddMember(ctx, actor("root"), "local:ops", viID, true); err == nil {
		t.Error("the dry run says something else")
	}
	rows := e.s.cfg.Audit.(*recAudit).es
	last := rows[len(rows)-1]
	if last.Action != "access.member.add" || last.Outcome != "denied" || last.Detail["reason"] != "owner_only_grant" {
		// the dry run writes no row; the refusal before it did
		found := false
		for _, r := range rows {
			found = found || r.Action == "access.member.add" && r.Outcome == "denied" && r.Detail["reason"] == "owner_only_grant"
		}
		if !found {
			t.Errorf("the refusal is not audited: %+v", last)
		}
	}
	if err := e.s.AddMember(ctx, actor("owner"), "local:ops", viID, false); err != nil || members() != 1 {
		t.Fatalf("the owner adds: %v", err)
	}
	rows = e.s.cfg.Audit.(*recAudit).es
	row := rows[len(rows)-1]
	if row.Action != "access.member.add" || row.Outcome != "ok" || row.Detail["lendsUseOf"] == nil {
		t.Errorf("the row says what the group lends: %+v", row)
	}
	if len(asked) < 2 || asked[0] != "acme|root|local:ops" {
		t.Errorf("the gate was asked about the right group and actor: %v", asked)
	}
	// without a gate nothing changes
	e.s.SetMemberGate(nil)
	e.mkUser(admin, "vi2", "viewer")
	if err := e.s.AddMember(ctx, actor("root"), "local:ops", e.userID("vi2"), false); err != nil {
		t.Errorf("no gate: %v", err)
	}
}
