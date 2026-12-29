package notify

import (
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"
)

// X34.4a: the webhook channel type that ships with the product (extensions/notify-webhook/nebula.json) is run through the security properties
// of NOTIFICATIONS 8 as it is declared there, not as a test double. The manifest is read from the extension directory; the conversion is the
// one of cmd/nebula/wire_notify.go (toChannelType), checked against testdata/webhook-type.json from both sides so they cannot drift.

const shippedManifest = "../../../extensions/notify-webhook/nebula.json"

func shippedType(t *testing.T) ChannelType {
	t.Helper()
	b, err := os.ReadFile(shippedManifest)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID          string   `json:"id"`
		Permissions []string `json:"permissions"`
		Web         any      `json:"web"`
		Server      any      `json:"server"`
		Contributes struct {
			Notifications []struct {
				ID      string `json:"id"`
				Title   string `json:"title"`
				Adapter struct {
					Kind, Protocol string
					Request        struct {
						Method, ContentType string
						BodyMap             map[string]string
					}
					Credential struct{ Slot, Inject string }
				}
				Egress struct{ Hosts []string }
				Format string
				Limits struct {
					MaxBodyBytes, MaxPerMinute, TimeoutMs int
				}
				Recipients struct{ Kind string }
			} `json:"notifications"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	// a channel type extension carries data only: no web code, no server code, one permission
	if m.Web != nil || m.Server != nil || len(m.Permissions) != 1 || m.Permissions[0] != "notify:provide" || len(m.Contributes.Notifications) != 1 {
		t.Fatalf("the webhook extension must be declarative only: %+v", m)
	}
	n := m.Contributes.Notifications[0]
	if n.ID != m.ID || n.Adapter.Kind != "declarative" {
		t.Fatalf("%+v", n)
	}
	return ChannelType{ID: n.ID, Title: n.Title, Extension: m.ID, Protocol: n.Adapter.Protocol, Method: n.Adapter.Request.Method, ContentType: n.Adapter.Request.ContentType,
		BodyMap: n.Adapter.Request.BodyMap, CredSlot: n.Adapter.Credential.Slot, Inject: n.Adapter.Credential.Inject, Hosts: n.Egress.Hosts, Format: n.Format,
		MaxBody: n.Limits.MaxBodyBytes, PerMinute: n.Limits.MaxPerMinute, TimeoutMs: n.Limits.TimeoutMs, Recipients: n.Recipients.Kind}
}

// useShipped makes the environment's channel type the shipped one (the harness looks it up by the id "test.hook").
func useShipped(t *testing.T, e *env) ChannelType {
	ct := shippedType(t)
	real := ct.ID
	ct.ID = "test.hook"
	e.typ = ct
	ct.ID = real
	return ct
}

func TestShippedWebhookTypeIsTheGolden(t *testing.T) {
	ct := shippedType(t)
	got, _ := json.MarshalIndent(ct, "", "  ")
	want, err := os.ReadFile("testdata/webhook-type.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(string(want)) {
		t.Fatalf("the shipped webhook type changed; review it and update testdata/webhook-type.json:\n%s", got)
	}
	if len(ct.Hosts) != 0 || ct.Inject != "url" || ct.Recipients != "none" || ct.Protocol != "http-post" || ct.Method != "POST" {
		t.Fatalf("%+v", ct)
	}
	var slots []string
	for _, v := range ct.BodyMap {
		for _, s := range slotRe.FindAllString(v, -1) {
			slots = append(slots, s)
		}
		if rest := slotRe.ReplaceAllString(v, ""); strings.Contains(rest, "{{") {
			t.Errorf("a body slot outside the closed set: %s", v)
		}
	}
	sort.Strings(slots)
	if len(slots) == 0 {
		t.Fatal("no body slots")
	}
}

// NTF-S2 with the shipped type: the target address is a secret. It reaches the provider as the path and nowhere else.
func TestShippedWebhookCanaryNeverLeaves(t *testing.T) {
	const canary = "nbCANARY-7f3a9c1e-do-not-print"
	e := newEnv(t, "open")
	useShipped(t, e)
	a := admin("A", "alice")
	c := e.mk(a, "Ops webhook")
	if _, err := e.svc.SetSecret(as(a), c.ID, "target", "https://example.com/services/"+canary+"?k=v", false); err != nil {
		t.Fatal(err)
	}
	e.grantUse(c, "bot")
	r, err := e.send(sender("A", "bot"), c.ID, "k1", map[string]any{"rule": "Latency <script>@channel", "state": "firing", "count": 1, "link": "/alerting"})
	if err != nil || r.Status != "queued" {
		t.Fatalf("%+v %v", r, err)
	}
	e.svc.Tick(context.Background())
	if len(e.hits) != 1 || !strings.Contains(e.hits[0].path, canary) {
		t.Fatalf("the secret path was not used: %+v", e.hits)
	}
	if strings.Contains(e.hits[0].body, canary) || e.hits[0].auth != "" {
		t.Errorf("the secret is in the body or a header: %+v", e.hits[0])
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(e.hits[0].body), &body); err != nil || len(body) != 6 {
		t.Fatalf("the body is the declared map: %v %s", err, e.hits[0].body)
	}
	x, _ := e.svc.Delivery(as(sender("A", "bot")), r.ID)
	b, _ := json.Marshal(x)
	ch, _ := e.svc.Get(as(a), c.ID)
	cb, _ := json.Marshal(ch)
	all := string(b) + string(cb) + e.aud.all()
	if rows, err := e.svc.List(as(a)); err == nil {
		lb, _ := json.Marshal(rows)
		all += string(lb)
	}
	if strings.Contains(all, canary) {
		t.Errorf("the secret appears in a delivery, a channel, a list or the audit: %s", all)
	}
}

// NTF-S1 with the shipped type: a redirect is a failure and is not followed; a name that points inside, and a host that is not the one in the
// secret, are refused; the operator allowlist and the third party switch decide before anything is sent.
func TestShippedWebhookEgressRules(t *testing.T) {
	e := newEnv(t, "open")
	useShipped(t, e)
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	e.status = 302
	r, _ := e.send(sender("A", "bot"), c.ID, "r1", nil)
	e.svc.Tick(context.Background())
	x, _ := e.svc.Delivery(as(sender("A", "bot")), r.ID)
	if x.Status != "failed" || x.Reason != ResultRedir || len(e.hits) != 1 {
		t.Fatalf("a redirect is a permanent failure, tried once: %+v hits %d", x, len(e.hits))
	}
	// the secret must name the channel's host
	c2 := e.mk(a, "Other")
	if _, err := e.svc.SetSecret(as(a), c2.ID, "target", "https://evil.example.org/x", false); err == nil {
		t.Error("a secret URL on another host was accepted")
	}
	if _, err := e.svc.SetSecret(as(a), c2.ID, "target", "http://example.com/x", false); err == nil {
		t.Error("a plain http target was accepted")
	}
	if _, err := e.svc.SetSecret(as(a), c2.ID, "target", "https://user:pw@example.com/x", false); err == nil {
		t.Error("credentials inside the URL were accepted")
	}
	// one exact public name: no wildcard, port, IP literal or internal name at create
	for _, h := range []string{"*.example.com", "example.com:8443", "127.0.0.1", "10.0.0.5", "db.internal", "localhost"} {
		if _, err := e.svc.Create(as(a), CreateRequest{Name: "Bad", Type: "test.hook", Host: h}); err == nil {
			t.Errorf("host %q was accepted", h)
		}
	}
	// operator allowlist and third party
	e.allow = []string{"hooks.example.org"}
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Off list", Type: "test.hook", Host: "example.com"}); code(err) != "host_not_allowed" {
		t.Errorf("allowlist: %v", err)
	}
	e.allow = nil
	e.third = false
	if _, err := e.svc.Create(as(a), CreateRequest{Name: "Third", Type: "test.hook", Host: "example.com"}); code(err) != "third_party_off" {
		t.Errorf("third party: %v", err)
	}
}

// NTF-S3 with the shipped type: hostile values stay data in a JSON body, and nothing in a request can add a recipient or a header.
func TestShippedWebhookBodyStaysData(t *testing.T) {
	e := newEnv(t, "open")
	useShipped(t, e)
	a := admin("A", "alice")
	c := e.ready(a, "Ops webhook")
	e.grantUse(c, "bot")
	// control and direction characters in a variable are refused outright (the template is closed), not repaired
	for i, bad := range []string{"x\r\nBcc: a@evil.example", "evil \u202e name"} {
		if r, _ := e.send(sender("A", "bot"), c.ID, "bad"+string(rune('a'+i)), map[string]any{"rule": bad, "state": "firing", "count": 1, "link": "/alerting"}); r.Status != "refused" {
			t.Errorf("%q: %+v", bad, r)
		}
	}
	r, err := e.send(sender("A", "bot"), c.ID, "i1", map[string]any{"rule": "<img src=x onerror=1> @channel", "state": "firing", "count": 1, "link": "/alerting"})
	if err != nil || r.Status != "queued" {
		t.Fatalf("%+v %v", r, err)
	}
	e.svc.Tick(context.Background())
	if len(e.hits) != 1 {
		t.Fatal("not sent")
	}
	var body map[string]string
	if json.Unmarshal([]byte(e.hits[0].body), &body) != nil {
		t.Fatalf("%s", e.hits[0].body)
	}
	for k, v := range body {
		if strings.ContainsAny(v, "\r\n\u202e") {
			t.Errorf("%s carries a control or direction character: %q", k, v)
		}
	}
	// recipients are refused: the destination is fixed by the secret
	if res, _ := e.svc.Send(as(sender("A", "bot")), SendRequest{Template: "alert.group", Vars: map[string]any{"rule": "Checkout latency", "state": "firing", "count": 1, "link": "/alerting"}, Target: Target{Channel: c.ID, Recipients: []string{"a@evil.example"}}, IdempotencyKey: "i2", Purpose: "alert.group"}); res.Status != "refused" || res.Reason != RefRecipientNotOK {
		t.Errorf("a recipient on a webhook: %+v", res)
	}
}
