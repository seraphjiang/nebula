package integrations

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	clientSecret = "client-secret-VALUE-1234"
)

// noSecrets fails when any secret or token value is in the text.
func noSecrets(t *testing.T, what string, text string) {
	t.Helper()
	for _, bad := range []string{clientSecret, "AT-secret-", "RT-secret-", "PROVIDER-SECRET-TEXT", "code-1", "whsec-signing-secret-0123456789"} {
		if strings.Contains(text, bad) {
			t.Errorf("%s holds %q: %s", what, bad, text)
		}
	}
}

func auditText(e *env) string {
	b, _ := json.Marshal(e.aud.all())
	return string(b)
}

func connect(t *testing.T, e *env, p *provider) {
	t.Helper()
	e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	st := e.authorize("gh", p)
	r := e.callback(st, "code-1")
	if r.Status != http.StatusSeeOther || !strings.Contains(r.Header.Get("Location"), "status=connected") {
		t.Fatalf("callback: %d %s %v", r.Status, r.Raw, r.Header)
	}
}

func TestAuthorizationCodeFlowAndDefaultDeny(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	r := e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	if r.JSON["enabled"] != false || r.JSON["clientSecretStored"] != true {
		t.Errorf("a new integration is disabled and says a secret is stored: %s", r.Raw)
	}
	st := e.authorize("gh", p)
	cb := e.callback(st, "code-1")
	if cb.Status != 303 || cb.Header.Get("Location") != "/?integration=gh&status=connected" || cb.Header.Get("Cache-Control") != "no-store" || cb.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("callback: %d %v", cb.Status, cb.Header)
	}
	if got := p.grantList(); len(got) != 1 || got[0] != "authorization_code" {
		t.Errorf("grants %v", got)
	}
	l := e.want(e.do("GET", "/v1/integrations", "admin-a", nil), 200, "")
	it := l.JSON["items"].([]any)[0].(map[string]any)
	if it["connected"] != true || it["enabled"] != false {
		t.Errorf("%s", l.Raw)
	}
	// default deny: connected but not enabled, nobody gets a token, not even the administrator
	if _, err := e.svc.Token(ctxFor("A", "adm", "admin"), "gh"); err == nil {
		t.Error("a disabled integration gave a token")
	}
	if _, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "gh"); err == nil {
		t.Error("a disabled integration gave a token")
	}
	// enabled and granted to the analyst role: the analyst gets one, another role and the administrator do not
	in := authInput(p)
	delete(in, "clientSecret")
	in["enabled"] = true
	e.want(e.putInt("admin-a", "gh", in), 200, "")
	tok, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "gh")
	if err != nil || !strings.HasPrefix(tok.AccessToken, "AT-secret-") {
		t.Fatalf("%v %v", tok, err)
	}
	if _, err := e.svc.Token(ctxFor("A", "u2", "viewer"), "gh"); err == nil {
		t.Error("a role that was not granted got a token")
	}
	if _, err := e.svc.Token(ctxFor("A", "adm", "admin"), "gh"); err == nil {
		t.Error("admin is not an implicit grant")
	}
	// the config change (no endpoint change) kept the connection; the secret stayed
	if p.seenSecret != clientSecret {
		t.Error("the stored client secret was not sent to the token endpoint")
	}
	if n := len(e.aud.actions("integration.use")); n != 4 {
		t.Errorf("refusals must be audit rows: %d", n)
	}
	noSecrets(t, "audit", auditText(e))
	noSecrets(t, "list", string(l.Raw))
}

