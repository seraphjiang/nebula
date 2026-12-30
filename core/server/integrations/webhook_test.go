package integrations

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const whSecret = "whsec-signing-secret-0123456789"

type receiver struct {
	*httptest.Server
	mu     sync.Mutex
	status []int // answers in order; the last repeats
	got    []rcv
}

type rcv struct {
	ts, sig, event, id string
	body               []byte
}

func newReceiver(t *testing.T, status ...int) *receiver {
	r := &receiver{status: status}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, rcv{req.Header.Get("X-Nebula-Timestamp"), req.Header.Get("X-Nebula-Signature"), req.Header.Get("X-Nebula-Event"), req.Header.Get("X-Nebula-Delivery"), b})
		i := len(r.got) - 1
		if i >= len(r.status) {
			i = len(r.status) - 1
		}
		if r.status[i] == 302 {
			http.Redirect(w, req, "http://169.254.169.254/", 302)
			return
		}
		w.WriteHeader(r.status[i])
		io.WriteString(w, "receiver says "+whSecret)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *receiver) calls() []rcv {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]rcv(nil), r.got...)
}

func putHook(e *env, token, name, url string, events ...string) resp {
	return e.do("PUT", "/v1/webhooks/"+name, token, map[string]any{"url": url, "secret": whSecret, "events": events})
}

func deliveries(t *testing.T, e *env, token, name string) []any {
	t.Helper()
	return e.want(e.do("GET", "/v1/webhooks/"+name+"/deliveries", token, nil), 200, "").JSON["items"].([]any)
}

func TestWebhookSignedDelivery(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	r := e.want(putHook(e, "admin-a", "ops", rc.URL, "alert.*", "report.done"), 200, "")
	if r.JSON["secretStored"] != true || strings.Contains(string(r.Raw), whSecret) {
		t.Errorf("%s", r.Raw)
	}
	ctx := ctxFor("A", "adm", "admin")
	if n := e.svc.Emit(ctx, "alert.fired", map[string]any{"rule": "r1", "password": "hunter2-very-secret"}); n != 1 {
		t.Fatalf("queued %d", n)
	}
	if n := e.svc.Emit(ctx, "dashboard.saved", nil); n != 0 {
		t.Errorf("an event the webhook does not subscribe to was queued: %d", n)
	}
	if n := e.svc.Emit(ctxFor("B", "x"), "alert.fired", nil); n != 0 {
		t.Errorf("tenant B's event reached A's webhook: %d", n)
	}
	if e.svc.RunDue(ctx) != 1 {
		t.Fatal("nothing sent")
	}
	got := rc.calls()
	if len(got) != 1 || got[0].event != "alert.fired" {
		t.Fatalf("%+v", got)
	}
	if !Verify(whSecret, got[0].ts, got[0].sig, got[0].body, e.clk.Now(), 5*time.Minute) {
		t.Error("the signature does not verify")
	}
	// tampered body, wrong secret and a replay outside the window all fail
	if Verify(whSecret, got[0].ts, got[0].sig, append(got[0].body, ' '), e.clk.Now(), 5*time.Minute) || Verify("other-secret-0123456789", got[0].ts, got[0].sig, got[0].body, e.clk.Now(), 5*time.Minute) ||
		Verify(whSecret, got[0].ts, got[0].sig, got[0].body, e.clk.Now().Add(10*time.Minute), 5*time.Minute) || Verify(whSecret, "", got[0].sig, got[0].body, e.clk.Now(), time.Hour) {
		t.Error("a bad signature, secret, replay or empty timestamp verified")
	}
	if strings.Contains(string(got[0].body), "hunter2") {
		t.Errorf("the payload was not redacted: %s", got[0].body)
	}
	var env struct {
		ID, Type string
	}
	_ = json.Unmarshal(got[0].body, &env)
	if env.Type != "alert.fired" || env.ID != got[0].id {
		t.Errorf("%s", got[0].body)
	}
	items := deliveries(t, e, "admin-a", "ops")
	if len(items) != 1 {
		t.Fatalf("%v", items)
	}
	d := items[0].(map[string]any)
	if d["status"] != "ok" || d["attempts"] != float64(1) || d["bodyBytes"].(float64) != float64(len(got[0].body)) {
		t.Errorf("%v", d)
	}
	raw, _ := json.Marshal(items)
	noSecrets(t, "delivery log", string(raw))
	noSecrets(t, "audit", auditText(e))
	if strings.Contains(string(raw), "alert.fired\",\"data") || strings.Contains(string(raw), "r1") {
		t.Errorf("the log holds the body: %s", raw)
	}
	// the stored body is dropped once the delivery is final; the digest is keyed, not a plain hash
	var n int
	e.svc.db.sql.QueryRow(`SELECT COUNT(*) FROM deliveries WHERE body IS NOT NULL`).Scan(&n)
	if n != 0 {
		t.Error("a finished delivery keeps its body")
	}
	if d["digest"] == hashOf(string(got[0].body))[:32] {
		t.Error("the digest is an unkeyed hash")
	}
	// the vault holds the secret, the config table does not
	var u string
	e.svc.db.sql.QueryRow(`SELECT url FROM webhooks`).Scan(&u)
	if m, _ := e.vault.Get(ctx, "webhooks/ops"); m["secret"] != whSecret {
		t.Error("secret not in the vault")
	}
}

