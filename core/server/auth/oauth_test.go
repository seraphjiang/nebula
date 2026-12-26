package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	cbURL     = "https://app.example.com/callback"
	loopCB    = "http://127.0.0.1/cb"
	oauthPW   = "a-long-password-ola"
	oauthBase = "/nebula"
)

type oauthEnv struct {
	*env
	issuer string
}

func newOAuthEnv(t *testing.T) *oauthEnv {
	t.Helper()
	oe := &oauthEnv{}
	oe.env = newEnv(t, opts{base: oauthBase, mutate: func(c *Config, u string) {
		oe.issuer = u + oauthBase
		c.InsecureCookies = true
		c.OAuth = &OAuthConfig{Issuer: oe.issuer, AllowedSchemes: []string{"myapp.mcp"}}
	}})
	oe.setup()
	admin, _ := oe.login("root", adminPW)
	oe.mkUser(admin, "ola", "editor")
	oe.mkUser(admin, "vic", "viewer")
	return oe
}

func pkce() (verifier, challenge string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func (o *oauthEnv) register(redirects ...string) string {
	o.t.Helper()
	r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"client_name": "Test MCP client", "redirect_uris": redirects})
	if r.Status != 201 {
		o.t.Fatalf("register: %d %s", r.Status, r.Raw)
	}
	return r.JSON["client_id"].(string)
}

type authzParams struct {
	client, redirect, challenge, method, state, scope, resource, rtype string
}

func (o *oauthEnv) query(p authzParams) string {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("client_id", p.client)
	set("redirect_uri", p.redirect)
	set("code_challenge", p.challenge)
	set("code_challenge_method", p.method)
	set("state", p.state)
	set("scope", p.scope)
	set("resource", p.resource)
	if p.rtype == "" {
		p.rtype = "code"
	}
	set("response_type", p.rtype)
	return q.Encode()
}

func (o *oauthEnv) authorize(p authzParams, opt ...reqOpt) resp {
	return o.do("GET", oauthBase+"/oauth/authorize?"+o.query(p), nil, opt...)
}

var formTokenRe = regexp.MustCompile(`name="form_token" value="([^"]+)"`)

// consent drives the whole screen and returns the final response of the approve (or deny) click.
func (o *oauthEnv) consent(p authzParams, decision string, s session, extra ...reqOpt) resp {
	o.t.Helper()
	page := o.authorize(p, append([]reqOpt{withCookie(cookieSession, s.cookie)}, extra...)...)
	m := formTokenRe.FindSubmatch(page.Raw)
	if page.Status != 200 || m == nil {
		o.t.Fatalf("no consent form: %d %s", page.Status, page.Raw)
	}
	return o.post("/oauth/authorize", url.Values{"form_token": {string(m[1])}, "decision": {decision}}, append([]reqOpt{withCookie(cookieSession, s.cookie)}, extra...)...)
}

func (o *oauthEnv) post(path string, form url.Values, opt ...reqOpt) resp {
	o.t.Helper()
	r, _ := http.NewRequest("POST", o.ts.URL+oauthBase+path, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, f := range opt {
		f(r)
	}
	res, err := o.cl.Do(r)
	if err != nil {
		o.t.Fatal(err)
	}
	defer res.Body.Close()
	out := resp{Status: res.StatusCode, Header: res.Header, Cookies: res.Cookies()}
	buf := new(strings.Builder)
	b := make([]byte, 4096)
	for {
		n, err := res.Body.Read(b)
		buf.Write(b[:n])
		if err != nil {
			break
		}
	}
	out.Raw = []byte(buf.String())
	_ = json.Unmarshal(out.Raw, &out.JSON)
	return out
}

func (o *oauthEnv) token(client, code, verifier, redirect string) resp {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}}
	r := o.post("/oauth/token", form)
	return r
}

