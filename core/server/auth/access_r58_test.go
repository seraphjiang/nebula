package auth

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// Reviewer pass 58 (R58-01 to R58-07) regression tests.

// R58-01: the older user, role and mapping routes need a session too: a leaked admin token cannot add an administrator.
func TestR5801LegacyAccessRoutesAreSessionOnly(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	viID := e.userID("vi")
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"admin"}}, admin.opts()...).JSON["token"].(string)
	before := len(e.s.cfg.Audit.(*recAudit).es)
	for name, c := range map[string]struct {
		method, path string
		body         any
	}{
		"create user":     {"POST", "/v1/auth/users", map[string]any{"username": "evil", "password": "a-long-password-evil", "roles": []string{"admin"}}},
		"update user":     {"PATCH", "/v1/auth/users/" + viID, map[string]any{"roles": []string{"admin"}}},
		"reset password":  {"PATCH", "/v1/auth/users/" + viID, map[string]any{"password": "another-long-password"}},
		"put role":        {"PUT", "/v1/auth/roles/x", map[string]any{"scopes": []string{"read"}}},
		"delete role":     {"DELETE", "/v1/auth/roles/x", nil},
		"put mapping":     {"PUT", "/v1/auth/group-mappings", map[string]any{"group": "ops", "role": "admin"}},
		"delete mapping":  {"DELETE", "/v1/auth/group-mappings?group=ops&role=admin", nil},
		"dry run mapping": {"PUT", "/v1/auth/group-mappings?dryRun=true", map[string]any{"group": "ops", "role": "admin"}},
	} {
		if r := e.do(c.method, c.path, c.body, withBearer(tok)); r.Status != 403 || r.code() != "session_required" {
			t.Errorf("%s with an admin token: %d %s", name, r.Status, r.Raw)
		}
	}
	// nothing happened, every refusal is on the record
	if n := e.s.db; n == nil {
		t.Fatal()
	}
	var users, maps int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users)
	e.s.db.QueryRow(`SELECT COUNT(*) FROM bindings`).Scan(&maps)
	if users != 2 || maps != 0 {
		t.Errorf("a refused call changed something: users=%d bindings=%d", users, maps)
	}
	denied := 0
	for _, en := range e.s.cfg.Audit.(*recAudit).es[before:] {
		if en.Outcome == "denied" && en.Detail["reason"] == "not_a_session" {
			denied++
		}
	}
	if denied != 8 {
		t.Errorf("denied rows: %d, want 8", denied)
	}
	// the same calls work in a session
	if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "ops", "role": "editor"}, admin.opts()...); r.Status != 200 {
		t.Errorf("session mapping: %d %s", r.Status, r.Raw)
	}
}

