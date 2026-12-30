package auth

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

func userExists(e *env, id string) bool {
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=?`, id).Scan(&n)
	return n == 1
}

// R143-02: removing a person: who may, the step-up, the guards, the audit row before the removal, the successor the hooks receive, a failed hook
// that leaves the person in place, and no trace of the person in the identity database afterwards.
func TestRemoveUser(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "pat", "editor")
	e.mkUser(admin, "quinn", "editor")
	e.mkUser(admin, "dis", "editor")
	pat, _ := e.login("pat", "a-long-password-pat")
	quinn, _ := e.login("quinn", "a-long-password-quinn")
	patID, quinnID, rootID, disID := e.userID("pat"), e.userID("quinn"), e.userID("root"), e.userID("dis")
	e.do("PATCH", "/v1/auth/users/"+disID, map[string]any{"disabled": true}, admin.opts()...)
	del := func(s session, id string, body map[string]any, q string) resp {
		return e.do("DELETE", "/v1/auth/users/"+id+q, body, s.opts()...)
	}
	pw := map[string]any{"password": adminPW}

	// who: an editor is refused, and so is a wrong or missing password, the person themselves, and an unknown person
	if r := del(quinn, patID, pw, ""); r.Status != 403 {
		t.Errorf("an editor removes a person: %d %s", r.Status, r.Raw)
	}
	if r := del(admin, patID, map[string]any{"password": "not the password"}, ""); r.Status != 403 || r.code() != "step_up_required" {
		t.Errorf("wrong password: %d %s", r.Status, r.Raw)
	}
	if r := del(admin, patID, map[string]any{}, ""); r.Status != 403 && r.Status != 422 {
		t.Errorf("no password: %d %s", r.Status, r.Raw)
	}
	if r := del(admin, rootID, pw, ""); r.Status != 409 || r.code() != "cannot_delete_self" {
		t.Errorf("yourself: %d %s", r.Status, r.Raw)
	}
	if r := del(admin, "u_nobody", pw, ""); r.Status != 404 {
		t.Errorf("unknown person: %d %s", r.Status, r.Raw)
	}
	// another tenant's administrator gets the same 404 as for a person who does not exist
	other := tenant.Principal{TenantID: "elsewhere", UserID: "x", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	if _, err := e.s.RemoveUser(context.Background(), other, patID, "", false); err == nil || !strings.Contains(err.Error(), "no such user") {
		t.Errorf("another tenant: %v", err)
	}
	// the successor must be an active person of the tenant
	for name, succ := range map[string]string{"unknown": "u_nobody", "disabled": disID, "the person": patID} {
		if r := del(admin, patID, map[string]any{"password": adminPW, "successor": succ}, ""); r.Status != 422 {
			t.Errorf("%s successor: %d %s", name, r.Status, r.Raw)
		}
	}
	if !userExists(e, patID) {
		t.Fatal("a refused removal removed the person")
	}
	// a dry run checks and removes nothing
	if r := del(admin, patID, pw, "?dryRun=true"); r.Status != 204 && r.Status != 200 {
		t.Errorf("dry run: %d %s", r.Status, r.Raw)
	}
	if !userExists(e, patID) {
		t.Fatal("a dry run removed the person")
	}

	// the hooks run before the row goes, receive the successor, and a failure leaves the person in place
	var gotSucc, gotUser string
	failing := true
	e.s.OnUserRemoved(func(ctx context.Context, tn, id string) error {
		gotSucc, gotUser = tenant.SuccessorFrom(ctx), id
		if failing {
			return errors.New("hook down")
		}
		if !userExists(e, id) {
			t.Error("the hook ran after the row was deleted")
		}
		return nil
	})
	if r := del(admin, patID, pw, ""); r.Status < 500 {
		t.Errorf("a failing hook was answered %d", r.Status)
	}
	if gotSucc != rootID || gotUser != patID {
		t.Errorf("hook got successor %q for %q", gotSucc, gotUser)
	}
	failing = false
	// no audit writer, no removal
	good := e.s.cfg.Audit
	fa := &failAudit{}
	fa.fail.Store(true)
	e.s.cfg.Audit = fa
	if r := del(admin, patID, pw, ""); r.Status != 503 {
		t.Errorf("removal with a broken audit log: %d %s", r.Status, r.Raw)
	}
	e.s.cfg.Audit = good
	if !userExists(e, patID) {
		t.Fatal("the person was removed without an audit row")
	}
	if r := del(admin, patID, map[string]any{"password": adminPW, "successor": quinnID}, ""); r.Status != 204 && r.Status != 200 {
		t.Fatalf("remove: %d %s", r.Status, r.Raw)
	}
	if gotSucc != quinnID {
		t.Errorf("the named successor was not passed on: %q", gotSucc)
	}
	if userExists(e, patID) {
		t.Fatal("still there")
	}
	// the person's session and token end with them, and no row of the identity database names them
	if r := e.do("GET", "/v1/auth/me", nil, pat.opts()...); r.Status != 401 {
		t.Errorf("the removed person's session: %d", r.Status)
	}
	for _, q := range []string{`SELECT COUNT(*) FROM sessions WHERE user_id=?`, `SELECT COUNT(*) FROM tokens WHERE owner_id=?`, `SELECT COUNT(*) FROM local_group_members WHERE user_id=?`, `SELECT COUNT(*) FROM bindings WHERE principal=?`, `SELECT COUNT(*) FROM oauth_codes WHERE user_id=?`} {
		var n int
		_ = e.s.db.QueryRow(q, patID).Scan(&n)
		if n != 0 {
			t.Errorf("%d row(s) remain: %s", n, q)
		}
	}
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM login_failures WHERE username='pat'`).Scan(&n)
	if n != 0 {
		t.Error("sign-in failures of the removed person remain")
	}
	// the audit rows: the removal names only the opaque ids
	rec, _ := good.(*recAudit)
	if rec == nil {
		return
	}
	found := false
	for _, en := range rec.es {
		if en.Action == "access.user.delete" && en.Outcome == "ok" {
			found = true
			if en.Target != "user/"+patID || strings.Contains(strings.ToLower(jsonOf(en.Detail)), "pat") {
				t.Errorf("audit row: %+v", en)
			}
		}
	}
	if !found {
		t.Error("no access.user.delete row")
	}
}