// obtainCode runs authorize + approve for a signed in user and returns the code.
func (o *oauthEnv) obtainCode(client, redirect, challenge string, s session, scope string) string {
	o.t.Helper()
	res := o.consent(authzParams{client: client, redirect: redirect, challenge: challenge, method: "S256", state: "st-1", scope: scope}, "approve", s)
	if res.Status != 302 {
		o.t.Fatalf("approve: %d %s", res.Status, res.Raw)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	if loc.Query().Get("state") != "st-1" || loc.Query().Get("iss") != o.issuer {
		o.t.Fatalf("redirect lacks state/iss: %s", loc)
	}
	return loc.Query().Get("code")
}

func TestOAuthMetadata(t *testing.T) {
	o := newOAuthEnv(t)
	r := o.do("GET", oauthBase+"/.well-known/oauth-authorization-server", nil)
	if r.Status != 200 || r.JSON["issuer"] != o.issuer || r.JSON["token_endpoint"] != o.issuer+"/oauth/token" ||
		r.JSON["registration_endpoint"] != o.issuer+"/oauth/register" || r.JSON["authorization_endpoint"] != o.issuer+"/oauth/authorize" {
		t.Fatalf("server metadata: %d %s", r.Status, r.Raw)
	}
	if m := r.JSON["code_challenge_methods_supported"].([]any); len(m) != 1 || m[0] != "S256" {
		t.Errorf("PKCE methods: %v", m)
	}
	if strings.Contains(string(r.Raw), "approve:auto") {
		t.Error("approve:auto must not be offered")
	}
	// clients that append the issuer path (RFC 8414 section 3.1) reach the same document
	if r := o.do("GET", oauthBase+"/.well-known/oauth-authorization-server/nebula", nil); r.Status != 200 {
		t.Errorf("path-suffixed metadata: %d", r.Status)
	}
	r = o.do("GET", oauthBase+"/.well-known/oauth-protected-resource", nil)
	if r.Status != 200 || r.JSON["resource"] != o.issuer+"/mcp" || r.JSON["authorization_servers"].([]any)[0] != o.issuer {
		t.Fatalf("resource metadata: %d %s", r.Status, r.Raw)
	}
}

func TestOAuthDisabledServesNothing(t *testing.T) {
	e := newEnv(t, opts{base: oauthBase})
	for _, p := range []string{"/.well-known/oauth-authorization-server", "/oauth/authorize", "/oauth/token"} {
		if r := e.do("GET", oauthBase+p, nil); r.Status != 404 && r.Status != 405 {
			t.Errorf("%s answered %d with OAuth off", p, r.Status)
		}
	}
	if _, err := New(Config{DB: e.s.db, OAuth: &OAuthConfig{Issuer: "http://public.example.com"}}); err == nil {
		t.Error("an http issuer off loopback must be refused")
	}
}

func TestOAuthFullFlowGivesAScopedToken(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	ola, _ := o.login("ola", oauthPW)
	verifier, challenge := pkce()
	// the consent page names the client and the permissions, and sets strict headers
	page := o.authorize(authzParams{client: client, redirect: cbURL, challenge: challenge, method: "S256", scope: "read query admin"}, withCookie(cookieSession, ola.cookie))
	body := string(page.Raw)
	if page.Status != 200 || !strings.Contains(body, "Test MCP client") || !strings.Contains(body, "<code>read</code>") || !strings.Contains(body, "<code>query</code>") {
		t.Fatalf("consent page: %d %s", page.Status, body)
	}
	if strings.Contains(body, "<code>admin</code>") {
		t.Error("the editor was offered a scope they do not hold")
	}
	if csp := page.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || page.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("page headers: %v", page.Header)
	}
	code := o.obtainCode(client, cbURL, challenge, ola, "read query admin")
	tok := o.token(client, code, verifier, cbURL)
	if tok.Status != 200 || tok.JSON["token_type"] != "Bearer" || tok.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("token: %d %s", tok.Status, tok.Raw)
	}
	access := tok.JSON["access_token"].(string)
	if sc := tok.JSON["scope"].(string); sc != "read query" && sc != "query read" {
		t.Errorf("granted scope %q", sc)
	}
	me := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(access))
	if me.Status != 200 || !strings.HasPrefix(me.JSON["name"].(string), "token ") || me.JSON["tenant"] != "acme" {
		t.Fatalf("me with the OAuth token: %d %s", me.Status, me.Raw)
	}
	// it is an ordinary token: it shows up in the owner's token list and revoking it ends access
	list := o.do("GET", oauthBase+"/v1/tokens", nil, withCookie(cookieSession, ola.cookie))
	if !strings.Contains(string(list.Raw), "OAuth: Test MCP client") {
		t.Errorf("token not listed: %s", list.Raw)
	}
	// it cannot do more than granted: no admin surface
	if r := o.do("GET", oauthBase+"/v1/auth/users", nil, withBearer(access)); r.Status != 403 {
		t.Errorf("token reached the admin API: %d", r.Status)
	}
	// and it expires
	o.clk.Add(2 * time.Hour)
	if r := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(access)); r.Status != 401 {
		t.Errorf("expired token accepted: %d", r.Status)
	}
}

