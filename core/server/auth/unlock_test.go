package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

// R158-03: the lock stays per name (it is what stops password guessing), and there are ways back in: the administrator API with a step-up, and
// the operator command on the server host.

func lockOut(e *env, name string) {
	for i := 0; i < 5; i++ {
		e.login(name, "bad-password-bad")
	}
}

func TestUnlockUserIsSessionOnlyStepUpAuditedAndDryRunsClean(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	admin := e.adminSession()
	e.mkUser(admin, "vic", "viewer")
	vic := e.userID("vic")
	lockOut(e, "vic")
	locked := func() bool { _, r := e.login("vic", "a-long-password-vic"); return r.Status == 429 }
	if !locked() {
		t.Fatal("setup: vic is not locked")
	}
	path := "/v1/auth/users/" + vic + "/unlock"
	aud := e.s.cfg.Audit.(*recAudit)
	unlocks := func() (n int) {
		aud.mu.Lock()
		defer aud.mu.Unlock()
		for _, en := range aud.es {
			if en.Action == "access.user.unlock" && en.Outcome == "ok" {
				n++
			}
		}
		return
	}
	// an API token, even with the admin scope, never clears a lock
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"admin"}}, admin.opts()...).JSON["token"].(string)
	if r := e.do("POST", path, map[string]any{"password": adminPW}, withBearer(tok)); r.Status != 403 || r.code() != "session_required" {
		t.Fatalf("token: %d %s", r.Status, r.Raw)
	}
	// no password, a wrong password: step-up
	if r := e.do("POST", path, map[string]any{"password": ""}, admin.opts()...); r.Status != 403 || r.code() != "step_up_required" {
		t.Fatalf("no password: %d %s", r.Status, r.Raw)
	}
	if r := e.do("POST", path, map[string]any{"password": "nope-nope-nope"}, admin.opts()...); r.Status != 403 || r.code() != "step_up_required" || r.JSON["triesLeft"] == nil {
		t.Fatalf("wrong password: %d %s", r.Status, r.Raw)
	}
	if !locked() || unlocks() != 0 {
		t.Fatal("a refused call cleared the lock")
	}
	// a dry run checks everything and clears nothing
	if r := e.do("POST", path+"?dryRun=true", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 200 || r.JSON["dryRun"] != true || r.JSON["signInLocked"] != true {
		t.Fatalf("dry run: %d %s", r.Status, r.Raw)
	}
	if !locked() || unlocks() != 0 {
		t.Fatal("a dry run cleared the lock or wrote an unlock row")
	}
	// the audit writer is down: no row, no unlock
	fa := &failAudit{}
	fa.fail.Store(true)
	e.s.cfg.Audit = fa
	if r := e.do("POST", path, map[string]any{"password": adminPW}, admin.opts()...); r.Status == 200 {
		t.Fatalf("unlocked without an audit row: %s", r.Raw)
	}
	e.s.cfg.Audit = aud
	if !locked() {
		t.Fatal("the lock went although the audit row could not be written")
	}
	// the real call, twice with one Idempotency-Key: one unlock
	for i := 0; i < 2; i++ {
		if r := e.do("POST", path, map[string]any{"password": adminPW}, append(admin.opts(), withHeader("Idempotency-Key", "unlock-vic-1"))...); r.Status != 200 || r.JSON["signInLocked"] != true || r.JSON["dryRun"] != false {
			t.Fatalf("unlock %d: %d %s", i, r.Status, r.Raw)
		}
	}
	if locked() {
		t.Fatal("still locked")
	}
	if _, r := e.login("vic", "a-long-password-vic"); r.Status != 200 {
		t.Fatalf("vic cannot sign in after the unlock: %d", r.Status)
	}
	if unlocks() != 1 {
		t.Fatalf("unlock rows: %d (want 1, the replay must not repeat it)", unlocks())
	}
	for _, en := range aud.es {
		if en.Action == "access.user.unlock" && en.Outcome == "ok" && (en.Target != "user/"+vic || en.Actor == "" || en.Detail["user"] != vic) { // the opaque id, never the name
			t.Fatalf("audit row: %+v", en)
		}
	}
	// someone of another workspace is not found, and nobody can unlock a person who does not exist
	if _, err := e.s.CreateUser(context.Background(), "globex", "gina", "a-long-password-gina", []string{"viewer"}); err != nil {
		t.Fatal(err)
	}
	var gid string
	_ = e.s.db.QueryRow(`SELECT id FROM users WHERE username='gina'`).Scan(&gid)
	for _, id := range []string{gid, "u_nobody"} {
		if r := e.do("POST", "/v1/auth/users/"+id+"/unlock", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 404 {
			t.Fatalf("%s: %d %s", id, r.Status, r.Raw)
		}
	}
	// a viewer cannot
	e.mkUser(admin, "wes", "viewer")
	ws, _ := e.login("wes", "a-long-password-wes")
	if r := e.do("POST", path, map[string]any{"password": "a-long-password-wes"}, ws.opts()...); r.Status != 403 {
		t.Fatalf("a viewer unlocked: %d", r.Status)
	}
}

// The per-address limiter (how often one address may try) and the per-name lock (how many wrong passwords a name takes) are two limits that
// meet in the same sign-in route: addresses do not share their try budget, and the name lock holds for every address, the right password included.
func TestPerAddressLimiterAndPerNameLockWorkTogether(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 3 }})
	e.adminSession()
	try := func(ip, user, pw string) (int, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"username":"`+user+`","password":"`+pw+`"}`))
		r.RemoteAddr = ip + ":4000"
		r.Header.Set("Content-Type", "application/json")
		e.s.hLogin(w, r)
		var code string
		if i := strings.Index(w.Body.String(), `"code":"`); i >= 0 {
			code = strings.SplitN(w.Body.String()[i+8:], `"`, 2)[0]
		}
		return w.Code, code
	}
	// one address is limited by how often it may try, before it can use up the name's tries
	for i := 0; i < 3; i++ {
		if st, _ := try("203.0.113.1", "root", "wrong-wrong-wrong"); st != http.StatusUnauthorized {
			t.Fatalf("try %d: %d", i, st)
		}
	}
	if st, code := try("203.0.113.1", "root", "wrong-wrong-wrong"); st != 429 || code != "rate_limited" {
		t.Fatalf("the address limiter: %d %s", st, code)
	}
	// two more wrong passwords from other addresses use the name's five tries up; the sixth try, from another address, is the lock
	for _, ip := range []string{"203.0.113.2", "203.0.113.3"} {
		if st, _ := try(ip, "root", "wrong-wrong-wrong"); st != http.StatusUnauthorized {
			t.Fatalf("%s: %d", ip, st)
		}
	}
	if st, code := try("203.0.113.4", "root", "wrong-wrong-wrong"); st != 429 || code != "locked" {
		t.Fatalf("the name lock: %d %s", st, code)
	}
	// a fresh address with the right password is refused too: the lock is the name's, not the address's
	if st, code := try("203.0.113.5", "root", adminPW); st != 429 || code != "locked" {
		t.Fatalf("right password from a fresh address: %d %s", st, code)
	}
	// the first address, its window passed, is now refused by the lock and not by the limiter
	e.clk.Add(61 * time.Second)
	if st, code := try("203.0.113.1", "root", adminPW); st != 429 || code != "locked" {
		t.Fatalf("after the window: %d %s", st, code)
	}
	// another name is not affected by the lock
	if st, _ := try("203.0.113.6", "someone-else", "wrong-wrong-wrong"); st != http.StatusUnauthorized {
		t.Fatalf("another name: %d", st)
	}
	// the lock ends on time
	e.clk.Add(15 * time.Minute)
	if st, _ := try("203.0.113.7", "root", adminPW); st != 200 {
		t.Fatalf("after the lock: %d", st)
	}
}

