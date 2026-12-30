package agent

import (
	"context"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/tenant"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func sessionCount(t *testing.T, e *env, where string, args ...any) int {
	t.Helper()
	var n int
	if err := e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM sessions `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// R143-03: the owner and an administrator of the tenant delete a conversation; nobody else can, and the answer is the same 404 as for a session
// that does not exist. The messages and approvals go with it, the audit rows stay.
func TestDeleteAgentSession(t *testing.T) {
	e := newEnv(t, scriptedOK())
	sid := e.newSession("user-a")
	e.send("user-a", sid, "hello").all()
	var msgs int
	_ = e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, sid).Scan(&msgs)
	if msgs == 0 {
		t.Fatal("the conversation stored no messages")
	}
	p := "/v1/agent/sessions/" + sid
	e.want(e.do("DELETE", p, "user2-a", nil), 404, "") // another person of the tenant
	e.want(e.do("DELETE", p, "admin-b", nil), 404, "") // an administrator of another tenant
	e.want(e.do("DELETE", p, "ro-a", nil), 403, "")    // no agent scope
	e.want(e.do("DELETE", p+"?dryRun=true", "user-a", nil), 204, "")
	if sessionCount(t, e, `WHERE id=?`, sid) != 1 {
		t.Fatal("a refused or dry run delete removed the session")
	}
	e.want(e.do("DELETE", p, "user-a", nil), 204, "")
	e.want(e.do("GET", p, "user-a", nil), 404, "")
	e.want(e.do("DELETE", p, "user-a", nil), 404, "")
	_ = e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, sid).Scan(&msgs)
	if msgs != 0 {
		t.Errorf("%d message(s) remain", msgs)
	}
	if es, _ := e.svc.Audit(context.Background(), "A"); len(es) == 0 {
		t.Error("the audit rows are gone with the session")
	}
	// an administrator of the tenant deletes someone else's conversation
	sid2 := e.newSession("user-a")
	e.want(e.do("DELETE", "/v1/agent/sessions/"+sid2, "admin-a", nil), 204, "")
	if sessionCount(t, e, `WHERE id=?`, sid2) != 0 {
		t.Error("the administrator's delete did nothing")
	}
}

// R143-03: a conversation older than the retention is deleted with its messages and approvals, one with recent activity is kept, 0 keeps all.
func TestAgentSessionRetention(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	ret := 24 * time.Hour
	e := newEnv(t, scriptedOK(), func(c *Config) {
		c.Now = clk.now
		c.SessionRetention = func() time.Duration { return ret }
	})
	old := e.newSession("user-a")
	e.send("user-a", old, "an old question").all()
	active := e.newSession("user-a")
	e.send("user-a", active, "a question that will be asked again").all()
	clk.add(20 * time.Hour)
	e.send("user-a", active, "still here").all() // activity keeps a conversation
	clk.add(10 * time.Hour)                      // old is 30 h quiet, active is 10 h
	n, err := e.svc.SweepRetention(context.Background())
	if err != nil || n != 1 {
		t.Fatalf("swept %d sessions: %v", n, err)
	}
	if sessionCount(t, e, `WHERE id=?`, old) != 0 || sessionCount(t, e, `WHERE id=?`, active) != 1 {
		t.Error("the sweep removed the wrong conversation")
	}
	var left int
	_ = e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, old).Scan(&left)
	if left != 0 {
		t.Errorf("%d message(s) of the swept conversation remain", left)
	}
	if es, _ := e.svc.Audit(context.Background(), "A"); len(es) == 0 {
		t.Error("the audit rows were swept")
	}
	ret = 0 // 0 keeps everything
	clk.add(1000 * time.Hour)
	if n, _ := e.svc.SweepRetention(context.Background()); n != 0 || sessionCount(t, e, ``) != 1 {
		t.Errorf("retention 0 removed %d", n)
	}
	ret = time.Hour
	if n, _ := e.svc.SweepRetention(context.Background()); n != 1 || sessionCount(t, e, ``) != 0 {
		t.Errorf("an hour of retention left %d sessions", sessionCount(t, e, ``))
	}
}

// R143-02: removing a person deletes their conversations and nothing of anyone else's.
func TestAgentEraseUser(t *testing.T) {
	e := newEnv(t, scriptedOK())
	mine := e.newSession("user-a")
	e.send("user-a", mine, "mine").all()
	theirs := e.newSession("user2-a")
	e.send("user2-a", theirs, "theirs").all()
	if err := e.svc.EraseUser(tenant.WithPrincipal(context.Background(), tenant.Principal{TenantID: "A", UserID: "adm"}), "A", "u1"); err != nil {
		t.Fatal(err)
	}
	if sessionCount(t, e, `WHERE id=?`, mine) != 0 || sessionCount(t, e, `WHERE id=?`, theirs) != 1 {
		t.Error("erasure removed the wrong sessions")
	}
	var n int
	_ = e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, mine).Scan(&n)
	if n != 0 {
		t.Errorf("%d message(s) remain", n)
	}
	_ = e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE session_id=?`, theirs).Scan(&n)
	if n == 0 {
		t.Error("the other person's messages were erased")
	}
}

func scriptedOK() *Scripted {
	st := make([]Step, 12)
	for i := range st {
		st[i] = Step{Text: "ok", Usage: u(1, 1)}
	}
	return &Scripted{Steps: st}
}