func TestOAuthRegistrationRejectsHostileRedirects(t *testing.T) {
	o := newOAuthEnv(t)
	for name, uris := range map[string][]string{
		"javascript":      {"javascript:alert(1)"},
		"data":            {"data:text/html,x"},
		"file":            {"file:///etc/passwd"},
		"plain http":      {"http://app.example.com/cb"},
		"http lookalike":  {"http://127.0.0.1.evil.example/cb"},
		"fragment":        {"https://app.example.com/cb#x"},
		"credentials":     {"https://user:pw@app.example.com/cb"},
		"wildcard":        {"https://*.example.com/cb"},
		"relative":        {"/cb"},
		"unlisted scheme": {"someapp://cb"},
		"empty list":      {},
		"blank":           {""},
		"one bad of two":  {cbURL, "ftp://x.example.com/f"},
		"too many":        {"https://a.example.com/1", "https://a.example.com/2", "https://a.example.com/3", "https://a.example.com/4", "https://a.example.com/5", "https://a.example.com/6", "https://a.example.com/7", "https://a.example.com/8", "https://a.example.com/9", "https://a.example.com/10", "https://a.example.com/11"},
	} {
		r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": uris})
		if r.Status != 400 || (r.JSON["error"] != "invalid_redirect_uri") {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": []string{cbURL}, "token_endpoint_auth_method": "client_secret_basic"}); r.Status != 400 {
		t.Errorf("confidential client accepted: %d", r.Status)
	}
	if r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": []string{cbURL}, "grant_types": []string{"implicit"}}); r.Status != 400 {
		t.Errorf("implicit grant accepted: %d", r.Status)
	}
	// what is allowed: https, loopback http and an operator allowed private scheme
	if r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": []string{cbURL, loopCB, "http://[::1]:8000/cb", "myapp.mcp://auth/cb"}}); r.Status != 201 {
		t.Errorf("valid registration: %d %s", r.Status, r.Raw)
	}
	if r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": []string{cbURL}, "client_name": strings.Repeat("x", 500)}); r.Status != 201 || len(r.JSON["client_name"].(string)) > 100 {
		t.Errorf("long name: %d %s", r.Status, r.Raw)
	}
}

func TestOAuthRegistrationIsCapped(t *testing.T) {
	o := newOAuthEnv(t)
	o.s.cfg.OAuth.MaxClients = 2
	o.register(cbURL)
	o.register(cbURL)
	if r := o.do("POST", oauthBase+"/oauth/register", map[string]any{"redirect_uris": []string{cbURL}}); r.Status != 503 {
		t.Errorf("registration beyond the cap: %d", r.Status)
	}
}

