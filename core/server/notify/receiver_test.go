package notify

import (
	"context"
	"testing"
)

// X34.2d-2: a receiver of the routing policy resolves to a channel and recipients for core senders; a person's Send still names a channel it may use.
func TestReceiversResolveForCoreSendersOnly(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	e.svc.o.Receivers = func(_ context.Context, tn, id string) (string, []string, bool) {
		switch {
		case tn != "A":
			return "", nil, false
		case id == "oncall":
			return c.ID, nil, true
		case id == "banner":
			return "", nil, true
		}
		return "", nil, false
	}
	vars := map[string]any{"rule": "Checkout latency", "state": "firing", "count": 3, "link": "/alerting/groups/g1"}
	core := func(tn string, tg Target, key string) *SendResult {
		r, err := e.svc.SendCore(context.Background(), tn, "_alerting", SendRequest{Template: "alert.group", Vars: vars, Target: tg, IdempotencyKey: key, Purpose: "alert.group"})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := core("A", Target{Receiver: "oncall"}, "k1"); r.Status != "queued" {
		t.Fatalf("receiver with a channel: %+v", r)
	}
	if r := core("A", Target{Receiver: "banner"}, "k2"); r.Status != "banner" || r.ID != "" {
		t.Fatalf("banner only receiver must send nothing: %+v", r)
	}
	for name, tg := range map[string]Target{
		"unknown receiver":     {Receiver: "nobody"},
		"receiver and channel": {Receiver: "oncall", Channel: c.ID},
	} {
		if r := core("A", tg, "k3"); r.Status != "refused" || r.Reason != RefPolicy {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := core("B", Target{Receiver: "oncall"}, "k4"); r.Status != "refused" {
		t.Fatalf("another tenant's receiver: %+v", r)
	}
	// a sender with notify:send cannot pick a policy receiver (where alerts go is administration)
	r, err := e.svc.Send(as(sender("A", "bot")), SendRequest{Template: "alert.group", Vars: vars, Target: Target{Receiver: "oncall"}, IdempotencyKey: "k5", Purpose: "alert.group"})
	if err != nil || r.Status != "refused" || r.Reason != RefPolicy {
		t.Fatalf("a token chose a receiver: %+v %v", r, err)
	}
	// only one message was queued
	if n, _ := e.svc.db.countSince(context.Background(), "A", "", e.clock().Add(-1<<40), ""); n != 1 {
		t.Fatalf("queued %d", n)
	}
}

// System notices muted by an administrator (alerting.system.silence) do not leave, and say so in the audit log.
func TestSystemSignalIsMutedBySystemSilence(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	e.svc.o.SystemReceivers = func(context.Context, string) []string { return []string{c.ID} }
	muted := true
	e.svc.o.SystemSilenced = func(context.Context, string) bool { return muted }
	vars := map[string]any{"lagSeconds": 120, "link": "/scheduler"}
	if n := e.svc.Signal(context.Background(), "A", "lag", "system.scheduler_lag", vars, ""); n != 0 {
		t.Fatalf("muted signal sent %d", n)
	}
	muted = false
	if n := e.svc.Signal(context.Background(), "A", "lag", "system.scheduler_lag", vars, ""); n != 1 {
		t.Fatalf("signal after the silence: %d", n)
	}
}

func TestCheckRecipientsFollowsTheChannelAllowlist(t *testing.T) {
	e := newEnv(t, "open")
	c := e.ready(admin("A", "alice"), "Ops webhook")
	ctx := context.Background()
	if err := e.svc.CheckRecipients(ctx, "A", c.ID, nil); err != nil {
		t.Fatalf("fixed destination: %v", err)
	}
	if err := e.svc.CheckRecipients(ctx, "A", c.ID, []string{"a@b.example"}); err == nil {
		t.Fatal("a channel with a fixed destination accepted recipients")
	}
	if err := e.svc.CheckRecipients(ctx, "B", c.ID, nil); err == nil {
		t.Fatal("a channel of another tenant")
	}
	e.typ.Recipients = "address"
	rec := Recipients{Users: []string{"carol"}}
	if _, err := e.svc.Update(as(admin("A", "alice")), c.ID, UpdateRequest{Recipients: &rec}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CheckRecipients(ctx, "A", c.ID, []string{"carol"}); err != nil {
		t.Fatalf("allowed: %v", err)
	}
	if err := e.svc.CheckRecipients(ctx, "A", c.ID, []string{"mallory"}); err == nil {
		t.Fatal("off the allowlist")
	}
	if err := e.svc.CheckRecipients(ctx, "A", c.ID, nil); err == nil {
		t.Fatal("no recipients on an addressed channel")
	}
}