func jsonOf(m map[string]any) string {
	var b strings.Builder
	for k, v := range m {
		b.WriteString(k)
		b.WriteString("=")
		if s, ok := v.(string); ok {
			b.WriteString(s)
		}
		b.WriteString(";")
	}
	return b.String()
}

// R143-02: an administrator cannot remove a person who holds more than they do (the rule of every other change to a person, R58-02).
func TestRemoveUserNeedsToHoldWhatThePersonHolds(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "runner", Scopes: []string{"run", "read"}, Datasources: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	_ = admin
	if _, err := e.s.CreateUser(context.Background(), "acme", "rr", "a-long-password-rr", []string{"runner"}); err != nil {
		t.Fatal(err)
	}
	actor := tenant.Principal{TenantID: "acme", UserID: e.userID("root"), Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	_, err := e.s.RemoveUser(context.Background(), actor, e.userID("rr"), "", false)
	if err == nil || !strings.Contains(err.Error(), "escalation") && !strings.Contains(err.Error(), "run") {
		t.Fatalf("an administrator without run removed a person who holds run: %v", err)
	}
	if !userExists(e, e.userID("rr")) {
		t.Fatal("the person was removed")
	}
	actor.Scopes = []string{"admin", "run", "read"}
	if _, err := e.s.RemoveUser(context.Background(), actor, e.userID("rr"), "", false); err != nil {
		t.Fatalf("an administrator who holds run: %v", err)
	}
}