func TestOAuthAuthorizeRedirectURIAndRequestValidation(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL, loopCB)
	ola, _ := o.login("ola", oauthPW)
	_, ch := pkce()
	ok := authzParams{client: client, redirect: cbURL, challenge: ch, method: "S256", state: "s"}
	with := func(f func(*authzParams)) authzParams { p := ok; f(&p); return p }

	// problems with the client or the redirect URI are shown to the user and never redirected (no open redirect)
	for name, p := range map[string]authzParams{
		"unknown client":   with(func(p *authzParams) { p.client = "oc_nope" }),
		"other host":       with(func(p *authzParams) { p.redirect = "https://evil.example.net/callback" }),
		"suffix host":      with(func(p *authzParams) { p.redirect = "https://app.example.com.evil.example.net/callback" }),
		"extra path":       with(func(p *authzParams) { p.redirect = cbURL + "/../x" }),
		"extra query":      with(func(p *authzParams) { p.redirect = cbURL + "?next=https://evil.example.net" }),
		"scheme downgrade": with(func(p *authzParams) { p.redirect = "http://app.example.com/callback" }),
		"missing":          with(func(p *authzParams) { p.redirect = "" }),
		"case change":      with(func(p *authzParams) { p.redirect = "https://APP.example.com/callback" }),
		"loopback path":    with(func(p *authzParams) { p.redirect = "http://127.0.0.1:9/other" }),
		"loopback host":    with(func(p *authzParams) { p.redirect = "http://localhost:9/cb" }),
	} {
		r := o.authorize(p, withCookie(cookieSession, ola.cookie))
		if r.Status != 400 || r.Header.Get("Location") != "" {
			t.Errorf("%s: %d location=%q", name, r.Status, r.Header.Get("Location"))
		}
	}
	// a registered loopback redirect may use any port (RFC 8252)
	if r := o.authorize(with(func(p *authzParams) { p.redirect = "http://127.0.0.1:53124/cb" }), withCookie(cookieSession, ola.cookie)); r.Status != 200 {
		t.Errorf("loopback port: %d %s", r.Status, r.Raw)
	}
	// protocol problems go back to the (valid) redirect URI as errors
	for name, c := range map[string]struct {
		p    authzParams
		code string
	}{
		"no PKCE":          {with(func(p *authzParams) { p.challenge, p.method = "", "" }), "invalid_request"},
		"plain method":     {with(func(p *authzParams) { p.method = "plain" }), "invalid_request"},
		"no method":        {with(func(p *authzParams) { p.method = "" }), "invalid_request"},
		"short challenge":  {with(func(p *authzParams) { p.challenge = "abc" }), "invalid_request"},
		"implicit":         {with(func(p *authzParams) { p.rtype = "token" }), "unsupported_response_type"},
		"unknown scope":    {with(func(p *authzParams) { p.scope = "read root" }), "invalid_scope"},
		"approve:auto":     {with(func(p *authzParams) { p.scope = "read approve:auto" }), "invalid_scope"},
		"foreign resource": {with(func(p *authzParams) { p.resource = "https://other.example.net/mcp" }), "invalid_target"},
	} {
		r := o.authorize(c.p, withCookie(cookieSession, ola.cookie))
		loc, _ := url.Parse(r.Header.Get("Location"))
		if r.Status != 302 || loc == nil || loc.Query().Get("error") != c.code || loc.Query().Get("state") != "s" || !strings.HasPrefix(loc.String(), cbURL) {
			t.Errorf("%s: %d %q", name, r.Status, r.Header.Get("Location"))
		}
	}
	// a user who holds none of the requested scopes is told so, not given an empty grant
	vic, _ := o.login("vic", "a-long-password-vic")
	r := o.authorize(with(func(p *authzParams) { p.scope = "admin write" }), withCookie(cookieSession, vic.cookie))
	if loc, _ := url.Parse(r.Header.Get("Location")); r.Status != 302 || loc.Query().Get("error") != "access_denied" {
		t.Errorf("no grantable scope: %d %q", r.Status, r.Header.Get("Location"))
	}
}

func TestOAuthPKCEDowngradeAndWrongVerifier(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	ola, _ := o.login("ola", oauthPW)

	// answering with the challenge instead of the verifier (a plain-method downgrade) fails
	v, ch := pkce()
	code := o.obtainCode(client, cbURL, ch, ola, "read")
	if r := o.token(client, code, ch, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Fatalf("challenge used as verifier: %d %s", r.Status, r.Raw)
	}
	// the failed attempt burned the code: even the right verifier does not work afterwards
	if r := o.token(client, code, v, cbURL); r.Status != 400 {
		t.Errorf("code survived a failed attempt: %d", r.Status)
	}
	// a verifier from a different flow
	_, ch2 := pkce()
	other, _ := pkce()
	code = o.obtainCode(client, cbURL, ch2, ola, "read")
	if r := o.token(client, code, other, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Errorf("foreign verifier: %d %s", r.Status, r.Raw)
	}
	// no verifier, or a malformed one, is refused before touching the code
	v3, ch3 := pkce()
	code = o.obtainCode(client, cbURL, ch3, ola, "read")
	for _, bad := range []string{"", "short", strings.Repeat("a", 200), strings.Repeat("a", 50) + " "} {
		if r := o.token(client, code, bad, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_request" {
			t.Errorf("verifier %q: %d %s", bad, r.Status, r.Raw)
		}
	}
	if r := o.token(client, code, v3, cbURL); r.Status != 200 {
		t.Errorf("a malformed attempt must not burn the code: %d %s", r.Status, r.Raw)
	}
}

