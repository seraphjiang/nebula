package notify

import (
	"context"
	"testing"
	"time"
)

func (e *env) state(a, id string) ChannelState {
	e.t.Helper()
	c, err := e.svc.Get(as(admin("A", a)), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return c.State
}

// R88-01: an edit sends every sending channel to review, also a failing one; a disabled channel that was edited does not skip the review when it is enabled.
func TestEditWhileFailingOrDisabledStillNeedsReview(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	bot := sender("A", "bot")
	// failing: the health state is not a way around the review
	if ok, _ := e.svc.db.setState(context.Background(), "A", c.ID, ChannelActive, ChannelFailing); !ok {
		t.Fatal("could not set failing")
	}
	got, err := e.svc.Update(as(a), c.ID, UpdateRequest{Recipients: &Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{}}})
	if err != nil || got.State != ChannelPendingReview {
		t.Fatalf("edit while failing: %+v %v", got, err)
	}
	if r, _ := e.send(bot, c.ID, "k1", nil); r.Status != "refused" {
		t.Fatalf("a channel in review must not take messages: %+v", r)
	}
	// disabled: edit, enable, and the channel waits for review
	c2 := e.ready(a, "Second webhook")
	if _, err := e.svc.SetState(as(a), c2.ID, "disable", false); err != nil {
		t.Fatal(err)
	}
	if got, err := e.svc.Update(as(a), c2.ID, UpdateRequest{Recipients: &Recipients{Users: []string{"carol"}, Domains: []string{}, External: []External{}}}); err != nil || got.State != ChannelDisabled {
		t.Fatalf("edit while disabled: %+v %v", got, err)
	}
	en, err := e.svc.SetState(as(a), c2.ID, "enable", false)
	if err != nil || en.State != ChannelPendingReview {
		t.Fatalf("enable after an edit must end in review: %+v %v", en, err)
	}
	// a plain disable and enable without an edit still works
	c3 := e.ready(a, "Third webhook")
	_, _ = e.svc.SetState(as(a), c3.ID, "disable", false)
	if en, err := e.svc.SetState(as(a), c3.ID, "enable", false); err != nil || en.State != ChannelActive {
		t.Fatalf("enable without an edit: %+v %v", en, err)
	}
	// review approves the new hash and the channel sends again
	cur, _ := e.svc.Get(as(a), c2.ID)
	if r, err := e.svc.Review(as(a), c2.ID, cur.Hash, false); err != nil || r.State != ChannelActive || r.ApprovedHash != cur.Hash {
		t.Fatalf("review: %+v %v", r, err)
	}
}

// R88-03: the hash covers the adapter of the channel type; an update of the extension that changes the body map stops the channel until it is reviewed.
func TestAdapterChangeSendsTheChannelToReview(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	bot := sender("A", "bot")
	r, _ := e.send(bot, c.ID, "queued-before", nil)
	if r.Status != "queued" {
		t.Fatalf("%+v", r)
	}
	e.typ.BodyMap = map[string]string{"text": "{{summary}}", "title": "{{title}}", "link": "{{link}}", "state": "{{state}}", "extra": "{{severity}}"} // the extension was updated
	if r2, _ := e.send(bot, c.ID, "after-update", nil); r2.Status != "refused" {
		t.Fatalf("an adapter change must stop sending: %+v", r2)
	}
	if st := e.state("alice", c.ID); st != ChannelPendingReview {
		t.Fatalf("state %s", st)
	}
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(bot), r.ID); x.Status != "suppressed" {
		t.Fatalf("what was queued before the change is not sent: %+v", x)
	}
	if e.hitCount() != 0 {
		t.Fatalf("a request left: %d", e.hitCount())
	}
	cur, _ := e.svc.Get(as(a), c.ID)
	if _, err := e.svc.Review(as(a), c.ID, cur.Hash, false); err != nil {
		t.Fatal(err)
	}
	if r3, _ := e.send(bot, c.ID, "after-review", nil); r3.Status != "queued" {
		t.Fatalf("after review: %+v", r3)
	}
	// the other fields of the adapter are covered too
	base := hashOf(e.typ, cur)
	for name, mut := range map[string]func(*ChannelType){
		"inject": func(ct *ChannelType) { ct.Inject = "header" }, "content type": func(ct *ChannelType) { ct.ContentType = "text/plain" },
		"hosts": func(ct *ChannelType) { ct.Hosts = []string{"evil.example"} }, "method": func(ct *ChannelType) { ct.Method = "PUT" },
		"slot": func(ct *ChannelType) { ct.CredSlot = "other" },
	} {
		ct := e.typ
		mut(&ct)
		if hashOf(ct, cur) == base {
			t.Errorf("the %s of the adapter is not in the hash", name)
		}
	}
}

// R88-02: the effect key belongs to the sender; a second sender with the same key gets its own message.
func TestSendersDoNotShareAnEffectKey(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	e.grantUse(c, "bot")
	e.grantUse(c, "carl")
	r1, _ := e.send(sender("A", "bot"), c.ID, "same", nil)
	r2, _ := e.send(sender("A", "carl"), c.ID, "same", nil)
	r1b, _ := e.send(sender("A", "bot"), c.ID, "same", nil)
	if r1.ID == "" || r2.ID == "" || r1.ID == r2.ID {
		t.Fatalf("two senders, one key: %+v %+v", r1, r2)
	}
	if r1b.ID != r1.ID {
		t.Fatalf("the same sender and key is the same message: %+v %+v", r1, r1b)
	}
	e.advance(time.Second)
	e.svc.Tick(context.Background())
	if e.hitCount() != 2 {
		t.Fatalf("both messages are delivered: %d", e.hitCount())
	}
}

func (e *env) hitCount() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.hits) }
