package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// flakyVault is a vault whose reads can be made to fail.
type flakyVault struct {
	*memVault
	failGet atomic.Bool
}

func (f *flakyVault) Get(ctx context.Context, name string) (map[string]string, error) {
	if f.failGet.Load() {
		return nil, errors.New("vault down")
	}
	return f.memVault.Get(ctx, name)
}

func withVault(f *flakyVault) opt { return func(o *Options) { o.Vault = func() Secrets { return f } } }

// R113-01: the state is the only trusted input; a state row that names no tenant or integration is never acted on, and an unknown state is its own outcome.
func TestCallbackStateGuards(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	if r, why, err := e.svc.consumeState(context.Background(), strings.Repeat("n", 43)); r != nil || err == nil || err.Error() != "unknown_state" || why != "" {
		t.Errorf("unknown state: %v %q %v", r, why, err)
	}
	if _, _, err := e.svc.consumeState(context.Background(), ""); err == nil || err.Error() != "bad_state" {
		t.Errorf("empty state: %v", err)
	}
	// a stored row without tenant and name (never written by Authorize)
	orphan := strings.Repeat("o", 43)
	_, err := e.svc.db.sql.Exec(`INSERT INTO oauth_states(state_hash,tenant,user_id,name,verifier,redirect_uri,expires_at) VALUES(?,?,?,?,?,?,?)`,
		hashOf(orphan), "", "", "", "v", "https://nebula.example.com/integrations/oauth/callback", ts(e.clk.Now().Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	before := len(e.aud.all())
	if r := e.callback(orphan, "code-1"); r.Status != 400 {
		t.Errorf("orphan state: %d", r.Status)
	}
	if len(p.grantList()) != 0 {
		t.Error("the provider was asked for an orphan state")
	}
	if got := e.aud.all(); len(got) != before {
		t.Errorf("a refused state wrote rows: %+v", got[before:])
	}
	// a refused known state names its reason in the audit row (also covered in TestStateValidation)
	st := e.authorize("gh", p)
	e.clk.Add(11 * time.Minute)
	e.callback(st, "code-1")
	rows := e.aud.actions("integration.callback")
	if len(rows) == 0 || rows[len(rows)-1].Detail["reason"] != "expired_state" || rows[len(rows)-1].Tenant != "A" {
		t.Errorf("%+v", rows)
	}
}

// R113-02: put, revoke and delete wait for a refresh in flight, so no token is stored after them.
func TestRevokeAndPutWaitForARefreshInFlight(t *testing.T) {
	for _, op := range []string{"revoke", "delete", "put"} {
		t.Run(op, func(t *testing.T) {
			e := newEnv(t)
			p := newProvider(t)
			connect(t, e, p)
			e.want(e.do("PUT", "/v1/integrations/gh", "admin-a", withEnabled(authInput(p))), 200, "")
			e.clk.Add(2 * time.Hour) // the access token is stale: the next Token refreshes
			p.hold, p.entered = make(chan struct{}), make(chan struct{}, 4)
			t.Cleanup(func() { // a failed assertion must not leave the provider blocked
				select {
				case <-p.hold:
				default:
					close(p.hold)
				}
			})
			var wg sync.WaitGroup
			wg.Add(1)
			go func() { defer wg.Done(); _, _ = e.svc.Token(ctxFor("A", "u1", "analyst"), "gh") }()
			<-p.entered // the provider holds the refresh
			done := make(chan struct{})
			go func() {
				defer close(done)
				ctx := ctxFor("A", "adm", "admin")
				switch op {
				case "revoke":
					_ = e.svc.revokeIntegration(ctx, "gh", false)
				case "delete":
					_ = e.svc.revokeIntegration(ctx, "gh", true)
				case "put":
					in := authInput(p)
					in["clientId"] = "other-client"
					raw, _ := json.Marshal(in)
					_, _ = e.svc.putIntegration(ctx, "gh", raw, false)
				}
			}()
			select {
			case <-done:
				t.Fatal(op + " did not wait for the refresh in flight")
			case <-time.After(150 * time.Millisecond):
			}
			close(p.hold)
			wg.Wait()
			<-done
			v, _ := e.svc.vault()
			if _, err := v.Get(ctxFor("A", "x"), secretName("gh", "token")); err == nil {
				t.Error("a token is stored after " + op)
			}
			if in, err := e.svc.getIntegration(context.Background(), "A", "gh"); err == nil && in.Connected {
				t.Errorf("connected after %s", op)
			}
		})
	}
}

// withEnabled turns the integration on without a new secret (a new secret would drop the token).
func withEnabled(m map[string]any) map[string]any {
	delete(m, "clientSecret")
	m["enabled"] = true
	return m
}

// R113-03: a webhook with a stored secret is never sent unsigned.
func TestWebhookNotSentWhenTheSecretCannotBeRead(t *testing.T) {
	fv := &flakyVault{memVault: &memVault{}}
	e := newEnv(t, withVault(fv))
	rc := newReceiver(t, 200)
	e.want(putHook(e, "admin-a", "h", rc.URL, "run.*"), 200, "")
	fv.failGet.Store(true)
	if n := e.svc.EmitFor(context.Background(), "A", "run.done", map[string]any{"x": 1}); n != 1 {
		t.Fatal(n)
	}
	e.svc.RunDue(context.Background())
	if len(rc.calls()) != 0 {
		t.Fatal("a delivery was sent without its signature")
	}
	items := deliveries(t, e, "admin-a", "h")
	if d := items[0].(map[string]any); d["status"] != "pending" || d["result"] != "secret_unavailable" {
		t.Errorf("%v", d)
	}
	fv.failGet.Store(false)
	e.clk.Add(5 * time.Second)
	e.svc.RunDue(context.Background())
	c := rc.calls()
	if len(c) != 1 || c[0].sig == "" {
		t.Errorf("after the vault came back: %+v", c)
	}
	// the attempts run out: dead, still never sent
	fv.failGet.Store(true)
	e.svc.EmitFor(context.Background(), "A", "run.done", nil)
	for i := 0; i < 6; i++ {
		e.clk.Add(time.Hour)
		e.svc.RunDue(context.Background())
	}
	if len(rc.calls()) != 1 {
		t.Error("an unsigned delivery went out")
	}
	if d := deliveries(t, e, "admin-a", "h")[0].(map[string]any); d["status"] != "dead" {
		t.Errorf("%v", d)
	}
}

// R113-04: with server.no_effects no token request leaves the server.
func TestNoEffectsStopsTokenRequests(t *testing.T) {
	var off atomic.Bool
	e := newEnv(t, func(o *Options) { o.NoEffects = off.Load })
	p := newProvider(t)
	connect(t, e, p)
	st := e.authorize("gh", p)
	n := len(p.grantList())
	off.Store(true)
	// the callback: the exchange is not sent
	if r := e.callback(st, "code-1"); !strings.Contains(r.Header.Get("Location"), "status=failed") {
		t.Errorf("callback: %d %v", r.Status, r.Header)
	}
	// a stale token is not refreshed, and the connection is left as it is
	e.want(e.do("PUT", "/v1/integrations/gh", "admin-a", map[string]any{"enabled": true, "flow": "authorization_code", "authUrl": p.URL + "/authorize", "tokenUrl": p.URL + "/token", "clientId": "cid", "scopes": []string{"read", "write"}, "allowedRoles": []string{"analyst"}}), 200, "")
	e.clk.Add(2 * time.Hour)
	_, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "gh")
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != "no_effects" {
		t.Errorf("token: %v", err)
	}
	r := e.want(e.do("POST", "/v1/integrations/gh/test", "admin-a", nil), 200, "")
	if r.JSON["ok"] != false || r.JSON["reason"] != "no_effects" {
		t.Errorf("test: %s", r.Raw)
	}
	if in, _ := e.svc.getIntegration(context.Background(), "A", "gh"); in == nil || !in.Connected {
		t.Error("a clone changed the connection")
	}
	if got := len(p.grantList()); got != n {
		t.Errorf("the provider saw %d request(s) with no_effects", got-n)
	}
	// client credentials too
	cc := map[string]any{"flow": "client_credentials", "tokenUrl": p.URL + "/token", "clientId": "cid", "clientSecret": "client-secret-VALUE-1234", "enabled": true, "allowedRoles": []string{"analyst"}}
	e.want(e.putInt("admin-a", "svc", cc), 200, "")
	if _, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "svc"); err == nil || len(p.grantList()) != n {
		t.Errorf("client credentials: %v", err)
	}
}