func TestWebhookRetryBackoffAndBounds(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 500, 503, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "*"), 200, "")
	ctx := ctxFor("A", "adm", "admin")
	e.svc.Emit(ctx, "x.y", nil)
	if e.svc.RunDue(ctx) != 1 || e.svc.RunDue(ctx) != 0 {
		t.Fatal("first attempt, then nothing is due before the backoff")
	}
	e.clk.Add(999 * time.Millisecond)
	if e.svc.RunDue(ctx) != 0 {
		t.Error("retried before the 1 s backoff")
	}
	e.clk.Add(time.Millisecond)
	if e.svc.RunDue(ctx) != 1 {
		t.Fatal("second attempt not made")
	}
	e.clk.Add(2 * time.Second)
	if e.svc.RunDue(ctx) != 1 {
		t.Fatal("third attempt not made")
	}
	d := deliveries(t, e, "admin-a", "ops")[0].(map[string]any)
	if d["status"] != "ok" || d["attempts"] != float64(3) || len(rc.calls()) != 3 {
		t.Errorf("%v", d)
	}
	// each attempt carries its own timestamp and signature
	c := rc.calls()
	if c[0].ts == c[2].ts || c[0].sig == c[2].sig {
		t.Error("a retry reused the timestamp and signature")
	}
	// retries are bounded: always failing ends dead after MaxAttempts
	rc2 := newReceiver(t, 500)
	e.want(putHook(e, "admin-a", "bad", rc2.URL, "z.*"), 200, "")
	e.svc.Emit(ctx, "z.1", nil)
	for i := 0; i < 20; i++ {
		e.clk.Add(10 * time.Second)
		e.svc.RunDue(ctx)
	}
	d = deliveries(t, e, "admin-a", "bad")[0].(map[string]any)
	if d["status"] != "dead" || d["attempts"] != float64(4) || len(rc2.calls()) != 4 {
		t.Errorf("%v calls %d", d, len(rc2.calls()))
	}
	if e.svc.Backoff(1) != time.Second || e.svc.Backoff(3) != 4*time.Second || e.svc.Backoff(50) != 4*time.Second || e.svc.Backoff(0) != time.Second {
		t.Error("backoff schedule")
	}
	// a client error is final at once
	rc3 := newReceiver(t, 400)
	e.want(putHook(e, "admin-a", "four", rc3.URL, "q.*"), 200, "")
	e.svc.Emit(ctx, "q.1", nil)
	e.svc.RunDue(ctx)
	e.clk.Add(time.Hour)
	e.svc.RunDue(ctx)
	if d := deliveries(t, e, "admin-a", "four")[0].(map[string]any); d["status"] != "failed" || len(rc3.calls()) != 1 {
		t.Errorf("%v", d)
	}
}

