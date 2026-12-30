package main

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const removalPass = "Setup-person-pass-2026-xyz!"

// roDB opens a module database of the running server for reading only.
func roDB(t *testing.T, dir, name string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, name)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func countWhere(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

// R143-02 through the real binary: a person with a session, a token, an agent conversation with a pending approval, a feedback item, a private
// and a shared dashboard and a saved query is removed by an administrator. Nothing personal remains but the opaque id in attribution columns and
// in the audit log, and what others used is handed over.
func TestRemovingAPersonErasesWhatIsStoredAboutThem(t *testing.T) {
	dir := t.TempDir()
	s := startRealServer(t, "NEBULA_DB="+filepath.Join(dir, "nebula.db"))
	root := s.Setup("root", removalPass)
	pat := s.AddUser(root, "pat", removalPass, "admin") // an administrator, so the assistant offers the tools that need approval
	quinn := s.AddUser(root, "quinn", removalPass, "editor")
	ids := map[string]string{}
	for _, u := range items(s.Do("GET", "/v1/auth/users", "", nil, root...)) {
		ids[u["username"].(string)], _ = u["id"].(string)
	}
	patID, rootID := ids["pat"], ids["root"]
	if patID == "" || rootID == "" {
		t.Fatalf("users: %v", ids)
	}

	// what pat stores
	tok := s.Do("POST", "/v1/tokens", "", map[string]any{"scopes": []string{"read"}, "label": "ci-token"}, pat...)
	s.mustStatus(t, "pat mints a token", tok, 201)
	patToken, _ := tok.JSON["token"].(string)
	s.mustStatus(t, "private dashboard", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:private1", "", map[string]any{"value": map[string]any{"id": "private1", "name": "PRIVATE-MARK"}}, pat...), 200)
	s.mustStatus(t, "team dashboard", s.Do("PUT", "/v1/ext-storage/nebula.dashboards/user/dashboards:team1", "", map[string]any{"value": map[string]any{"id": "team1", "name": "TEAM-MARK"}}, pat...), 200)
	s.mustStatus(t, "share the team dashboard", s.Do("PUT", "/v1/resources/nebula.dashboards.dashboard/dashboards:team1/grants", "", map[string]any{"kind": "group", "principal": "viewer", "level": "read"}, pat...), 200)
	s.mustStatus(t, "saved query", s.Do("PUT", "/v1/ext-storage/nebula.explorer/user/saved:q1", "", map[string]any{"value": map[string]any{"query": "SAVED-QUERY-MARK"}}, pat...), 200)
	s.mustStatus(t, "feedback", s.Do("POST", "/v1/feedback", "", map[string]any{"category": "idea", "text": "FEEDBACK-MARK from pat", "route": "/home"}, pat...), 201)
	ses := s.Do("POST", "/v1/agent/sessions", "", map[string]any{}, pat...)
	s.mustStatus(t, "agent session", ses, 200, 201)
	sesID, _ := ses.JSON["id"].(string)
	// a message that needs an approval: the run waits for it, so the request is abandoned once the approval is pending
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "POST", s.Base+"/v1/agent/sessions/"+sesID+"/messages", strings.NewReader(`{"text":"/tool createDatasource {\"name\":\"approval-mark\",\"type\":\"static\",\"config\":{}}"}`))
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(pat); i += 2 {
			req.Header.Set(pat[i], pat[i+1])
		}
		if r, err := http.DefaultClient.Do(req); err == nil {
			r.Body.Close()
		}
	}()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		r := s.Do("GET", "/v1/agent/sessions/"+sesID, "", nil, pat...)
		if p, _ := r.JSON["pendingApprovals"].([]any); len(p) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no approval became pending: %s", s.Do("GET", "/v1/agent/sessions/"+sesID, "", nil, pat...).Raw)
		}
	}
	cancel()

	// the request is refused unless it is an administrator's session with the administrator's own password
	del := "/v1/auth/users/" + patID
	body := func(pw string) map[string]any { return map[string]any{"password": pw} }
	s.mustStatus(t, "an editor removes", s.Do("DELETE", del, "", body(removalPass), quinn...), 403)
	s.mustStatus(t, "an api token removes", s.Do("DELETE", del, patToken, body(removalPass)), 403, 401)
	s.mustStatus(t, "no password", s.Do("DELETE", del, "", map[string]any{}, root...), 403, 422)
	r := s.Do("DELETE", del, "", body("not the password at all"), root...)
	s.mustStatus(t, "wrong password", r, 403)
	if r.Code() != "step_up_required" {
		t.Errorf("wrong password code %q", r.Code())
	}
	s.mustStatus(t, "yourself", s.Do("DELETE", "/v1/auth/users/"+rootID, "", body(removalPass), root...), 409)
	s.mustStatus(t, "unknown person", s.Do("DELETE", "/v1/auth/users/u_nobody", "", body(removalPass), root...), 404)
	s.mustStatus(t, "unknown successor", s.Do("DELETE", del, "", map[string]any{"password": removalPass, "successor": "u_nobody"}, root...), 422)
	s.mustStatus(t, "dry run", s.Do("DELETE", del+"?dryRun=true", "", body(removalPass), root...), 200)
	if countWhere(t, roDB(t, dir, "auth.db"), `SELECT COUNT(*) FROM users WHERE id=?`, patID) != 1 {
		t.Fatal("a refused or dry run removal removed the person")
	}

	s.mustStatus(t, "remove", s.Do("DELETE", del, "", body(removalPass), root...), 200)

	// pat is gone and so is everything pat held
	s.mustStatus(t, "pat signs in", s.Do("POST", "/auth/login", "", map[string]string{"username": "pat", "password": removalPass}), 401)
	s.mustStatus(t, "pat's session", s.Do("GET", "/v1/agent/sessions/"+sesID, "", nil, pat...), 401)
	s.mustStatus(t, "pat's token", s.Do("GET", "/v1/version", patToken, nil), 401)
	s.mustStatus(t, "removed twice", s.Do("DELETE", del, "", body(removalPass), root...), 404)
	for _, u := range items(s.Do("GET", "/v1/auth/users", "", nil, root...)) {
		if u["username"] == "pat" {
			t.Fatal("pat is still listed")
		}
	}
	// every table claimed as erased holds nothing of pat; the test reads the same databases the server writes
	checkNone := func(db string, qs ...string) {
		d := roDB(t, dir, db)
		for _, q := range qs {
			if n := countWhere(t, d, q, patID); n != 0 {
				t.Errorf("%s: %d row(s) remain: %s", db, n, q)
			}
		}
	}
	checkNone("auth.db", `SELECT COUNT(*) FROM users WHERE id=?`, `SELECT COUNT(*) FROM sessions WHERE user_id=?`, `SELECT COUNT(*) FROM tokens WHERE owner_id=?`,
		`SELECT COUNT(*) FROM local_group_members WHERE user_id=?`, `SELECT COUNT(*) FROM bindings WHERE principal=?`)
	checkNone("agent.db", `SELECT COUNT(*) FROM sessions WHERE user_id=?`, `SELECT COUNT(*) FROM approvals WHERE user_id=?`)
	checkNone("feedback.db", `SELECT COUNT(*) FROM feedback WHERE user_id=?`, `SELECT COUNT(*) FROM feedback_comments WHERE author_id=?`)
	checkNone("extkv.db", `SELECT COUNT(*) FROM ext_kv WHERE owner='u:'||?`, `SELECT COUNT(*) FROM ext_kv_alias WHERE owner=?`)
	checkNone("authz.db", `SELECT COUNT(*) FROM authz_resources WHERE owner=?`, `SELECT COUNT(*) FROM authz_grants WHERE pid=?`)
	if n := countWhere(t, roDB(t, dir, "agent.db"), `SELECT COUNT(*) FROM messages`); n != 0 {
		t.Errorf("%d agent message(s) remain", n)
	}
	// the private dashboard and the saved query are gone, the shared one belongs to the administrator who removed pat
	ek := roDB(t, dir, "extkv.db")
	for _, mark := range []string{"PRIVATE-MARK", "SAVED-QUERY-MARK"} {
		if n := countWhere(t, ek, `SELECT COUNT(*) FROM ext_kv WHERE value LIKE ?`, "%"+mark+"%"); n != 0 {
			t.Errorf("%s remains in extension storage", mark)
		}
	}
	if n := countWhere(t, ek, `SELECT COUNT(*) FROM ext_kv WHERE value LIKE '%TEAM-MARK%'`); n != 1 {
		t.Errorf("the shared dashboard has %d copies, want 1", n)
	}
	az := roDB(t, dir, "authz.db")
	if n := countWhere(t, az, `SELECT COUNT(*) FROM authz_resources WHERE owner=?`, rootID); n != 1 {
		t.Errorf("the successor owns %d resources, want 1 (the shared dashboard)", n)
	}
	if n := countWhere(t, roDB(t, dir, "feedback.db"), `SELECT COUNT(*) FROM feedback WHERE text LIKE '%FEEDBACK-MARK%'`); n != 0 {
		t.Error("the feedback text remains")
	}
	// the audit log keeps the opaque id and no name of the person, and records who removed whom
	ad := roDB(t, dir, "audit.db")
	if n := countWhere(t, ad, `SELECT COUNT(*) FROM audit_events WHERE action='access.user.delete' AND outcome='ok' AND target=?`, "user/"+patID); n != 1 {
		t.Errorf("the removal left %d audit rows, want 1", n)
	}
	if n := countWhere(t, ad, `SELECT COUNT(*) FROM audit_events WHERE action='access.user.delete' AND outcome='denied'`); n < 2 {
		t.Errorf("refused removals left %d audit rows, want 2 or more", n)
	}
	if n := countWhere(t, ad, `SELECT COUNT(*) FROM audit_events WHERE detail LIKE '%"pat"%' OR detail LIKE '%approval-mark%' OR actor='pat'`); n != 0 {
		rs, _ := ad.Query(`SELECT action, actor, detail FROM audit_events WHERE detail LIKE '%"pat"%' OR detail LIKE '%approval-mark%' OR actor='pat'`)
		for rs.Next() {
			var a, ac, d string
			_ = rs.Scan(&a, &ac, &d)
			t.Logf("row: %s %s %s", a, ac, d)
		}
		rs.Close()
		t.Errorf("%d audit row(s) carry the name of the removed person or their content", n)
	}
	if ar := s.Do("GET", "/v1/audit?limit=200&action=access.user.delete", "", nil, root...); ar.Status != 200 || strings.Contains(string(ar.Raw), removalPass) {
		t.Errorf("audit read: %d", ar.Status)
	}
}