func TestOAuthCodeReplayRevokesTheToken(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	ola, _ := o.login("ola", oauthPW)
	v, ch := pkce()
	code := o.obtainCode(client, cbURL, ch, ola, "read query")
	first := o.token(client, code, v, cbURL)
	if first.Status != 200 {
		t.Fatalf("first redemption: %d %s", first.Status, first.Raw)
	}
	access := first.JSON["access_token"].(string)
	if r := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(access)); r.Status != 200 {
		t.Fatalf("token should work: %d", r.Status)
	}
	if r := o.token(client, code, v, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Fatalf("replay: %d %s", r.Status, r.Raw)
	}
	if r := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(access)); r.Status != 401 {
		t.Errorf("the token issued from a replayed code is still valid: %d", r.Status)
	}
}

func TestOAuthTokenEndpointBindsCodeToClientRedirectAndTime(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL, loopCB)
	attacker := o.register(cbURL)
	ola, _ := o.login("ola", oauthPW)
	redeem := func(mut func(client, redirect *string, form url.Values)) resp {
		v, ch := pkce()
		code := o.obtainCode(client, cbURL, ch, ola, "read")
		c, ru := client, cbURL
		form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {v}}
		mut(&c, &ru, form)
		form.Set("client_id", c)
		form.Set("redirect_uri", ru)
		r := o.post("/oauth/token", form)
		return r
	}
	for name, mut := range map[string]func(*string, *string, url.Values){
		"another client":       func(c, ru *string, f url.Values) { *c = attacker },
		"another redirect uri": func(c, ru *string, f url.Values) { *ru = loopCB },
		"no redirect uri":      func(c, ru *string, f url.Values) { *ru = "" },
		"implicit grant":       func(c, ru *string, f url.Values) { f.Set("grant_type", "implicit") },
		"password grant":       func(c, ru *string, f url.Values) { f.Set("grant_type", "password") },
		"refresh grant":        func(c, ru *string, f url.Values) { f.Set("grant_type", "refresh_token") },
	} {
		if r := redeem(mut); r.Status != 400 {
			t.Errorf("%s: %d %s", name, r.Status, r.Raw)
		}
	}
	// expired code
	v, ch := pkce()
	code := o.obtainCode(client, cbURL, ch, ola, "read")
	o.clk.Add(2 * time.Minute)
	if r := o.token(client, code, v, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Errorf("expired code: %d %s", r.Status, r.Raw)
	}
	// a made up code
	if r := o.token(client, "nbc_"+strings.Repeat("a", 43), v, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Errorf("unknown code: %d %s", r.Status, r.Raw)
	}
	// only form posts are accepted, and only POST
	r, _ := http.NewRequest("POST", o.ts.URL+oauthBase+"/oauth/token", strings.NewReader(`{"grant_type":"authorization_code"}`))
	r.Header.Set("Content-Type", "application/json")
	if res, _ := o.cl.Do(r); res.StatusCode != 400 {
		t.Errorf("json body: %d", res.StatusCode)
	}
	if g := o.do("GET", oauthBase+"/oauth/token?grant_type=authorization_code", nil); g.Status != 405 && g.Status != 404 {
		t.Errorf("GET token: %d", g.Status)
	}
}

