package notify

import (
	"context"
	"strings"
	"testing"
	"time"
)

// R149-01: removing a person takes their id and their known addresses out of the channel allowlists of their tenant, keeps an approved channel
// approved, tells the administrators about a channel left with nobody, and drops queued messages and rate records that hold the address.
func TestErasingAPersonLeavesEveryAllowlist(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	until := e.clock().Add(48 * time.Hour).Format(time.RFC3339)
	set := func(c *Channel, r Recipients) *Channel {
		t.Helper()
		if _, err := e.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &r}); err != nil {
			t.Fatal(err)
		}
		cur, _ := e.svc.Get(as(a), c.ID)
		if cur.State == ChannelPendingReview {
			if _, err := e.svc.Review(as(a), c.ID, cur.Hash, false); err != nil {
				t.Fatal(err)
			}
		}
		cur, _ = e.svc.Get(as(a), c.ID)
		return cur
	}
	room := e.ready(a, "Admins room")
	e.svc.o.SystemReceivers = func(context.Context, string) []string { return []string{room.ID} }
	shared := set(e.mk(a, "Shared"), Recipients{Users: []string{"carol", "dave"}, Domains: []string{"corp.example"},
		External: []External{{Address: "Carol@Home.example", Until: until}, {Address: "ops@corp.example", Until: until}}})
	solo := set(e.mk(a, "Solo"), Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{{Address: "carol@home.example", Until: until}}})
	other := set(e.mk(a, "Untouched"), Recipients{Users: []string{"dave"}, Domains: []string{}, External: []External{}})
	e.advance(time.Second)
	// the same id in another tenant is another person
	e.w.Person("B", "bob", nil)
	otherT, err := e.svc.Create(as(admin("B", "bob")), CreateRequest{Name: "Theirs", Type: "test.hook", Host: "example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Update(as(admin("B", "bob")), otherT.ID, UpdateRequest{Recipients: &Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{}}}); err != nil {
		t.Fatal(err)
	}
	// what the queue holds about the address
	e.svc.db.recordRecipients(context.Background(), "A", []string{"carol@home.example", "dave"}, e.clock())
	for _, x := range []struct{ id, st, body string }{{"q", "queued", `{"to":"carol@home.example"}`}, {"s", "sent", `{"to":"CAROL@home.example"}`}, {"k", "queued", `{"to":"dave@corp.example"}`}} {
		if _, err := e.svc.db.ExecContext(context.Background(), `INSERT INTO nt_delivery (tenant,id,channel,template,class,purpose,sender,state,effect_key,body_hash,body_len,payload,created_at,next_at) VALUES ('A',?,?,'test','test','p','_x',?,?,'h',1,?,1,9999999999999)`,
			"nd_"+x.id, shared.ID, x.st, "ek"+x.id, []byte(x.body)); err != nil {
			t.Fatal(err)
		}
	}

	if err := e.svc.EraseUser(context.Background(), "A", "carol", []string{"carol@home.example"}); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Get(as(a), shared.ID)
	if strings.Join(got.Recipients.Users, ",") != "dave" || len(got.Recipients.External) != 1 || got.Recipients.External[0].Address != "ops@corp.example" || len(got.Recipients.Domains) != 1 {
		t.Fatalf("shared: %+v", got.Recipients)
	}
	if got.State != ChannelActive || got.Hash != got.ApprovedHash || got.Version <= shared.Version {
		t.Errorf("an approved channel stays approved: state %s hash==approved %v version %d", got.State, got.Hash == got.ApprovedHash, got.Version)
	}
	if g, _ := e.svc.Get(as(a), other.ID); g.Version != other.Version {
		t.Error("a channel without the person was rewritten")
	}
	if g, err := e.svc.Get(as(admin("B", "bob")), otherT.ID); err != nil || len(g.Recipients.Users) != 1 {
		t.Errorf("another tenant's channel: %v %+v", err, g)
	}
	// the emptied channel: an audit row and one notice to the administrators' room
	if g, _ := e.svc.Get(as(a), solo.ID); len(g.Recipients.Users)+len(g.Recipients.External) != 0 {
		t.Fatalf("solo: %+v", g.Recipients)
	}
	if e.aud.count("notify.channel.no_recipients") != 1 || e.aud.count("notify.channel.recipient_erased") != 2 {
		t.Errorf("audit: %s", e.aud.all())
	}
	if strings.Contains(strings.ToLower(e.aud.all()), "home.example") {
		t.Error("an address in the audit log")
	}
	e.svc.Tick(context.Background())
	var notice bool
	for _, h := range e.hits {
		notice = notice || strings.Contains(h.body, "Solo")
	}
	if !notice {
		t.Errorf("no notice for the emptied channel: %v", e.hits)
	}
	// a second removal of someone who is on no list is silent
	before := e.aud.count("notify.channel.recipient_erased")
	if err := e.svc.EraseUser(context.Background(), "A", "nobody", nil); err != nil || e.aud.count("notify.channel.recipient_erased") != before {
		t.Error("a person on no list wrote rows")
	}
	// the queue
	var q, s, k, rec int
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE id='nd_q' AND state='suppressed' AND payload IS NULL`).Scan(&q)
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE id='nd_s' AND state='sent' AND payload IS NULL`).Scan(&s)
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_delivery WHERE id='nd_k' AND state='queued' AND payload IS NOT NULL`).Scan(&k)
	_ = e.svc.db.QueryRow(`SELECT COUNT(*) FROM nt_recipient WHERE addr='carol@home.example'`).Scan(&rec)
	if q != 1 || s != 1 || k != 1 || rec != 0 {
		t.Errorf("queue: suppressed %d, body dropped %d, other kept %d, rate rows left %d", q, s, k, rec)
	}
}