// p22-1: the confirmation of removing a person has its own failure counter and lock. Five wrong confirmation passwords (all that someone holding
// only a stolen session can try) lock the confirmation, not the administrator's sign-in; the 403 says how many tries are left; the 429 carries
// Retry-After; attempts while locked do not extend it; five wrong sign-ins still lock sign-in as before and leave the confirmation alone.
func TestStepUpLockDoesNotLockSignIn(t *testing.T) {
	s := startRealServer(t, "NEBULA_DB="+filepath.Join(t.TempDir(), "nebula.db"))
	root := s.Setup("root", removalPass)
	s.AddUser(root, "quinn", removalPass, "editor")
	id := ""
	for _, u := range items(s.Do("GET", "/v1/auth/users", "", nil, root...)) {
		if u["username"] == "quinn" {
			id, _ = u["id"].(string)
		}
	}
	del := func(pw string) authzResp {
		return s.Do("DELETE", "/v1/auth/users/"+id+"?dryRun=true", "", map[string]any{"password": pw}, root...)
	}
	for i := 0; i < 5; i++ {
		r := del("wrong-" + strings.Repeat("x", i+1))
		left, ok := r.JSON["triesLeft"].(float64)
		if r.Status != 403 || r.Code() != "step_up_required" || !ok || int(left) != 4-i {
			t.Fatalf("wrong %d: %d %s", i, r.Status, r.Raw)
		}
	}
	r := del(removalPass)
	ra := r.Header.Get("Retry-After")
	if r.Status != 429 || r.Code() != "locked" || ra == "" {
		t.Fatalf("locked: %d %s retry-after %q", r.Status, r.Raw, ra)
	}
	if n, _ := strconv.Atoi(ra); n < 1 || n > 301 {
		t.Errorf("the step-up lock is the short one (5 minutes), Retry-After %q", ra)
	}
	for i := 0; i < 3; i++ { // attempts while locked do not extend it
		del("wrong-while-locked")
	}
	r2 := del(removalPass)
	n1, _ := strconv.Atoi(ra)
	n2, _ := strconv.Atoi(r2.Header.Get("Retry-After"))
	if r2.Status != 429 || n2 > n1 {
		t.Errorf("the lock grew while locked: %q -> %q", ra, r2.Header.Get("Retry-After"))
	}
	if again := s.SignIn("root", removalPass); len(again) == 0 { // signing in works while the confirmation is locked
		t.Fatal("no session")
	}
	// five wrong sign-ins lock sign-in as before; the confirmation of another user is its own
	for i := 0; i < 5; i++ {
		s.Do("POST", "/auth/login", "", map[string]string{"username": "quinn", "password": "nope"})
	}
	lr := s.Do("POST", "/auth/login", "", map[string]string{"username": "quinn", "password": removalPass})
	if n, err := strconv.Atoi(lr.Header.Get("Retry-After")); lr.Status != 429 || lr.Code() != "locked" || err != nil || n < 14*60 || n > 15*60+1 {
		t.Fatalf("five wrong sign-ins: %d %s retry-after %q (the sign-in lock is 15 minutes)", lr.Status, lr.Raw, lr.Header.Get("Retry-After"))
	}
}