func TestOAuthConsentCannotBeForgedOrReplayed(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	ola, _ := o.login("ola", oauthPW)
	vic, _ := o.login("vic", "a-long-password-vic")
	_, ch := pkce()
	p := authzParams{client: client, redirect: cbURL, challenge: ch, method: "S256", state: "s", scope: "read"}
	page := o.authorize(p, withCookie(cookieSession, ola.cookie))
	form := string(formTokenRe.FindSubmatch(page.Raw)[1])
	approve := url.Values{"form_token": {form}, "decision": {"approve"}}

	// another user's session cannot use the form
	if r := o.post("/oauth/authorize", approve, withCookie(cookieSession, vic.cookie)); r.Status != 400 || r.Header.Get("Location") != "" {
		t.Errorf("another user's session: %d", r.Status)
	}
	// the failed attempt consumed it; so even the right user must start over
	if r := o.post("/oauth/authorize", approve, withCookie(cookieSession, ola.cookie)); r.Status != 400 {
		t.Errorf("form usable after a failed attempt: %d", r.Status)
	}
	// no session at all
	page = o.authorize(p, withCookie(cookieSession, ola.cookie))
	form = string(formTokenRe.FindSubmatch(page.Raw)[1])
	approve.Set("form_token", form)
	if r := o.post("/oauth/authorize", approve); r.Status != 400 {
		t.Errorf("anonymous approve: %d", r.Status)
	}
	// a cross-site page posting the form is refused (and the form is still usable by the real page)
	page = o.authorize(p, withCookie(cookieSession, ola.cookie))
	approve.Set("form_token", string(formTokenRe.FindSubmatch(page.Raw)[1]))
	if r := o.post("/oauth/authorize", approve, withCookie(cookieSession, ola.cookie), withHeader("Origin", "https://evil.example.net")); r.Status != 400 {
		t.Errorf("cross-origin approve: %d", r.Status)
	}
	if r := o.post("/oauth/authorize", approve, withCookie(cookieSession, ola.cookie), withHeader("Sec-Fetch-Site", "cross-site")); r.Status != 400 {
		t.Errorf("cross-site approve: %d", r.Status)
	}
	// a made up form token
	if r := o.post("/oauth/authorize", url.Values{"form_token": {"x"}, "decision": {"approve"}}, withCookie(cookieSession, ola.cookie)); r.Status != 400 {
		t.Errorf("forged token: %d", r.Status)
	}
	// deny reports access_denied and issues no code
	d := o.consent(p, "deny", ola)
	if loc, _ := url.Parse(d.Header.Get("Location")); d.Status != 302 || loc.Query().Get("error") != "access_denied" || loc.Query().Get("code") != "" {
		t.Errorf("deny: %d %q", d.Status, d.Header.Get("Location"))
	}
	// the form expires
	page = o.authorize(p, withCookie(cookieSession, ola.cookie))
	approve.Set("form_token", string(formTokenRe.FindSubmatch(page.Raw)[1]))
	o.clk.Add(11 * time.Minute)
	if r := o.post("/oauth/authorize", approve, withCookie(cookieSession, ola.cookie)); r.Status != 400 {
		t.Errorf("expired form: %d", r.Status)
	}
}

func TestOAuthCrossTenant(t *testing.T) {
	o := newOAuthEnv(t)
	if _, err := o.s.CreateUser(t.Context(), "globex", "gina", "gina-long-password", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	client := o.register(cbURL) // clients are global; users and tokens are not
	ola, _ := o.login("ola", oauthPW)
	gina, r := o.login("gina", "gina-long-password", withHost("globex.test"))
	if r.Status != 200 {
		t.Fatalf("globex login: %d %s", r.Status, r.Raw)
	}
	v, ch := pkce()
	codeA := o.obtainCode(client, cbURL, ch, ola, "read query")
	v2, ch2 := pkce()
	codeG := o.obtainCode(client, cbURL, ch2, gina, "read query")
	ta, tg := o.token(client, codeA, v, cbURL), o.token(client, codeG, v2, cbURL)
	if ta.Status != 200 || tg.Status != 200 {
		t.Fatalf("tokens: %d %d", ta.Status, tg.Status)
	}
	meA := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(ta.JSON["access_token"].(string)))
	meG := o.do("GET", oauthBase+"/v1/auth/me", nil, withBearer(tg.JSON["access_token"].(string)))
	if meA.JSON["tenant"] != "acme" || meG.JSON["tenant"] != "globex" {
		t.Fatalf("tenants: %v %v", meA.JSON["tenant"], meG.JSON["tenant"])
	}
	// a session of tenant acme cannot redeem a consent form shown to a globex user
	_, ch3 := pkce()
	p := authzParams{client: client, redirect: cbURL, challenge: ch3, method: "S256", scope: "read"}
	page := o.authorize(p, withCookie(cookieSession, gina.cookie))
	form := string(formTokenRe.FindSubmatch(page.Raw)[1])
	if r := o.post("/oauth/authorize", url.Values{"form_token": {form}, "decision": {"approve"}}, withCookie(cookieSession, ola.cookie)); r.Status != 400 {
		t.Errorf("cross-tenant form use: %d", r.Status)
	}
	// each tenant sees only its own OAuth tokens
	la := string(o.do("GET", oauthBase+"/v1/tokens?all=true", nil, withCookie(cookieSession, ola.cookie)).Raw)
	lg := string(o.do("GET", oauthBase+"/v1/tokens", nil, withCookie(cookieSession, gina.cookie)).Raw)
	if strings.Count(la, "OAuth: Test MCP client") != 1 || strings.Count(lg, "OAuth: Test MCP client") != 1 {
		t.Errorf("token listing leaked across tenants:\n%s\n%s", la, lg)
	}
}

