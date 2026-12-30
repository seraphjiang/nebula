package auth

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/tenant"
)

// R150-01: the dry run of a removal runs every check of the real call, so it answers the same status and code, erases nothing and writes no row
// of the erase kind (a refusal leaves the same denied row either way); a valid one answers 200 with the counts.
func TestDryRunRemovalAnswersLikeTheRealCall(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "pat", "editor")
	e.mkUser(admin, "dis", "editor")
	patID, rootID, disID := e.userID("pat"), e.userID("root"), e.userID("dis")
	e.do("PATCH", "/v1/auth/users/"+disID, map[string]any{"disabled": true}, admin.opts()...)
	rec, _ := e.s.cfg.Audit.(*recAudit)
	okRows := func() int {
		if rec == nil {
			return 0
		}
		rec.mu.Lock()
		defer rec.mu.Unlock()
		n := 0
		for _, en := range rec.es {
			if en.Action == "access.user.delete" && en.Outcome == "ok" {
				n++
			}
		}
		return n
	}
	cases := []struct {
		name string
		id   string
		body map[string]any
	}{
		{"wrong password", patID, map[string]any{"password": "not the password"}},
		{"yourself", rootID, map[string]any{"password": adminPW}},
		{"unknown person", "u_nobody", map[string]any{"password": adminPW}},
		{"unknown successor", patID, map[string]any{"password": adminPW, "successor": "u_nobody"}},
		{"disabled successor", patID, map[string]any{"password": adminPW, "successor": disID}},
		{"the person as successor", patID, map[string]any{"password": adminPW, "successor": patID}},
	}
	for _, c := range cases {
		dry := e.do("DELETE", "/v1/auth/users/"+c.id+"?dryRun=true", c.body, admin.opts()...)
		real := e.do("DELETE", "/v1/auth/users/"+c.id, c.body, admin.opts()...)
		if dry.Status != real.Status || dry.code() != real.code() || dry.Status < 400 {
			t.Errorf("%s: dry %d %s, real %d %s", c.name, dry.Status, dry.code(), real.Status, real.code())
		}
	}
	if !userExists(e, patID) || okRows() != 0 {
		t.Fatal("a refused removal removed the person or wrote an ok row")
	}
	// a valid dry run: 200 with numbers, nothing erased, no ok row
	dry := e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": adminPW}, admin.opts()...)
	if dry.Status != 200 {
		t.Fatalf("valid dry run: %d %s", dry.Status, dry.Raw)
	}
	if !strings.Contains(string(dry.Raw), `"counts"`) || !strings.Contains(string(dry.Raw), `"sessions"`) || !strings.Contains(string(dry.Raw), `"tokens"`) {
		t.Errorf("counts: %s", dry.Raw)
	}
	if !userExists(e, patID) || okRows() != 0 {
		t.Fatal("a valid dry run erased or audited the removal")
	}
}

// R150-01: the hold rules and the last administrator guard are met by the dry run too.
func TestDryRunMeetsTheHoldRulesAndTheLastAdministratorGuard(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	ctx := context.Background()
	if err := e.s.PutRole(ctx, "acme", Role{Name: "runner", Scopes: []string{"run", "read"}, Datasources: []string{"*"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateUser(ctx, "acme", "rr", "a-long-password-rr", []string{"runner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateUser(ctx, "acme", "ed", "a-long-password-ed", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	rr, ed, root := e.userID("rr"), e.userID("ed"), e.userID("root")
	actor := tenant.Principal{TenantID: "acme", UserID: "ghost", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	same := func(name, id, succ string, a tenant.Principal) {
		t.Helper()
		_, de := e.s.RemoveUser(ctx, a, id, succ, true)
		if de == nil || !strings.Contains(de.Error(), "") {
			t.Errorf("%s: the dry run said fine", name)
			return
		}
		_, re := e.s.RemoveUser(ctx, a, id, succ, false)
		if re == nil || de.Error() != re.Error() {
			t.Errorf("%s: dry %v, real %v", name, de, re)
		}
	}
	same("person holds more", rr, "", actor)        // the person holds run, the actor does not
	same("successor holds more", ed, rr, actor)     // the successor holds run
	same("the last administrator", root, ed, actor) // root is the only administrator
	for _, id := range []string{rr, ed, root} {
		if !userExists(e, id) {
			t.Errorf("%s was removed by a refused call", id)
		}
	}
}

// R152-01: the step-up counts failures like a sign-in, and a locked account answers like the sign-in route does: 429 `locked` with Retry-After,
// dry or real, even with the right password; it was a 500 before. The answer carries nothing that helps guessing.
func TestStepUpLockoutAnswers429LikeSignIn(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "pat", "editor")
	patID := e.userID("pat")
	del := func(pw, q string) resp {
		return e.do("DELETE", "/v1/auth/users/"+patID+q, map[string]any{"password": pw}, admin.opts()...)
	}
	for i := 0; i < 5; i++ {
		q := ""
		if i%2 == 0 {
			q = "?dryRun=true" // dry and real count the same
		}
		if r := del("wrong-password-"+strconv.Itoa(i), q); r.Status != 403 {
			t.Fatalf("wrong password %d: %d %s", i, r.Status, r.Raw)
		}
	}
	for _, q := range []string{"?dryRun=true", ""} {
		r := del(adminPW, q)
		if r.Status != 429 || r.code() != "locked" || r.Header.Get("Retry-After") == "" {
			t.Fatalf("locked %q: %d %s retry-after %q", q, r.Status, r.Raw, r.Header.Get("Retry-After"))
		}
		if strings.Contains(string(r.Raw), "step_up") || strings.Contains(strings.ToLower(string(r.Raw)), "root") {
			t.Errorf("the answer says more than the sign-in does: %s", r.Raw)
		}
	}
	login := e.do("POST", "/auth/login", map[string]string{"username": "root", "password": adminPW})
	if login.Status != 429 || login.Header.Get("Retry-After") == "" {
		t.Fatalf("sign-in of the same account: %d", login.Status)
	}
	if !userExists(e, patID) {
		t.Fatal("a locked call removed the person")
	}
}

// R152-01 (a): the last administrator guard answers before any row that says "ok": the log reads denied, never ok then failed.
func TestLastAdministratorRefusalWritesNoOkRow(t *testing.T) {
	e := newEnv(t, opts{})
	e.adminSession()
	ctx := context.Background()
	if _, err := e.s.CreateUser(ctx, "acme", "ed", "a-long-password-ed", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	actor := tenant.Principal{TenantID: "acme", UserID: "ghost", Scopes: []string{"admin"}, AuthMethod: tenant.AuthSession}
	if _, err := e.s.RemoveUser(ctx, actor, e.userID("root"), e.userID("ed"), false); err == nil {
		t.Fatal("the last administrator was removed")
	}
	rec, _ := e.s.cfg.Audit.(*recAudit)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var denied int
	for _, en := range rec.es {
		if en.Action != "access.user.delete" {
			continue
		}
		if en.Outcome == "ok" || en.Outcome == "failed" {
			t.Errorf("a row says %s for a refused removal", en.Outcome)
		}
		if en.Outcome == "denied" {
			denied++
		}
	}
	if denied != 1 {
		t.Errorf("denied rows: %d", denied)
	}
}
