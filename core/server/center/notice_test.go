package center

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/notify"
	"nebula.dev/nebula/core/server/sign"
)

// X34.4d: the center tells people through the notification core, link only, after the change is committed and audited.

type recNotifier struct {
	mu    sync.Mutex
	got   []Notice
	panic bool
}

func (r *recNotifier) Notice(_ context.Context, tn string, n Notice) {
	r.mu.Lock()
	r.got = append(r.got, n)
	r.mu.Unlock()
	if r.panic {
		panic("notifier down")
	}
}

func (r *recNotifier) last() Notice { r.mu.Lock(); defer r.mu.Unlock(); return r.got[len(r.got)-1] }
func (r *recNotifier) templates() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, n := range r.got {
		out = append(out, n.Template)
	}
	return out
}

func noticeEnv(t *testing.T) (*env, *recNotifier) {
	t.Helper()
	sk, _, _ := sign.GenerateKey()
	rn := &recNotifier{}
	e := newEnv(t)
	e.s.Close()
	s, err := Open(Options{Dir: t.TempDir(), Audit: e.au, IndexKey: &sk, Now: func() time.Time { return e.now }, Limits: Limits{OpenSubmissions: 10}, Notifier: rn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	e.s, e.idx = s, sk
	return e, rn
}

func TestCenterEventsAreAnnouncedLinkOnly(t *testing.T) {
	e, rn := noticeEnv(t)
	ak := e.verified("alice", "acme")
	s, err := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	if err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.submission_waiting" || !n.Admins || n.Vars["extension"] != "acme.x" || n.Vars["version"] != "1.0.0" || n.Vars["link"] != "/center" {
		t.Fatalf("waiting: %+v", n)
	}
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.submission_approved" || n.Admins || n.Contact != "acme@example.org" {
		t.Fatalf("approved: %+v", n)
	}
	if _, err := e.s.Publish(person("rev", true), s.ID); err != nil {
		t.Fatal(err)
	}
	s2, _ := e.submit("alice", "acme", "acme.x", "1.1.0", ak)
	if _, err := e.s.Reject(person("rev", true), s2.ID, DecisionRequest{Reason: "SECRET-REASON asks too much"}); err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.submission_rejected" || n.Vars["version"] != "1.1.0" {
		t.Fatalf("rejected: %+v", n)
	}
	if _, err := e.s.Yank(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "SECRET-REASON broken"}); err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.version_yanked" || n.Vars["extension"] != "acme.x" || n.Contact != "acme@example.org" {
		t.Fatalf("yanked: %+v", n)
	}
	if _, err := e.s.Revoke(person("rev", true), "acme.x", "1.0.0", ReasonRequest{Reason: "SECRET-REASON stolen"}); err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.version_revoked" {
		t.Fatalf("revoked: %+v", n)
	}
	k2, _, _ := sign.GenerateKey()
	if _, err := e.s.AddKey(person("alice", false), KeyRequest{PublicKey: k2.Public().File()}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.RevokeKey(person("alice", false), ak.Public().ID.String(), ReasonRequest{Reason: "SECRET-REASON laptop"}); err != nil {
		t.Fatal(err)
	}
	if n := rn.last(); n.Template != "center.key_revoked" || n.Vars["extension"] != nil {
		t.Fatalf("key revoked: %+v", n)
	}
	// every notice is valid for its template (so the core would queue it), and no reason, name or key id is in any of them
	rn.mu.Lock()
	defer rn.mu.Unlock()
	for _, n := range rn.got {
		if err := notify.CheckVars(n.Template, n.Vars); err != nil {
			t.Errorf("%s: %v", n.Template, err)
		}
		b, _ := json.Marshal(n.Vars)
		if strings.Contains(string(b), "SECRET-REASON") || strings.Contains(string(b), ak.Public().ID.String()) || strings.Contains(string(b), "ACME") {
			t.Errorf("%s carries more than a link: %s", n.Template, b)
		}
	}
}

func TestNoNoticeWhenTheChangeIsRefusedAndANotifierCannotBreakTheCenter(t *testing.T) {
	e, rn := noticeEnv(t)
	ak := e.verified("alice", "acme")
	s, _ := e.submit("alice", "acme", "acme.x", "1.0.0", ak)
	before := len(rn.templates())
	if _, err := e.s.Approve(person("alice", true), s.ID); err == nil { // self review is refused
		t.Fatal("self review")
	}
	if _, err := e.s.Reject(person("rev", true), s.ID, DecisionRequest{Reason: "x"}); err == nil {
		t.Fatal("short reason")
	}
	if _, err := e.s.Yank(person("alice", false), "acme.x", "9.9.9", ReasonRequest{Reason: "nothing there"}); err == nil {
		t.Fatal("unknown version")
	}
	if len(rn.templates()) != before {
		t.Fatalf("notices for refused changes: %v", rn.templates())
	}
	rn.panic = true
	if _, err := e.s.Approve(person("rev", true), s.ID); err != nil {
		t.Fatalf("a failing notifier undid the approval: %v", err)
	}
	if got, _ := e.s.GetSubmission(person("rev", true), s.ID); got.State != "approved" {
		t.Fatalf("%+v", got)
	}
}

func TestAuditFailureMeansNoNotice(t *testing.T) {
	e, rn := noticeEnv(t)
	ak := e.verified("alice", "acme")
	publishOne(t, e, "alice", "acme", "acme.x", "1.0.0", ak)
	before := len(rn.templates())
	e.au.fail = true
	if _, err := e.s.Yank(person("alice", false), "acme.x", "1.0.0", ReasonRequest{Reason: "broken build"}); err == nil {
		t.Fatal("yanked without the audit log")
	}
	e.au.fail = false
	if len(rn.templates()) != before {
		t.Fatalf("a notice for a change that was refused: %v", rn.templates())
	}
}