func TestWebhookEgressGuardAndRedirects(t *testing.T) {
	// default guard: loopback is refused, with no retry
	e := newEnv(t, func(o *Options) { o.HTTP = nil })
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "*"), 200, "")
	ctx := ctxFor("A", "adm", "admin")
	e.svc.Emit(ctx, "a.b", nil)
	e.svc.RunDue(ctx)
	e.clk.Add(time.Hour)
	e.svc.RunDue(ctx)
	if len(rc.calls()) != 0 {
		t.Error("a loopback receiver was reached")
	}
	if d := deliveries(t, e, "admin-a", "ops")[0].(map[string]any); d["status"] != "failed" || d["result"] != "refused" || d["attempts"] != float64(1) {
		t.Errorf("%v", d)
	}
	// a redirect is never followed
	e2 := newEnv(t)
	rd := newReceiver(t, 302)
	e2.want(putHook(e2, "admin-a", "ops", rd.URL, "*"), 200, "")
	e2.svc.Emit(ctx, "a.b", nil)
	e2.svc.RunDue(ctx)
	if d := deliveries(t, e2, "admin-a", "ops")[0].(map[string]any); d["status"] != "failed" || d["result"] != "status_3xx" || len(rd.calls()) != 1 {
		t.Errorf("%v", d)
	}
	// configuration refusals
	e3 := newEnv(t, func(o *Options) { o.AllowHTTP = false })
	for _, u := range []string{"http://hooks.example.com/x", "https://u:p@hooks.example.com/x", "https://hooks.example.com/x#f", "/relative", ""} {
		e3.want(putHook(e3, "admin-a", "ops", u, "a.b"), 422, "validation_failed")
	}
	e3.want(e3.do("PUT", "/v1/webhooks/ops", "admin-a", map[string]any{"url": "https://hooks.example.com/x", "events": []string{"Bad Event"}}), 422, "validation_failed")
	e3.want(e3.do("PUT", "/v1/webhooks/ops", "admin-a", map[string]any{"url": "https://hooks.example.com/x", "events": []string{"a.b"}, "secret": "short"}), 422, "validation_failed")
	e3.want(putHook(e3, "user-a", "ops", "https://hooks.example.com/x", "a.b"), 403, "insufficient_scope")
}

func TestWebhookTestRouteIsolationAndNoEffects(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "never.sent"), 200, "")
	r := e.want(e.do("POST", "/v1/webhooks/ops/test", "admin-a", nil), 200, "")
	if r.JSON["status"] != "ok" || r.JSON["event"] != "webhook.test" || len(rc.calls()) != 1 {
		t.Errorf("%s", r.Raw)
	}
	if !Verify(whSecret, rc.calls()[0].ts, rc.calls()[0].sig, rc.calls()[0].body, e.clk.Now(), time.Minute) {
		t.Error("test delivery unsigned")
	}
	// tenant isolation
	if l := e.want(e.do("GET", "/v1/webhooks", "admin-b", nil), 200, ""); len(l.JSON["items"].([]any)) != 0 {
		t.Errorf("%s", l.Raw)
	}
	e.want(e.do("GET", "/v1/webhooks/ops/deliveries", "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/webhooks/ops/test", "admin-b", nil), 404, "not_found")
	e.want(e.do("DELETE", "/v1/webhooks/ops", "admin-b", nil), 404, "not_found")
	// a webhook that is disabled gets nothing
	e.want(e.do("PUT", "/v1/webhooks/ops", "admin-a", map[string]any{"url": rc.URL, "events": []string{"*"}, "enabled": false}), 200, "")
	if n := e.svc.Emit(ctxFor("A", "adm"), "a.b", nil); n != 0 {
		t.Errorf("a disabled webhook was queued: %d", n)
	}
	// the secret stays when the update leaves it out
	if m, _ := e.vault.Get(ctxFor("A", "adm"), "webhooks/ops"); m["secret"] != whSecret {
		t.Error("the secret was lost")
	}
	e.want(e.do("DELETE", "/v1/webhooks/ops", "admin-a", nil), 204, "")
	if _, err := e.vault.Get(ctxFor("A", "adm"), "webhooks/ops"); err == nil {
		t.Error("the secret outlived the webhook")
	}
	// no effects: nothing is queued and nothing is sent
	e2 := newEnv(t, func(o *Options) { o.NoEffects = func() bool { return true } })
	rc2 := newReceiver(t, 200)
	e2.want(putHook(e2, "admin-a", "ops", rc2.URL, "*"), 200, "")
	if e2.svc.Emit(ctxFor("A", "adm"), "a.b", nil) != 0 || e2.svc.RunDue(context.Background()) != 0 {
		t.Error("effects under no_effects")
	}
	if r := e2.want(e2.do("POST", "/v1/webhooks/ops/test", "admin-a", nil), 200, ""); r.JSON["skipped"] != "no_effects" || len(rc2.calls()) != 0 {
		t.Errorf("%s", r.Raw)
	}
	noSecrets(t, "audit", auditText(e))
}