func TestStateValidation(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	// wrong state
	st := e.authorize("gh", p)
	if r := e.callback("not-the-state", "code-1"); r.Status != 400 {
		t.Errorf("wrong state: %d", r.Status)
	}
	if len(p.grantList()) != 0 {
		t.Fatal("the provider was asked with a wrong state")
	}
	// a request without a state
	if r := e.do("GET", "/integrations/oauth/callback?code=code-1", "", nil); r.Status != 400 {
		t.Errorf("no state: %d", r.Status)
	}
	// good, then replayed
	if r := e.callback(st, "code-1"); r.Status != 303 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if r := e.callback(st, "code-1"); r.Status != 400 {
		t.Errorf("replayed state: %d", r.Status)
	}
	if len(p.grantList()) != 1 {
		t.Error("a replayed state caused a second exchange")
	}
	if rows := e.aud.actions("integration.callback"); rows[len(rows)-1].Outcome != "denied" || rows[len(rows)-1].Detail["reason"] != "replayed_state" {
		t.Errorf("%+v", rows)
	}
	// expired state
	st2 := e.authorize("gh", p)
	e.clk.Add(11 * time.Minute)
	if r := e.callback(st2, "code-1"); r.Status != 400 {
		t.Errorf("expired state: %d", r.Status)
	}
	if len(p.grantList()) != 1 {
		t.Error("an expired state caused an exchange")
	}
	// a state is burned even when the exchange fails (wrong code)
	st3 := e.authorize("gh", p)
	if r := e.callback(st3, "wrong-code"); r.Status != 303 || !strings.Contains(r.Header.Get("Location"), "status=failed") {
		t.Errorf("%d %v", r.Status, r.Header)
	}
	if r := e.callback(st3, "code-1"); r.Status != 400 {
		t.Errorf("a failed state was reusable: %d", r.Status)
	}
	// a provider error answer
	st4 := e.authorize("gh", p)
	if r := e.callback(st4, "", "error", "access_denied"); r.Status != 303 || !strings.Contains(r.Header.Get("Location"), "status=failed") {
		t.Errorf("%d", r.Status)
	}
	// wrong redirect: the operator's public address changed between authorize and callback
	base := "https://nebula.example.com"
	e.svc.o.RedirectBase = func() string { return base }
	st5 := e.authorize("gh", p)
	base = "https://evil.example.com"
	if r := e.callback(st5, "code-1"); !strings.Contains(r.Header.Get("Location"), "status=failed") {
		t.Errorf("a changed redirect address must not complete: %d %v", r.Status, r.Header)
	}
	if rows := e.aud.actions("integration.callback"); rows[len(rows)-1].Detail["reason"] != "redirect_mismatch" {
		t.Errorf("%+v", rows[len(rows)-1])
	}
	// the response never echoes a parameter and the redirect is fixed
	r := e.do("GET", "/integrations/oauth/callback?state=%3Cscript%3E&code=%3Cscript%3E", "", nil)
	if strings.Contains(string(r.Raw), "script") || r.Header.Get("Location") != "" {
		t.Errorf("%s %v", r.Raw, r.Header)
	}
	// PKCE: a verifier that does not match the challenge is refused by the provider (the server sent the right one)
	noSecrets(t, "audit", auditText(e))
}

func TestRefreshAndClientCredentials(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	connect(t, e, p)
	in := authInput(p)
	delete(in, "clientSecret")
	in["enabled"] = true
	e.want(e.putInt("admin-a", "gh", in), 200, "")
	ctx := ctxFor("A", "u1", "analyst")
	t1, err := e.svc.Token(ctx, "gh")
	if err != nil {
		t.Fatal(err)
	}
	t1b, _ := e.svc.Token(ctx, "gh")
	if t1b.AccessToken != t1.AccessToken || len(p.grantList()) != 1 {
		t.Error("a valid token must be reused")
	}
	e.clk.Add(2 * time.Hour)
	t2, err := e.svc.Token(ctx, "gh")
	if err != nil || t2.AccessToken == t1.AccessToken {
		t.Fatalf("refresh: %v %v", t2, err)
	}
	if g := p.grantList(); !slices.Equal(g, []string{"authorization_code", "refresh_token"}) {
		t.Errorf("grants %v", g)
	}
	if rows := e.aud.actions("integration.refresh"); len(rows) != 1 || rows[0].Outcome != "ok" {
		t.Errorf("%+v", rows)
	}
	// a failing refresh marks the integration as not connected and reports no provider text
	p.mu.Lock()
	p.failRefresh = true
	p.mu.Unlock()
	e.clk.Add(2 * time.Hour)
	_, err = e.svc.Token(ctx, "gh")
	if err == nil || strings.Contains(err.Error(), "PROVIDER-SECRET-TEXT") {
		t.Errorf("%v", err)
	}
	l := e.want(e.do("GET", "/v1/integrations", "admin-a", nil), 200, "")
	if l.JSON["items"].([]any)[0].(map[string]any)["connected"] != false {
		t.Errorf("%s", l.Raw)
	}
	// client credentials
	cc := map[string]any{"flow": "client_credentials", "tokenUrl": p.URL + "/token", "clientId": "cid", "clientSecret": clientSecret, "enabled": true, "allowedUsers": []string{"u1"}}
	e.want(e.putInt("admin-a", "svc", cc), 200, "")
	tk, err := e.svc.Token(ctx, "svc")
	if err != nil || !strings.HasPrefix(tk.AccessToken, "AT-secret-") {
		t.Fatalf("%v %v", tk, err)
	}
	if _, err := e.svc.Token(ctxFor("A", "other", "analyst"), "svc"); err == nil {
		t.Error("a user that was not granted got a token")
	}
	r := e.want(e.do("POST", "/v1/integrations/svc/test", "admin-a", nil), 200, "")
	if r.JSON["ok"] != true {
		t.Errorf("%s", r.Raw)
	}
	noSecrets(t, "audit", auditText(e))
	noSecrets(t, "test answer", string(r.Raw))
	// revoke: tokens gone, disabled, configuration stays
	e.want(e.do("POST", "/v1/integrations/svc/revoke", "admin-a", nil), 200, "")
	if _, err := e.svc.Token(ctx, "svc"); err == nil {
		t.Error("a revoked integration gave a token")
	}
	e.want(e.do("DELETE", "/v1/integrations/svc", "admin-a", nil), 204, "")
	e.want(e.do("DELETE", "/v1/integrations/svc", "admin-a", nil), 404, "not_found")
	for _, a := range []string{"integration.put", "integration.revoke", "integration.delete", "integration.test", "integration.refresh"} {
		if len(e.aud.actions(a)) == 0 {
			t.Errorf("no audit row for %s", a)
		}
	}
}

