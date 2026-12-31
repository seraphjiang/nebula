package auth

import (
	"context"
	"testing"
	"time"
)

// p70a: the person panel shows "locked until" from signInLockedUntil: present only in the administrator's list and update answers, only for a
// person that administrator may manage, only while the lock has not expired, and never from another workspace's lock row.

func lockedOf(e *env, admin session, name string) (string, bool) {
	e.t.Helper()
	r := e.do("GET", "/v1/auth/users", nil, admin.opts()...)
	if r.Status != 200 {
		e.t.Fatalf("list: %d %s", r.Status, r.Raw)
	}
	for _, it := range r.JSON["items"].([]any) {
		m := it.(map[string]any)
		if m["username"] == name {
			v, ok := m["signInLockedUntil"].(string)
			return v, ok
		}
	}
	e.t.Fatalf("%s is not in the list", name)
	return "", false
}

func TestSignInLockedUntilIsShownOnlyWhereItIsTrueAndAllowed(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	admin := e.adminSession()
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "runner", Scopes: []string{"read", "run"}, Datasources: []string{}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.CreateUser(context.Background(), "acme", "rn", "a-long-password-rn", []string{"runner"}); err != nil {
		t.Fatal(err)
	}
	e.mkUser(admin, "vic", "viewer")
	e.mkUser(admin, "wes", "viewer")
	if _, ok := lockedOf(e, admin, "vic"); ok {
		t.Fatal("a person who is not locked has the field")
	}
	lockOut(e, "vic")
	lockOut(e, "rn")
	until, ok := lockedOf(e, admin, "vic")
	if !ok {
		t.Fatal("a locked person has no signInLockedUntil")
	}
	at, err := time.Parse(time.RFC3339, until)
	if err != nil || !at.After(e.clk.Now()) || at.After(e.clk.Now().Add(16*time.Minute)) {
		t.Fatalf("until %q (%v)", until, err)
	}
	if _, ok := lockedOf(e, admin, "wes"); ok {
		t.Fatal("somebody else's lock shown on wes")
	}
	// the administrator does not hold what the runner holds: the lock of that person is not shown (the unlock route would refuse too)
	if _, ok := lockedOf(e, admin, "rn"); ok {
		t.Fatal("a lock of a person the administrator may not manage is shown")
	}
	// the update answer carries it too
	if r := e.do("PATCH", "/v1/auth/users/"+e.userID("vic"), map[string]any{"roles": []string{"viewer"}}, admin.opts()...); r.Status != 200 || r.JSON["signInLockedUntil"] != until {
		t.Fatalf("update answer: %d %s", r.Status, r.Raw)
	}
	// another workspace's lock row for the same name is not read
	if _, err := e.s.db.Exec(`INSERT INTO login_failures (tenant_id, username, failures, locked_until, last_failure) VALUES ('other', 'wes', 5, ?, ?)`, e.clk.Now().Add(time.Hour).Unix(), e.clk.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	if _, ok := lockedOf(e, admin, "wes"); ok {
		t.Fatal("another workspace's lock is shown")
	}
	// a person who is not an administrator gets no list at all
	vs, r := e.login("wes", "a-long-password-wes")
	if r.Status != 200 {
		t.Fatalf("login wes: %d", r.Status)
	}
	if x := e.do("GET", "/v1/auth/users", nil, vs.opts()...); x.Status != 403 {
		t.Fatalf("a viewer lists people: %d %s", x.Status, x.Raw)
	}
	// the lock ends: the field is gone
	e.clk.Add(16 * time.Minute)
	if _, ok := lockedOf(e, admin, "vic"); ok {
		t.Fatal("an expired lock is shown")
	}
}

func TestSignInLockedUntilGoesWhenTheLockIsCleared(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	admin := e.adminSession()
	e.mkUser(admin, "vic", "viewer")
	lockOut(e, "vic")
	if _, ok := lockedOf(e, admin, "vic"); !ok {
		t.Fatal("not shown")
	}
	if r := e.do("POST", "/v1/auth/users/"+e.userID("vic")+"/unlock", map[string]any{"password": adminPW}, admin.opts()...); r.Status != 200 {
		t.Fatalf("unlock: %d %s", r.Status, r.Raw)
	}
	if _, ok := lockedOf(e, admin, "vic"); ok {
		t.Fatal("still shown after the unlock")
	}
}