func TestOAuthLoginFlowAndDisabledUser(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	_, ch := pkce()
	p := authzParams{client: client, redirect: cbURL, challenge: ch, method: "S256", state: "s", scope: "read"}
	// signed out: a login form that resumes the same request
	page := o.authorize(p)
	if page.Status != 200 || !strings.Contains(string(page.Raw), `action="`+oauthBase+`/oauth/login"`) || strings.Contains(string(page.Raw), "form_token") {
		t.Fatalf("login page: %d %s", page.Status, page.Raw)
	}
	q := o.query(p)
	bad := o.post("/oauth/login", url.Values{"return": {q}, "username": {"ola"}, "password": {"wrong"}})
	if bad.Status != 401 || bad.cookie(cookieSession) != nil {
		t.Errorf("bad password: %d", bad.Status)
	}
	good := o.post("/oauth/login", url.Values{"return": {q}, "username": {"ola"}, "password": {oauthPW}})
	loc := good.Header.Get("Location")
	if good.Status != 303 || !strings.HasPrefix(loc, oauthBase+"/oauth/authorize?") || good.cookie(cookieSession) == nil {
		t.Fatalf("login: %d %q", good.Status, loc)
	}
	// the login form cannot be used to bounce a user to an arbitrary place: the resumed request must be valid
	evil := p
	evil.redirect = "https://evil.example.net/cb"
	if r := o.post("/oauth/login", url.Values{"return": {o.query(evil)}, "username": {"ola"}, "password": {oauthPW}}); r.Status != 400 || r.Header.Get("Location") != "" {
		t.Errorf("login with an unregistered redirect: %d %q", r.Status, r.Header.Get("Location"))
	}
	if r := o.post("/oauth/login", url.Values{"return": {q}, "username": {"ola"}, "password": {oauthPW}}, withHeader("Origin", "https://evil.example.net")); r.Status != 400 {
		t.Errorf("cross-origin login: %d", r.Status)
	}
	// a user disabled between consent and redemption gets nothing
	ola := session{cookie: good.cookie(cookieSession).Value}
	v, ch2 := pkce()
	code := o.obtainCode(client, cbURL, ch2, ola, "read")
	admin, _ := o.login("root", adminPW)
	users := o.do("GET", oauthBase+"/v1/auth/users", nil, admin.opts()...)
	var id string
	for _, u := range users.JSON["items"].([]any) {
		if m := u.(map[string]any); m["username"] == "ola" {
			id = m["id"].(string)
		}
	}
	dis := true
	if _, err := o.s.UpdateUser(t.Context(), "acme", id, UserPatch{Disabled: &dis}); err != nil {
		t.Fatal(err)
	}
	if r := o.token(client, code, v, cbURL); r.Status != 400 || r.JSON["error"] != "invalid_grant" {
		t.Errorf("disabled user redeemed a code: %d %s", r.Status, r.Raw)
	}
}