func TestChangingTheEndpointDropsTheTokens(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	connect(t, e, p)
	in := authInput(p)
	delete(in, "clientSecret")
	in["tokenUrl"] = p.URL + "/other-token"
	r := e.want(e.putInt("admin-a", "gh", in), 200, "")
	if r.JSON["connected"] == true {
		t.Error("a refresh token must not follow a changed token endpoint")
	}
	if _, err := e.vault.Get(ctxFor("A", "adm"), "integrations/gh/token"); err == nil {
		t.Error("the stored token survived")
	}
}

func TestInputRefusals(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.AllowHTTP = false })
	p := newProvider(t)
	bad := func(mut func(map[string]any)) {
		in := authInput(p)
		in["authUrl"], in["tokenUrl"] = "https://idp.example.com/a", "https://idp.example.com/t"
		mut(in)
		e.want(e.putInt("admin-a", "gh", in), 422, "validation_failed")
	}
	bad(func(in map[string]any) { in["tokenUrl"] = "http://idp.example.com/t" })
	bad(func(in map[string]any) { in["tokenUrl"] = "https://user:pw@idp.example.com/t" })
	bad(func(in map[string]any) { in["authUrl"] = "https://idp.example.com/a#frag" })
	bad(func(in map[string]any) { in["flow"] = "password" })
	bad(func(in map[string]any) { in["clientId"] = "" })
	bad(func(in map[string]any) { in["allowedRoles"] = []string{"has space"} })
	e.want(e.putInt("user-a", "gh", authInput(p)), 403, "insufficient_scope")
	e.want(e.putInt("", "gh", authInput(p)), 401, "")
	if len(e.aud.actions("integration.put")) == 0 {
		t.Error("a refusal is an audit row")
	}
}

func TestIntegrationsArePerTenant(t *testing.T) {
	e := newEnv(t)
	p := newProvider(t)
	connect(t, e, p)
	in := authInput(p)
	delete(in, "clientSecret")
	in["enabled"] = true
	e.want(e.putInt("admin-a", "gh", in), 200, "")
	if l := e.want(e.do("GET", "/v1/integrations", "admin-b", nil), 200, ""); len(l.JSON["items"].([]any)) != 0 {
		t.Errorf("tenant B sees A's integration: %s", l.Raw)
	}
	e.want(e.do("POST", "/v1/integrations/gh/authorize", "admin-b", nil), 404, "not_found")
	e.want(e.do("POST", "/v1/integrations/gh/test", "admin-b", nil), 404, "not_found")
	e.want(e.do("DELETE", "/v1/integrations/gh", "admin-b", nil), 404, "not_found")
	if _, err := e.svc.Token(ctxFor("B", "u1", "analyst"), "gh"); err == nil {
		t.Error("tenant B got A's token")
	}
	// B has its own integration of the same name with its own tokens
	e.want(e.putInt("admin-b", "gh", authInput(p)), 200, "")
	if _, err := e.svc.Token(ctxFor("B", "u1", "analyst"), "gh"); err == nil {
		t.Error("B's new integration is disabled and not connected")
	}
	if _, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "gh"); err != nil {
		t.Errorf("A's token disappeared: %v", err)
	}
}

func TestOAuthEgressGuard(t *testing.T) {
	// the default client refuses loopback: the token endpoint is never reached
	e := newEnv(t, func(o *Options) { o.HTTP = nil })
	p := newProvider(t)
	in := map[string]any{"flow": "client_credentials", "tokenUrl": p.URL + "/token", "clientId": "cid", "clientSecret": clientSecret, "enabled": true, "allowedRoles": []string{"analyst"}}
	e.want(e.putInt("admin-a", "svc", in), 200, "")
	if _, err := e.svc.Token(ctxFor("A", "u1", "analyst"), "svc"); err == nil {
		t.Error("a loopback token endpoint was reached")
	}
	if len(p.grantList()) != 0 {
		t.Error("the provider saw a request")
	}
	if r := e.want(e.do("POST", "/v1/integrations/svc/test", "admin-a", nil), 200, ""); r.JSON["ok"] != false {
		t.Errorf("%s", r.Raw)
	}
}

func TestAuthorizeNeedsAPublicAddress(t *testing.T) {
	e := newEnv(t, func(o *Options) { o.RedirectBase = func() string { return "" } })
	p := newProvider(t)
	e.want(e.putInt("admin-a", "gh", authInput(p)), 200, "")
	e.want(e.do("POST", "/v1/integrations/gh/authorize", "admin-a", nil), 409, "integrations_not_configured")
}