// R113-05: the URL of a webhook (the credential of Slack, Discord and Teams hooks) never leaves in a list, an answer or an audit row.
func TestWebhookURLIsMasked(t *testing.T) {
	e := newEnv(t)
	rc := newReceiver(t, 200)
	full := rc.URL + "/services/T000/B000/SECRETPATH?token=QUERYSECRET"
	r := e.want(putHook(e, "admin-a", "h", full, "run.*"), 200, "")
	list := e.want(e.do("GET", "/v1/webhooks", "admin-a", nil), 200, "")
	dry := e.want(e.do("PUT", "/v1/webhooks/h?dryRun=true", "admin-a", map[string]any{"url": full, "events": []string{"*"}}), 200, "")
	for what, raw := range map[string]string{"put": string(r.Raw), "list": string(list.Raw), "dry run": string(dry.Raw), "audit": auditText(e)} {
		for _, bad := range []string{"SECRETPATH", "QUERYSECRET", "B000"} {
			if strings.Contains(raw, bad) {
				t.Errorf("%s holds %q: %s", what, bad, raw)
			}
		}
	}
	it := list.JSON["items"].([]any)[0].(map[string]any)
	if it["url"] != rc.URL+"/***?***" {
		t.Errorf("masked url %v", it["url"])
	}
	// the delivery still goes to the full URL
	e.svc.EmitFor(context.Background(), "A", "run.done", nil)
	e.svc.RunDue(context.Background())
	if len(rc.calls()) != 1 {
		t.Error("the stored full URL was not used")
	}
	if got := maskURL("https://hooks.slack.com/services/T/B/X"); got != "https://hooks.slack.com/***" || maskURL("::bad") != "***" {
		t.Errorf("%q", got)
	}
}