func TestWebhookPayloadCap(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.MaxBody = 512 })
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "*"), 200, "")
	e.svc.Emit(ctxFor("A", "adm"), "big.one", map[string]any{"x": strings.Repeat("a", 2000)})
	e.svc.RunDue(context.Background())
	if len(rc.calls()) != 0 {
		t.Error("an oversize payload was sent")
	}
	if d := deliveries(t, e, "admin-a", "ops")[0].(map[string]any); d["status"] != "failed" || d["result"] != "too_large" {
		t.Errorf("%v", d)
	}
}

// A delivery id is the idempotency key a receiver may rely on and part of the signed body: a long digit run in it (a card-number shape) must come through
// untouched, while the payload's own secrets and card numbers are still redacted.
func TestDeliveryIDIsNeverRedactedButTheDataIs(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "alert.*"), 200, "")
	const id = "whd_f4242424242424242f76a" // a Luhn-valid 16 digit run between hex letters
	e.svc.o.NewID = func() string { return id }
	ctx := ctxFor("A", "adm", "admin")
	if n := e.svc.Emit(ctx, "alert.fired", map[string]any{"rule": "r1", "note": "card 4242 4242 4242 4242", "password": "hunter2-very-secret"}); n != 1 {
		t.Fatalf("queued %d", n)
	}
	if e.svc.RunDue(ctx) != 1 {
		t.Fatal("nothing sent")
	}
	got := rc.calls()
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	var env struct {
		ID   string
		Time string
		Data map[string]any
	}
	if err := json.Unmarshal(got[0].body, &env); err != nil || env.ID != id || got[0].id != id {
		t.Fatalf("the id must reach the receiver as made: %s (%v)", got[0].body, err)
	}
	if !Verify(whSecret, got[0].ts, got[0].sig, got[0].body, e.clk.Now(), 5*time.Minute) {
		t.Error("the signature does not verify")
	}
	if strings.Contains(string(got[0].body), "hunter2") || strings.Contains(string(got[0].body), "4242 4242 4242 4242") {
		t.Errorf("the data was not redacted: %s", got[0].body)
	}
	if env.Data["rule"] != "r1" {
		t.Errorf("harmless data survives: %v", env.Data)
	}
}

// R120-05: an event name is capped at 100 characters, as a subscribed pattern is, so a long name is neither stored in the queue nor matched by a catch all hook.
func TestEmitForCapsTheEventName(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "ops", rc.URL, "*"), 200, "")
	ctx := ctxFor("A", "adm", "admin")
	if n := e.svc.EmitFor(ctx, "A", "a."+strings.Repeat("b", 98), nil); n != 1 { // 100 characters
		t.Fatalf("an event of 100 characters is delivered, queued %d", n)
	}
	if n := e.svc.EmitFor(ctx, "A", "a."+strings.Repeat("b", 99), nil); n != 0 { // 101
		t.Fatalf("an event of 101 characters is refused, queued %d", n)
	}
	if e.svc.RunDue(ctx) != 1 {
		t.Error("only the short event was queued")
	}
}