func TestUnlockOfflineWritesTheRowFirstAndClearsBoth(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	admin := e.adminSession()
	lockOut(e, "root")
	for i := 0; i < 5; i++ {
		_ = e.s.ConfirmPassword(context.Background(), tenant.Principal{TenantID: "acme", UserID: e.userID("root")}, "nope-nope-nope")
	}
	now := e.clk.Now()
	// no audit row, no unlock
	if _, err := UnlockOffline(context.Background(), e.s.db, "acme", "ROOT ", now, func(string, bool, bool) error { return errors.New("no audit") }); err == nil {
		t.Fatal("unlocked without an audit row")
	}
	if _, r := e.login("root", adminPW); r.Status != 429 {
		t.Fatalf("the failed unlock cleared the lock: %d", r.Status)
	}
	var seen struct {
		id            string
		signIn, stepU bool
	}
	res, err := UnlockOffline(context.Background(), e.s.db, "acme", "ROOT ", now, func(id string, a, b bool) error {
		seen.id, seen.signIn, seen.stepU = id, a, b
		return nil
	})
	if err != nil || !res.SignInLocked || !res.StepUpLocked || seen.id != e.userID("root") || !seen.signIn || !seen.stepU {
		t.Fatalf("%+v %v %+v", res, err, seen)
	}
	if _, r := e.login("root", adminPW); r.Status != 200 {
		t.Fatalf("after the unlock: %d", r.Status)
	}
	var n int
	_ = e.s.db.QueryRow(`SELECT COUNT(*) FROM stepup_failures`).Scan(&n)
	if n != 0 {
		t.Fatal("the confirmation counter stayed")
	}
	if _, err := UnlockOffline(context.Background(), e.s.db, "acme", "nobody", now, func(string, bool, bool) error { return nil }); !errors.Is(err, ErrNoSuchUser) {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := UnlockOffline(context.Background(), e.s.db, "globex", "root", now, func(string, bool, bool) error { return nil }); !errors.Is(err, ErrNoSuchUser) {
		t.Fatalf("another workspace: %v", err)
	}
	_ = admin
}

// R158-03 follow-up (p68a): the PATCH route no longer clears a lock. A stolen administrator session would otherwise clear another person's lock
// without the password and keep guessing; the only way is POST .../unlock (step-up, hold rule, audit row first). The rest of PATCH is unchanged.
func TestPatchUserRefusesUnlockAndNothingIsCleared(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	admin := e.adminSession()
	e.mkUser(admin, "vic", "viewer")
	vic := e.userID("vic")
	lockOut(e, "vic")
	aud := e.s.cfg.Audit.(*recAudit)
	before := len(aud.es)
	for _, body := range []map[string]any{{"unlock": true}, {"unlock": true, "roles": []string{"viewer"}}} {
		if r := e.do("PATCH", "/v1/auth/users/"+vic, body, admin.opts()...); r.Status != 422 || !strings.Contains(string(r.Raw), "/unlock") {
			t.Fatalf("PATCH %v: %d %s", body, r.Status, r.Raw)
		}
	}
	if _, r := e.login("vic", "a-long-password-vic"); r.Status != 429 {
		t.Fatalf("PATCH cleared the lock: %d", r.Status)
	}
	aud.mu.Lock()
	for _, en := range aud.es[before:] {
		if en.Outcome == "ok" {
			t.Errorf("an ok audit row for a refused change: %+v", en)
		}
	}
	aud.mu.Unlock()
	// the other fields of PATCH still work
	if r := e.do("PATCH", "/v1/auth/users/"+vic, map[string]any{"roles": []string{"editor"}}, admin.opts()...); r.Status != 200 {
		t.Fatalf("roles: %d %s", r.Status, r.Raw)
	}
	// and the route that does clear it needs the password
	if r := e.do("POST", "/v1/auth/users/"+vic+"/unlock", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 200 {
		t.Fatalf("unlock route: %d %s", r.Status, r.Raw)
	}
	if _, r := e.login("vic", "a-long-password-vic"); r.Status != 200 {
		t.Fatalf("after the unlock route: %d", r.Status)
	}
}
