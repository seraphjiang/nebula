package notify

import (
	"strings"
	"testing"
	"time"
)

func (e *env) rec(a string, id string, r Recipients) (*Channel, error) {
	return e.svc.Update(as(admin("A", a)), id, UpdateRequest{Recipients: &r})
}

func ext(addr, by string, until time.Time) External {
	return External{Address: addr, ApprovedBy: by, Until: until.UTC().Format(time.RFC3339)}
}

// R201-03a: the approver of an outside address is the signed-in person, never what the client sent.
func TestRecipientApprovedByComesFromTheSession(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops")
	got, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "u_somebody_else", e.now.Add(30*24*time.Hour))}})
	if err != nil {
		t.Fatal(err)
	}
	if got.Recipients.External[0].ApprovedBy != "alice" {
		t.Fatalf("approvedBy = %q", got.Recipients.External[0].ApprovedBy)
	}
	// an unchanged entry keeps its approver when someone else saves the list again
	e.w.Person("A", "carol2", []string{"admin"})
	same := got.Recipients
	same.External = []External{ext("out@side.example", "forged", e.now.Add(30*24*time.Hour))}
	got2, err := e.rec("carol2", c.ID, same)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Recipients.External[0].ApprovedBy != "alice" {
		t.Fatalf("unchanged entry approvedBy = %q", got2.Recipients.External[0].ApprovedBy)
	}
	// a changed expiry is a new approval by the person who saved it
	got3, err := e.rec("carol2", c.ID, Recipients{External: []External{ext("out@side.example", "alice", e.now.Add(90*24*time.Hour))}})
	if err != nil || got3.Recipients.External[0].ApprovedBy != "carol2" {
		t.Fatalf("changed expiry: %+v %v", got3, err)
	}
}

// R201-03b: the expiry is at most a year away.
func TestRecipientExpiryIsCapped(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops")
	for name, u := range map[string]time.Time{"year 9999": time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), "two years": e.now.Add(2 * 365 * 24 * time.Hour), "past": e.now.Add(-time.Hour)} {
		if _, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "", u)}}); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "", e.now.Add(365*24*time.Hour))}}); err != nil {
		t.Fatalf("one year refused: %v", err)
	}
}

// R201-03c: users hold user ids only, and nothing is echoed back.
func TestRecipientUsersAreValidated(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops")
	long := strings.Repeat("x", 100000)
	for _, u := range []string{"evil@attacker.example", long, "", "bad id", "a/b"} {
		_, err := e.rec("alice", c.ID, Recipients{Users: []string{"carol", u}})
		if err == nil {
			t.Errorf("user %.20q accepted", u)
			continue
		}
		if !strings.Contains(err.Error(), "users") || strings.Contains(err.Error(), "attacker") || len(err.Error()) > 300 {
			t.Errorf("problem text: %.200q", err.Error())
		}
	}
	many := make([]string, 201)
	for i := range many {
		many[i] = "u" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + strings.Repeat("b", i/26)
	}
	if _, err := e.rec("alice", c.ID, Recipients{Users: many}); err == nil {
		t.Error("201 users accepted")
	}
	if _, err := e.rec("alice", c.ID, Recipients{Domains: []string{"Example.COM"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Get(as(admin("A", "alice")), c.ID)
	if got.Recipients.Domains[0] != "example.com" {
		t.Fatalf("domain stored as %q", got.Recipients.Domains[0])
	}
}

// R201-04: the expiry and the approver are in the reviewed hash, and the audit row carries a delta without addresses.
func TestRecipientExpiryChangeNeedsReviewAndAuditHasDelta(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops")
	if _, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "", e.now.Add(30*24*time.Hour))}, Users: []string{"carol"}}); err != nil {
		t.Fatal(err)
	}
	cur, _ := e.svc.Get(as(a), c.ID)
	if _, err := e.svc.Review(as(a), c.ID, cur.Hash, false); err != nil {
		t.Fatal(err)
	}
	got, err := e.rec("alice", c.ID, Recipients{External: []External{ext("out@side.example", "", e.now.Add(90*24*time.Hour))}, Users: []string{"carol"}})
	if err != nil || got.State != ChannelPendingReview || got.Hash == cur.Hash {
		t.Fatalf("expiry change: state %v hash same %v err %v", got.State, got.Hash == cur.Hash, err)
	}
	e.aud.mu.Lock()
	last := e.aud.rows[len(e.aud.rows)-1]
	e.aud.mu.Unlock()
	if last.Action != "notify.channel.update" {
		t.Fatalf("last row %s", last.Action)
	}
	d, ok := last.Detail["recipients"].(map[string]any)
	if !ok || d["externalChanged"] != 1 {
		t.Fatalf("no delta: %+v", last.Detail)
	}
	if _, err := e.rec("alice", c.ID, Recipients{Users: []string{}, Domains: []string{"corp.example"}}); err != nil {
		t.Fatal(err)
	}
	e.aud.mu.Lock()
	last = e.aud.rows[len(e.aud.rows)-1]
	e.aud.mu.Unlock()
	d = last.Detail["recipients"].(map[string]any)
	if d["usersRemoved"] != 1 || d["domainsAdded"] != 1 || d["externalRemoved"] != 1 {
		t.Fatalf("delta: %+v", d)
	}
	if strings.Contains(e.aud.all(), "side.example") || strings.Contains(e.aud.all(), "carol") {
		t.Fatal("an address is in the audit rows")
	}
}
