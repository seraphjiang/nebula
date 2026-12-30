package auth

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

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

// R152-01: the step-up counts failures (p22-1: on its own counter), and a locked confirmation answers like the sign-in route does: 429 `locked` with Retry-After,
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
	// p22-1: the lock is the confirmation's own; signing in as the same account still works
	if r := e.do("POST", "/auth/login", map[string]string{"username": "root", "password": adminPW}); r.Status != 200 {
		t.Fatalf("sign-in of the same account while the confirmation is locked: %d", r.Status)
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

// p22-1: the confirmation has its own counter and lock. Wrong step-up passwords lock only the step-up, tell how many tries are left, do not grow
// the lock while it holds, end after their (shorter) time, and a success resets only the step-up counter.
func TestStepUpHasItsOwnCounterAndLock(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "pat", "editor")
	patID := e.userID("pat")
	del := func(pw string) resp {
		return e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": pw}, admin.opts()...)
	}
	for i := 0; i < 5; i++ {
		r := del("wrong-" + strconv.Itoa(i))
		left, ok := r.JSON["triesLeft"].(float64)
		if r.Status != 403 || !ok || int(left) != 4-i {
			t.Fatalf("wrong %d: %d %s", i, r.Status, r.Raw)
		}
	}
	first := del(adminPW)
	if first.Status != 429 || first.Header.Get("Retry-After") == "" {
		t.Fatalf("locked: %d %s", first.Status, first.Raw)
	}
	var until1 int64
	_ = e.s.db.QueryRow(`SELECT locked_until FROM stepup_failures`).Scan(&until1)
	// attempts while locked (right or wrong) neither count nor extend it
	e.clk.Add(2 * time.Minute)
	for i := 0; i < 4; i++ {
		if r := del("wrong-while-locked"); r.Status != 429 {
			t.Fatalf("while locked: %d", r.Status)
		}
	}
	var until2, fails int64
	_ = e.s.db.QueryRow(`SELECT locked_until, failures FROM stepup_failures`).Scan(&until2, &fails)
	if until2 != until1 || fails < 5 { // refused attempts are counted past the limit only to tell them from the allowed ones (R157-01)
		t.Fatalf("the lock moved: %d -> %d, failures %d", until1, until2, fails)
	}
	if r := e.do("GET", "/v1/auth/me", nil, admin.opts()...); r.Status != 200 {
		t.Fatalf("the session: %d", r.Status)
	}
	if r := e.do("POST", "/auth/login", map[string]string{"username": "root", "password": adminPW}); r.Status != 200 {
		t.Fatalf("sign-in: %d", r.Status)
	}
	// it ends on time (5 minutes from the fifth wrong password), and a right password then resets the counter
	e.clk.Add(3*time.Minute + 5*time.Second)
	if r := del(adminPW); r.Status != 200 {
		t.Fatalf("after the lock: %d %s", r.Status, r.Raw)
	}
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM stepup_failures`).Scan(&n)
	if n != 0 {
		t.Fatal("a successful confirmation left its counter")
	}
}

func TestStepUpSuccessResetsOnlyItsOwnCounter(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "pat", "editor")
	patID := e.userID("pat")
	for i := 0; i < 3; i++ { // three wrong sign-ins of root, three wrong confirmations
		e.do("POST", "/auth/login", map[string]string{"username": "root", "password": "nope"})
		e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": "nope"}, admin.opts()...)
	}
	if r := e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	var login, step int
	_ = e.s.db.QueryRow(`SELECT COALESCE(MAX(failures),0) FROM login_failures WHERE username='root'`).Scan(&login)
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM stepup_failures`).Scan(&step)
	if login != 3 || step != 0 {
		t.Fatalf("sign-in failures %d (want 3, untouched), step-up rows %d (want 0)", login, step)
	}
	// and the other way: a right sign-in does not reset the confirmation's count
	for i := 0; i < 2; i++ {
		e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": "nope"}, admin.opts()...)
	}
	e.login("root", adminPW)
	_ = e.s.db.QueryRow(`SELECT COALESCE(MAX(failures),0) FROM stepup_failures`).Scan(&step)
	if step != 2 {
		t.Fatalf("a sign-in reset the step-up counter: %d", step)
	}
	// five wrong sign-ins still lock sign-in (unchanged) and do not lock the confirmation
	for i := 0; i < 5; i++ {
		e.do("POST", "/auth/login", map[string]string{"username": "root", "password": "nope"})
	}
	if r := e.do("POST", "/auth/login", map[string]string{"username": "root", "password": adminPW}); r.Status != 429 {
		t.Fatalf("sign-in lock: %d", r.Status)
	}
	if r := e.do("DELETE", "/v1/auth/users/"+patID+"?dryRun=true", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 200 {
		t.Fatalf("the sign-in lock reached the confirmation: %d", r.Status)
	}
}

// A second wrong password that raced past the lock check (two requests at once) must not move a lock that is already running.
func TestStepUpFailureWhileLockedDoesNotMoveTheLock(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	_ = admin
	id := e.userID("root")
	for i := 0; i < 5; i++ {
		_, _ = e.s.stepUpReserve(context.Background(), "acme", id)
	}
	var until1 int64
	_ = e.s.db.QueryRow(`SELECT locked_until FROM stepup_failures`).Scan(&until1)
	e.clk.Add(90 * time.Second)
	_, _ = e.s.stepUpReserve(context.Background(), "acme", id) // the raced attempt
	var until2 int64
	_ = e.s.db.QueryRow(`SELECT locked_until FROM stepup_failures`).Scan(&until2)
	if until1 == 0 || until1 != until2 {
		t.Fatalf("the lock moved: %d -> %d", until1, until2)
	}
}