// R58-02: resetting, unlocking, disabling or changing the roles of someone who holds more than you would be a way to use it.
func TestR5802TakeoverNeedsTheTargetsAccess(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "runner", Scopes: []string{"read", "run"}, Datasources: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateUser(context.Background(), "acme", "rn", "a-long-password-rn", []string{"runner"}); err != nil {
		t.Fatal(err)
	}
	e.mkUser(admin, "vi", "viewer")
	rn, vi := e.userID("rn"), e.userID("vi")
	for name, patch := range map[string]map[string]any{
		"password": {"password": "another-long-password"}, "disable": {"disabled": true}, "roles": {"roles": []string{"viewer"}},
	} {
		if r := e.do("PATCH", "/v1/auth/users/"+rn, patch, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("%s of a run holder: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := e.do("POST", "/v1/auth/users/"+rn+"/unlock", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 403 || r.code() != "escalation_refused" { // the unlock route meets the same rule
		t.Errorf("unlock of a run holder: %d %s", r.Status, r.Raw)
	}
	if _, r := e.login("rn", "a-long-password-rn"); r.Status != 200 {
		t.Error("the run holder's password changed")
	}
	// a person with less is fine, and so is an actor who holds run
	if r := e.do("PATCH", "/v1/auth/users/"+vi, map[string]any{"password": "another-long-password"}, admin.opts()...); r.Status != 200 {
		t.Errorf("reset of an ordinary person: %d %s", r.Status, r.Raw)
	}
	holder := tenant.Principal{TenantID: "acme", UserID: "op", Scopes: []string{"admin", "run"}, AuthMethod: tenant.AuthSession}
	if _, err := e.s.UpdateUserBy(context.Background(), holder, rn, UserPatch{Unlock: true}); err != nil {
		t.Errorf("an actor who holds the same: %v", err)
	}
	// the password is never in the audit record
	for _, en := range e.s.cfg.Audit.(*recAudit).es {
		for _, v := range en.Detail {
			if str, ok := v.(string); ok && str == "another-long-password" {
				t.Fatal("a password reached the audit log")
			}
		}
	}
}

// R58-03: two administrators demoted at the same moment: exactly one change goes through.
func TestR5803ConcurrentDemotionOfTheLastTwoAdministrators(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	rootID := e.userID("root")
	e.mkUser(admin, "x", "admin")
	xID := e.userID("x")
	actor := tenant.Principal{TenantID: "acme", UserID: "op", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	ctx := context.Background()
	admins := func() int {
		n, err := e.s.activeAdmins(ctx, e.s.db, "acme")
		if err != nil {
			t.Fatal(err)
		}
		return len(n)
	}
	for round := 0; round < 25; round++ {
		for _, id := range []string{rootID, xID} {
			if _, err := e.s.UpdateUser(ctx, "acme", id, UserPatch{Roles: &[]string{"admin"}}); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		start := make(chan struct{})
		for i, id := range []string{rootID, xID} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, errs[i] = e.s.UpdateUserBy(ctx, actor, id, UserPatch{Roles: &[]string{"viewer"}})
			}()
		}
		close(start)
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) || admins() != 1 {
			t.Fatalf("round %d: errors %v %v, administrators left %d", round, errs[0], errs[1], admins())
		}
	}
}

// R58-04 and R58-06: names in an access list mean one thing.
func TestR5804R5806NamesMeanOneThing(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	for _, n := range []string{"idp:finance", "local:ops"} {
		if r := e.do("PUT", "/v1/access/roles/"+n, map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 422 {
			t.Errorf("role %s: %d %s", n, r.Status, r.Raw)
		}
		if r := e.do("PUT", "/v1/auth/roles/"+n, map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 422 {
			t.Errorf("legacy role %s: %d", n, r.Status)
		}
		if err := e.s.PutRole(context.Background(), "acme", Role{Name: n, Scopes: []string{"read"}}); err == nil {
			t.Errorf("the system path accepted role %s", n)
		}
	}
	// a role and a local group cannot share a name, in either order
	e.do("PUT", "/v1/access/roles/analysts", map[string]any{"scopes": []string{"read"}}, admin.opts()...)
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "analysts"}, admin.opts()...); r.Status != 409 || r.code() != "name_taken" {
		t.Errorf("group named like a role: %d %s", r.Status, r.Raw)
	}
	e.do("POST", "/v1/access/groups", map[string]any{"name": "pilots"}, admin.opts()...)
	if r := e.do("PUT", "/v1/access/roles/pilots", map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 409 || r.code() != "name_taken" {
		t.Errorf("role named like a group: %d %s", r.Status, r.Raw)
	}
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM local_groups WHERE name='analysts'`).Scan(&n)
	if n != 0 {
		t.Error("a refused group was stored")
	}
	// a role created before the rule is reported at start
	if _, err := e.s.db.Exec(`INSERT INTO roles(tenant_id,name,scopes,datasources) VALUES('acme','idp:old','["read"]','[]')`); err != nil {
		t.Fatal(err)
	}
	var lb logBuf
	e.s.log = slogTo(&lb)
	e.s.reportReservedRoles()
	if !contains(lb.String(), "idp:old") {
		t.Errorf("legacy role not reported: %q", lb.String())
	}
}

// R58-05: effective access that moved moves the epoch; a hook that fails refuses the change.
func TestR5805EpochAndFailClosedHooks(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	viID := e.userID("vi")
	var bumps int
	var fail bool
	var mu sync.Mutex
	e.s.OnAccessChange(func(context.Context, string) error {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return errors.New("authz store down")
		}
		bumps++
		return nil
	})
	e.do("PATCH", "/v1/auth/users/"+viID, map[string]any{"roles": []string{"editor"}}, admin.opts()...)
	if bumps != 1 {
		t.Errorf("a role change did not move the epoch: %d", bumps)
	}
	// a login that changes the groups moves it
	if _, err := e.s.db.Exec(`UPDATE users SET ext_issuer='x' WHERE id=?`, viID); err != nil {
		t.Fatal(err)
	}
	e.s.noteIdPGroups(context.Background(), "acme", []string{"a"})
	mu.Lock()
	fail = true
	mu.Unlock()
	if r := e.do("PATCH", "/v1/auth/users/"+viID, map[string]any{"roles": []string{"viewer"}}, admin.opts()...); r.Status != 503 {
		t.Errorf("a change went through while the epoch could not move: %d %s", r.Status, r.Raw)
	}
	if u, _ := e.s.userByID(context.Background(), "acme", viID); !slices.Equal(u.Roles, []string{"editor"}) {
		t.Errorf("the refused change was stored: %v", u.Roles)
	}
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "late"}, admin.opts()...); r.Status != 503 {
		t.Errorf("group created: %d", r.Status)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	// the cleanup hook failing keeps the group (and its grants stay named, not revived)
	e.do("POST", "/v1/access/groups", map[string]any{"name": "keep"}, admin.opts()...)
	e.s.OnGroupRemoved(func(context.Context, string, string) error { return errors.New("authz store down") })
	if r := e.do("DELETE", "/v1/access/groups/local:keep", nil, admin.opts()...); r.Status != 503 {
		t.Errorf("group deleted although its grants could not go: %d", r.Status)
	}
	if _, err := e.s.GetGroup(context.Background(), "acme", "local:keep"); err != nil {
		t.Errorf("the group is gone: %v", err)
	}
	if r := e.do("POST", "/v1/access/groups", map[string]any{"name": "fresh"}, admin.opts()...); r.Status != 503 {
		t.Errorf("a group was created without cleaning stale grants: %d", r.Status)
	}
}

// R58-07: administrators who only exist by a claim do not count, and the alias fails closed without an audit writer.
func TestR5807ClaimAdministratorsDoNotCountAndAliasesAreAudited(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	rootID := e.userID("root")
	if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "corp-admins", "role": "admin"}, admin.opts()...); r.Status != 200 {
		t.Fatalf("map: %d %s", r.Status, r.Raw)
	}
	// a person whose claim carries corp-admins is an administrator now, but the guard does not rely on it
	if r := e.do("PATCH", "/v1/auth/users/"+rootID, map[string]any{"roles": []string{"viewer"}}, admin.opts()...); r.Status != 409 || r.code() != "last_admin" {
		t.Errorf("the last local administrator was demoted: %d %s", r.Status, r.Raw)
	}
	// without an audit writer nothing changes, through any alias
	e.s.cfg.Audit = nil
	if err := e.s.PutGroupMapping(context.Background(), "acme", "g", "editor"); err == nil {
		t.Error("alias put without an audit writer")
	}
	if err := e.s.DeleteGroupMapping(context.Background(), "acme", "corp-admins", "admin"); err == nil {
		t.Error("alias delete without an audit writer")
	}
	var n int
	e.s.db.QueryRow(`SELECT COUNT(*) FROM bindings`).Scan(&n)
	if n != 1 {
		t.Errorf("bindings %d", n)
	}
}

func contains(s, sub string) bool {
	return len(sub) > 0 && (len(s) >= len(sub)) && indexOf(s, sub) >= 0
}
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func slogTo(w *logBuf) *slog.Logger { return slog.New(slog.NewTextHandler(w, nil)) }
