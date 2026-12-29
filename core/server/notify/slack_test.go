package notify

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// X34.4c: the Slack incoming webhook channel type that ships in extensions/notify-slack, run through the security properties of NOTIFICATIONS 8
// as declared. The host is fixed by the type (hooks.slack.com); delivery tests use the same type with the host replaced by the test host.

func slackType(t *testing.T) ChannelType {
	t.Helper()
	raw, err := os.ReadFile("testdata/slack-type.json")
	if err != nil {
		t.Fatal(err)
	}
	var ct ChannelType
	if err := json.Unmarshal(raw, &ct); err != nil {
		t.Fatal(err)
	}
	return ct
}

func TestShippedSlackIsFixedToItsHostAndNeedsTheThirdPartySwitch(t *testing.T) {
	ct := slackType(t)
	if len(ct.Hosts) != 1 || ct.Hosts[0] != "hooks.slack.com" || ct.Inject != "url" || ct.Recipients != "none" || ct.Format != "markdown-lite" {
		t.Fatalf("%+v", ct)
	}
	e := newEnv(t, "open")
	ct.ID = "test.hook"
	e.typ = ct
	e.svc.o.Dialer = NewDialer(DialerOptions{Resolve: fixed("93.184.216.34")})
	a := admin("A", "alice")
	// the instance cannot point it elsewhere
	for _, h := range []string{"example.com", "hooks.slack.com.evil.example", "evil.example"} {
		if _, err := e.svc.Create(as(a), CreateRequest{Name: "Slack", Type: "test.hook", Host: h}); err == nil {
			t.Errorf("host %q accepted", h)
		}
	}
	// third party: off by default, and the operator allowlist applies
	e.third = false
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Slack", Type: "test.hook"}); code(err) != "third_party_off" {
		t.Fatalf("third party off: %v", err)
	}
	e.third = true
	e.allow = []string{"hooks.example.org"}
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Slack", Type: "test.hook"}); code(err) != "host_not_allowed" {
		t.Fatalf("allowlist: %v", err)
	}
	e.allow = []string{"hooks.slack.com"}
	c, err := e.svc.Create(as(a), CreateRequest{Name: "Slack", Type: "test.hook"})
	if err != nil || c.EgressHost != "hooks.slack.com" || !c.External {
		t.Fatalf("%+v %v", c, err)
	}
	// the webhook secret must be an https URL on hooks.slack.com
	for _, bad := range []string{"https://evil.example/services/T/B/X", "http://hooks.slack.com/services/T/B/X", "https://u:p@hooks.slack.com/services/T/B/X", "https://hooks.slack.com:8443/services/T/B/X"} {
		if _, err := e.svc.SetSecret(as(a), c.ID, "target", bad, false); err == nil {
			t.Errorf("secret %q accepted", bad)
		}
	}
	if _, err := e.svc.SetSecret(as(a), c.ID, "target", "https://hooks.slack.com/services/T000/B000/XXXX", false); err != nil {
		t.Fatal(err)
	}
}

func TestShippedSlackDeliveryCanaryRedirectAndBodyAsData(t *testing.T) {
	const canary = "SLACKCANARY-9a8b7c-do-not-print"
	e := newEnv(t, "open")
	ct := slackType(t)
	ct.ID, ct.Hosts = "test.hook", nil // the test server answers for example.com
	e.typ = ct
	a := admin("A", "alice")
	c := e.mk(a, "Slack")
	if _, err := e.svc.SetSecret(as(a), c.ID, "target", "https://example.com/services/T0/B0/"+canary, false); err != nil {
		t.Fatal(err)
	}
	e.grantUse(c, "bot")
	r, err := e.send(sender("A", "bot"), c.ID, "k1", map[string]any{"rule": "*bold* <!channel> @here [x](javascript:alert(1))", "state": "firing", "count": 1, "link": "/alerting"})
	if err != nil || r.Status != "queued" {
		t.Fatalf("%+v %v", r, err)
	}
	e.svc.Tick(context.Background())
	if len(e.hits) != 1 || !strings.Contains(e.hits[0].path, canary) || strings.Contains(e.hits[0].body, canary) || e.hits[0].auth != "" {
		t.Fatalf("%+v", e.hits)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(e.hits[0].body), &body); err != nil || len(body) != 1 {
		t.Fatalf("%v %s", err, e.hits[0].body)
	}
	txt := body["text"]
	for _, live := range []string{"<!channel>", "@here", "](javascript:", " <!"} {
		if strings.Contains(txt, live) {
			t.Errorf("a live Slack construct reaches the channel: %q in %q", live, txt)
		}
	}
	if !strings.Contains(txt, "https://nebula.example/alerting") {
		t.Errorf("no link: %q", txt)
	}
	x, _ := e.svc.Delivery(as(sender("A", "bot")), r.ID)
	b, _ := json.Marshal(x)
	ch, _ := e.svc.Get(as(a), c.ID)
	cb, _ := json.Marshal(ch)
	if strings.Contains(string(b)+string(cb)+e.aud.all(), canary) {
		t.Error("the webhook secret appears in a record, channel or audit")
	}
	// a redirect is a permanent failure and is not followed; a message naming a recipient is refused
	e.status = 302
	r2, _ := e.send(sender("A", "bot"), c.ID, "k2", nil)
	e.svc.Tick(context.Background())
	if x, _ := e.svc.Delivery(as(sender("A", "bot")), r2.ID); x.Status != "failed" || x.Reason != ResultRedir || len(e.hits) != 2 {
		t.Fatalf("%+v hits %d", x, len(e.hits))
	}
	if res, _ := e.svc.Send(as(sender("A", "bot")), SendRequest{Template: "alert.group", Vars: map[string]any{"rule": "x", "state": "firing", "count": 1, "link": "/alerting"},
		Target: Target{Channel: c.ID, Recipients: []string{"someone"}}, IdempotencyKey: "k3", Purpose: "alert.group"}); res.Status != "refused" {
		t.Errorf("recipient on a chat channel: %+v", res)
	}
}