// R113-06, R113-07, R113-09: a malformed state does no database work, a configuration reset drops open authorizations, and the redirect base is https.
func TestCallbackHardening(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	for _, bad := range []string{"short", strings.Repeat("a", 44), strings.Repeat("a", 42) + "%", strings.Repeat("a", 300)} {
		if _, _, err := e.svc.consumeState(context.Background(), bad); err == nil || err.Error() != "bad_state" {
			t.Errorf("%q: %v", bad, err)
		}
	}
	// an open authorization does not survive a change of the token endpoint
	st := e.authorize("gh", p)
	in := authInput(p)
	in["tokenUrl"] = p.URL + "/other-token"
	e.want(e.putInt("admin-a", "gh", in), 200, "")
	if r := e.callback(st, "code-1"); r.Status != 400 || len(p.grantList()) != 0 {
		t.Errorf("open state after a reset: %d %v", r.Status, p.grantList())
	}
	// http base: refused except on loopback
	base := "http://nebula.example.com"
	e2 := newEnv(t, func(o *Options) { o.RedirectBase = func() string { return base } })
	e2.want(e2.putInt("admin-a", "gh", authInput(p)), 200, "")
	e2.want(e2.do("POST", "/v1/integrations/gh/authorize", "admin-a", nil), 409, "integrations_not_configured")
	if e2.svc.callbackURL() != "" {
		t.Error("an http base was accepted")
	}
	for base, ok := range map[string]bool{"http://localhost:8080": true, "http://127.0.0.1:3000": true, "https://nebula.example.com": true, "ftp://x": false, "https://u:p@x.example.com": false, "http://10.0.0.5": false} {
		b := base
		e3 := newEnv(t, func(o *Options) { o.RedirectBase = func() string { return b } })
		if got := e3.svc.callbackURL() != ""; got != ok {
			t.Errorf("%s: %v", b, got)
		}
	}
}
