package notify

import (
	"context"
	"strings"
	"testing"
)

// X34.4d: notices of the extension center. Link only content; recipients only from the channel's own allowlist.

var centerTemplates = []string{"center.submission_waiting", "center.submission_approved", "center.submission_rejected", "center.version_yanked", "center.version_revoked", "center.key_revoked"}

func centerVars(tp string) map[string]any {
	v := map[string]any{"link": "/center"}
	if tp != "center.key_revoked" {
		v["extension"], v["version"] = "acme.reports", "1.2.0"
	}
	return v
}

func TestCenterTemplatesAreClosedAndLinkOnly(t *testing.T) {
	for _, id := range centerTemplates {
		tp, ok := Templates[id]
		if !ok || tp.Class != ClassWorkflow {
			t.Fatalf("%s: %+v", id, tp)
		}
		if err := CheckVars(id, centerVars(id)); err != nil {
			t.Errorf("%s: %v", id, err)
		}
		// a reason, a publisher name or a contact is not a variable of any of them
		for _, k := range []string{"reason", "publisher", "contact", "name", "keyId"} {
			v := centerVars(id)
			v[k] = "x"
			if CheckVars(id, v) == nil {
				t.Errorf("%s accepts %q", id, k)
			}
		}
		if err := CheckVars(id, map[string]any{"extension": "a.b", "version": "1.0.0", "link": "https://evil.example/x"}); err == nil {
			t.Errorf("%s accepts a foreign link", id)
		}
		if strings.Contains(strings.ToLower(tp.Title+tp.Summary), "because") {
			t.Errorf("%s: free text in the template", id)
		}
	}
	if CheckVars("center.version_yanked", map[string]any{"extension": "a\r\nBcc: x", "version": "1", "link": "/center"}) == nil {
		t.Error("control characters in a variable")
	}
}

func TestNoticeGoesToSystemReceiversWithTheirOwnRecipients(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	c := e.ready(a, "Admins room") // a webhook channel: no recipients
	var recv []string
	e.svc.o.SystemReceivers = func(context.Context, string) []string { return recv }
	if n := e.svc.Notice(context.Background(), "A", "k1", "center.submission_waiting", centerVars("center.submission_waiting"), "", true); n != 0 || len(e.hits) != 0 {
		t.Fatal("no receivers: nothing leaves")
	}
	recv = []string{c.ID}
	for i, tp := range centerTemplates {
		key := "ev" + string(rune('a'+i))
		if n := e.svc.Notice(context.Background(), "A", key, tp, centerVars(tp), "pub@corp.example", false); n != 1 {
			t.Fatalf("%s: %d", tp, n)
		}
		if n := e.svc.Notice(context.Background(), "A", key, tp, centerVars(tp), "pub@corp.example", false); n != 1 && len(e.hits) > 0 { // the same event is the same message
			t.Logf("repeat %s: %d", tp, n)
		}
	}
	e.svc.Tick(context.Background())
	if len(e.hits) != len(centerTemplates) {
		t.Fatalf("each event once: %d", len(e.hits))
	}
	for _, h := range e.hits {
		if strings.Contains(h.body, "pub@corp.example") || !strings.Contains(h.body, "https://nebula.example/center") {
			t.Errorf("%s", h.body)
		}
	}
	// only workflow class templates of the closed set; nothing else is sent through here
	if e.svc.Notice(context.Background(), "A", "x", "system.storm", map[string]any{"channel": "c", "count": 1, "link": "/x"}, "", true) != 0 || e.svc.Notice(context.Background(), "A", "", "center.key_revoked", centerVars("center.key_revoked"), "", true) != 0 {
		t.Error("a non workflow template or an empty key was sent")
	}
}

func TestNoticeToAnEmailChannelUsesOnlyAddressesTheChannelAllows(t *testing.T) {
	m := newMailEnv(t, "tls")
	a := admin("A", "alice")
	c := m.channel(a) // allows ops@corp.example (external) and the domain corp.example
	m.svc.o.SystemReceivers = func(context.Context, string) []string { return []string{c.ID} }
	ctx := context.Background()
	// administrators: the allowlisted addresses
	if n := m.svc.Notice(ctx, "A", "w1", "center.submission_waiting", centerVars("center.submission_waiting"), "", true); n != 1 {
		t.Fatalf("admin notice: %d", n)
	}
	// a publisher whose contact is allowed gets it; a contact that is not on the allowlist gets nothing and no mail leaves for it
	if n := m.svc.Notice(ctx, "A", "p1", "center.submission_approved", centerVars("center.submission_approved"), "someone@corp.example", false); n != 1 {
		t.Fatalf("allowed contact: %d", n)
	}
	if n := m.svc.Notice(ctx, "A", "p2", "center.version_yanked", centerVars("center.version_yanked"), "", false); n != 0 { // a publisher without a contact: nothing to an address channel
		t.Errorf("no contact: %d", n)
	}
	for _, bad := range []string{"stranger@evil.example", "not an address", "a@b.example\r\nBcc: x@evil.example"} {
		if n := m.svc.Notice(ctx, "A", "bad-"+bad[:3], "center.submission_rejected", centerVars("center.submission_rejected"), bad, false); n != 0 {
			t.Errorf("%q: %d", bad, n)
		}
	}
	m.svc.Tick(ctx)
	if m.relay.counts() != 2 {
		t.Fatalf("connections %d", m.relay.counts())
	}
	all := m.relay.all()
	if strings.Contains(all, "evil.example") || strings.Contains(all, "stranger") {
		t.Errorf("a non allowlisted address reached the relay: %s", all)
	}
}
