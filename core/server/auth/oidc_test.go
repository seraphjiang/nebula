package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/auth/oidctest"
)

type oidcEnv struct {
	*env
	idp *oidctest.Provider
}

func newOIDC(t *testing.T, mut func(*OIDCConfig)) *oidcEnv {
	t.Helper()
	idp, err := oidctest.Start("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(idp.Close)
	idp.SetUser("default", map[string]any{"sub": "idp-user-1", "email": "ann@corp.example", "email_verified": true, "groups": []string{"ops", "everyone"}})
	e := newEnv(t, opts{base: "/nb", mutate: func(c *Config, url string) {
		oc := &OIDCConfig{Issuer: idp.URL, ClientID: idp.ClientID, ClientSecret: idp.ClientSecret, RedirectURL: url + "/nb/auth/oidc/callback"}
		if mut != nil {
			mut(oc)
		}
		c.OIDC = oc
	}})
	return &oidcEnv{e, idp}
}

// browse walks the login: /auth/oidc/login -> issuer -> callback. It returns the callback response and the
// cookies the browser held (flow cookie only).
func (o *oidcEnv) browse(extra ...reqOpt) (resp, string) {
	o.t.Helper()
	r := o.do("GET", "/nb/auth/oidc/login?return_to=/nb/ext", nil, extra...)
	if r.Status != 302 {
		o.t.Fatalf("oidc login start: %d %s", r.Status, r.Raw)
	}
	flow := r.cookie(cookieFlow)
	if flow == nil || !flow.HttpOnly || flow.Path != "/nb/" {
		o.t.Fatalf("flow cookie: %+v", flow)
	}
	// issuer round trip (no redirects followed automatically)
	hr, err := o.cl.Get(r.Header.Get("Location"))
	if err != nil {
		o.t.Fatal(err)
	}
	hr.Body.Close()
	if hr.StatusCode != 302 {
		o.t.Fatalf("issuer: %d", hr.StatusCode)
	}
	cb, _ := url.Parse(hr.Header.Get("Location"))
	return o.do("GET", cb.RequestURI(), nil, withCookie(cookieFlow, flow.Value)), flow.Value
}

func TestOIDCLoginHappyPathAndPKCE(t *testing.T) {
	o := newOIDC(t, nil)
	admin := func() {}
	_ = admin
	// operator maps the IdP group "ops" to editor
	if _, err := o.s.CreateUser(t.Context(), "acme", "seed", "seed-long-password", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	if err := o.s.PutGroupMapping(t.Context(), "acme", "ops", "editor"); err != nil {
		t.Fatal(err)
	}
	cb, _ := o.browse()
	if cb.Status != 302 || cb.Header.Get("Location") != "/nb/ext" {
		t.Fatalf("callback: %d %s", cb.Status, cb.Raw)
	}
	c := cb.cookie(cookieSession)
	if c == nil || !c.HttpOnly || c.Path != "/nb/" || !c.Secure {
		t.Fatalf("session cookie: %+v", c)
	}
	me := o.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, c.Value))
	if me.Status != 200 || me.JSON["name"] != "ann@corp.example" || me.JSON["tenant"] != "acme" {
		t.Fatalf("me: %d %s", me.Status, me.Raw)
	}
	roles := me.JSON["roles"].([]any)
	if len(roles) != 2 { // default viewer + group-mapped editor
		t.Fatalf("group to role mapping: %v", roles)
	}
	scopes := me.JSON["scopes"].([]any)
	if len(scopes) != 4 {
		t.Fatalf("scopes: %v", scopes)
	}
	// the request and the exchange used PKCE S256 and the verifier matches the challenge
	ar, tf := o.idp.AuthRequests()[0], o.idp.TokenForms()[0]
	if ar.Get("code_challenge_method") != "S256" || ar.Get("code_challenge") == "" || ar.Get("state") == "" || ar.Get("nonce") == "" {
		t.Fatalf("authorization request lacks PKCE/state/nonce: %v", ar)
	}
	if pkceChallenge(tf.Get("code_verifier")) != ar.Get("code_challenge") {
		t.Fatal("verifier does not match challenge")
	}
	if ar.Get("redirect_uri") != o.s.oidc.cfg.RedirectURL || !strings.Contains(ar.Get("scope"), "openid") {
		t.Fatalf("authorization request: %v", ar)
	}
	// removing the mapping drops the privilege immediately, no re-login needed
	o.s.DeleteGroupMapping(t.Context(), "acme", "ops", "editor")
	me = o.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, c.Value))
	if sc := me.JSON["scopes"].([]any); len(sc) != 2 {
		t.Fatalf("mapping removal not effective: %v", sc)
	}
	// the OIDC user has no password and can't be reached by local login
	if _, r := o.login("ann@corp.example", ""); r.Status == 200 {
		t.Fatal("external user logged in locally")
	}
}

func TestOIDCRejections(t *testing.T) {
	cases := map[string]oidctest.Misbehave{
		"state mismatch":   {StateOverride: "attacker-state"},
		"nonce mismatch":   {WrongNonce: true},
		"missing nonce":    {DropNonce: true},
		"PKCE mismatch":    {ChallengeMutator: func(string) string { return "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" }},
		"forged signature": {ForgeSignature: true},
		"expired id_token": {Expired: true},
		"wrong audience":   {WrongAudience: true},
		"wrong issuer":     {WrongIssuer: true},
		"alg none":         {AlgNone: true},
	}
	for name, m := range cases {
		t.Run(name, func(t *testing.T) {
			o := newOIDC(t, nil)
			o.idp.Set(m)
			cb, _ := o.browse()
			if cb.Status != 403 && cb.Status != 502 {
				t.Fatalf("%s accepted: %d %s", name, cb.Status, cb.Raw)
			}
			if cb.cookie(cookieSession) != nil {
				t.Fatalf("%s: a session was issued", name)
			}
			var n int
			o.s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE ext_issuer<>''`).Scan(&n)
			if n != 0 {
				t.Fatalf("%s: a user was provisioned", name)
			}
		})
	}
}

func TestOIDCFlowBinding(t *testing.T) {
	o := newOIDC(t, nil)
	// replay: the same callback twice
	first, flow := o.browse()
	if first.Status != 302 {
		t.Fatalf("first: %d %s", first.Status, first.Raw)
	}
	ar := o.idp.AuthRequests()[0]
	replay := o.do("GET", "/nb/auth/oidc/callback?code=anything&state="+url.QueryEscape(ar.Get("state")), nil, withCookie(cookieFlow, flow))
	if replay.Status != 403 {
		t.Fatalf("replayed flow: %d", replay.Status)
	}
	// login CSRF: a callback without the browser's flow cookie (attacker's code injected into the victim's browser)
	r := o.do("GET", "/nb/auth/oidc/login", nil)
	loc, _ := o.cl.Get(r.Header.Get("Location"))
	loc.Body.Close()
	cb, _ := url.Parse(loc.Header.Get("Location"))
	if x := o.do("GET", cb.RequestURI(), nil); x.Status != 403 || x.cookie(cookieSession) != nil {
		t.Fatalf("callback without flow cookie: %d", x.Status)
	}
	// a flow cookie from a different login does not match the state
	r2 := o.do("GET", "/nb/auth/oidc/login", nil)
	if x := o.do("GET", cb.RequestURI(), nil, withCookie(cookieFlow, r2.cookie(cookieFlow).Value)); x.Status != 403 {
		t.Fatalf("mixed-up flow: %d", x.Status)
	}
	// expired flow
	r3 := o.do("GET", "/nb/auth/oidc/login", nil)
	loc3, _ := o.cl.Get(r3.Header.Get("Location"))
	loc3.Body.Close()
	cb3, _ := url.Parse(loc3.Header.Get("Location"))
	o.clk.Add(11 * time.Minute)
	if x := o.do("GET", cb3.RequestURI(), nil, withCookie(cookieFlow, r3.cookie(cookieFlow).Value)); x.Status != 403 {
		t.Fatalf("expired flow: %d", x.Status)
	}
	// the issuer reporting an error
	if x := o.do("GET", "/nb/auth/oidc/callback?error=access_denied", nil); x.Status != 403 {
		t.Fatalf("error callback: %d", x.Status)
	}
	// state and nonce are secret per flow and not reused
	r4 := o.do("GET", "/nb/auth/oidc/login", nil)
	if r4.Header.Get("Location") == r.Header.Get("Location") {
		t.Fatal("authorization URL repeated")
	}
}

func TestOIDCReturnToIsLocalOnly(t *testing.T) {
	for in, want := range map[string]string{
		"": "/nb/", "/ext/x": "/nb/ext/x", "/nb/ext": "/nb/ext", "//evil.example": "/nb/", "https://evil.example": "/nb/",
		"/\\evil.example": "/nb/", "/ok\r\nSet-Cookie: x=1": "/nb/",
	} {
		if got := safeReturnTo(in, "/nb"); got != want {
			t.Errorf("safeReturnTo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestOIDCTenantResolution(t *testing.T) {
	// by claim, through a map
	o := newOIDC(t, func(c *OIDCConfig) {
		c.TenantClaim = "org"
		c.TenantMap = map[string]string{"Globex Inc": "globex", "Acme": "acme"}
	})
	o.idp.SetUser("default", map[string]any{"sub": "s1", "email": "a@x.example", "org": "Globex Inc"})
	cb, _ := o.browse()
	me := o.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, cb.cookie(cookieSession).Value))
	if me.JSON["tenant"] != "globex" {
		t.Fatalf("tenant from claim: %s", me.Raw)
	}
	// a claim naming an unknown tenant, or none, is refused (fail closed, no fallback to default)
	for name, claims := range map[string]map[string]any{
		"unknown": {"sub": "s2", "org": "Initech"},
		"missing": {"sub": "s3"},
	} {
		o.idp.SetUser("default", claims)
		if cb, _ := o.browse(); cb.Status != 403 || cb.cookie(cookieSession) != nil {
			t.Errorf("%s tenant claim: %d", name, cb.Status)
		}
	}
	// same subject in two tenants is two users
	o.idp.SetUser("default", map[string]any{"sub": "s1", "email": "a@x.example", "org": "Acme"})
	cb2, _ := o.browse()
	me2 := o.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, cb2.cookie(cookieSession).Value))
	if me2.JSON["tenant"] != "acme" || me2.JSON["id"] == me.JSON["id"] {
		t.Fatalf("tenants must not share users: %s %s", me.Raw, me2.Raw)
	}
	// a session of one tenant cannot read the other tenant's tokens
	tok := o.do("POST", "/nb/v1/tokens", map[string]any{"scopes": []string{"read"}}, withCookie(cookieSession, cb.cookie(cookieSession).Value),
		withHeader(headerCSRF, cb.cookie(cookieCSRF).Value))
	if tok.Status != 201 {
		t.Fatalf("token: %d %s", tok.Status, tok.Raw)
	}
	l := o.do("GET", "/nb/v1/tokens?all=true", nil, withCookie(cookieSession, cb2.cookie(cookieSession).Value))
	if len(l.JSON["items"].([]any)) != 0 {
		t.Fatalf("cross-tenant token list: %s", l.Raw)
	}

	// by email domain (requires a verified address)
	o2 := newOIDC(t, func(c *OIDCConfig) { c.EmailDomainTenants = map[string]string{"globex.example": "globex"} })
	o2.idp.SetUser("default", map[string]any{"sub": "s9", "email": "bob@globex.example", "email_verified": true})
	cb3, _ := o2.browse()
	if m := o2.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, cb3.cookie(cookieSession).Value)); m.JSON["tenant"] != "globex" {
		t.Fatalf("email domain: %s", m.Raw)
	}
	o2.idp.SetUser("default", map[string]any{"sub": "s10", "email": "eve@globex.example", "email_verified": false})
	if cb, _ := o2.browse(); cb.Status != 403 {
		t.Fatalf("unverified email must not select a tenant: %d", cb.Status)
	}
}

func TestOIDCDoesNotLinkByEmailToLocalAccounts(t *testing.T) {
	o := newOIDC(t, nil)
	if _, err := o.s.CreateUser(t.Context(), "acme", "ann@corp.example", "ann-long-password", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	cb, _ := o.browse()
	me := o.do("GET", "/nb/v1/auth/me", nil, withCookie(cookieSession, cb.cookie(cookieSession).Value))
	if me.Status != 200 || len(me.JSON["scopes"].([]any)) != 2 || me.JSON["name"] == "ann@corp.example" {
		t.Fatalf("an IdP identity must not inherit a local admin account by email: %s", me.Raw)
	}
}

func TestOIDCDiscoveryMustMatchIssuer(t *testing.T) {
	o := newOIDC(t, func(c *OIDCConfig) { c.Issuer = c.Issuer + "/" }) // configured issuer differs from the document's
	if r := o.do("GET", "/nb/auth/oidc/login", nil); r.Status != 502 {
		t.Fatalf("issuer mismatch must fail: %d", r.Status)
	}
	if _, err := newOIDCClient(OIDCConfig{Issuer: "http://idp.example.com", ClientID: "x", RedirectURL: "https://a/b"}, time.Now); err == nil {
		t.Fatal("plain http issuer on a non-loopback host must be refused")
	}
}

func TestOIDCDisabledGroupedUserRefused(t *testing.T) {
	o := newOIDC(t, nil)
	cb, _ := o.browse()
	if cb.Status != 302 {
		t.Fatal(cb.Status)
	}
	var id string
	o.s.db.QueryRow(`SELECT id FROM users WHERE ext_issuer<>''`).Scan(&id)
	dis := true
	o.s.UpdateUser(t.Context(), "acme", id, UserPatch{Disabled: &dis})
	if again, _ := o.browse(); again.Status != 403 {
		t.Fatalf("disabled external user logged in: %d", again.Status)
	}
}

// --- JWT unit tests against a fixed JWKS ---

func TestJWTAlgorithmConfusionAndTamper(t *testing.T) {
	o := newOIDC(t, nil)
	_, keys, err := o.s.oidc.discovery(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	mk := func(alg string, claims map[string]any, sig []byte) string {
		h, _ := json.Marshal(map[string]string{"alg": alg, "kid": "k1"})
		c, _ := json.Marshal(claims)
		s := b64(h) + "." + b64(c)
		if sig == nil {
			m := hmac.New(sha256.New, []byte("public-key-bytes"))
			m.Write([]byte(s))
			sig = m.Sum(nil)
		}
		return s + "." + b64(sig)
	}
	claims := map[string]any{"iss": o.idp.URL, "sub": "x", "aud": o.idp.ClientID}
	for name, tok := range map[string]string{
		"HS256 with public key as secret": mk("HS256", claims, nil),
		"alg none":                        mk("none", claims, []byte{}),
		"garbage":                         "a.b.c",
		"two parts":                       "a.b",
		"RS256 with junk signature":       mk("RS256", claims, []byte("junk")),
		"ES256 against an RSA key":        mk("ES256", claims, make([]byte, 64)),
	} {
		if _, err := keys.verifyJWT(t.Context(), tok); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// claim checks
	c := &idClaims{Issuer: o.idp.URL, Sub: "x", Aud: []string{o.idp.ClientID}, Exp: float64(time.Now().Add(time.Minute).Unix()), Nonce: "n"}
	if err := o.s.oidc.checkClaims(c, "n"); err != nil {
		t.Fatalf("valid claims rejected: %v", err)
	}
	for name, mod := range map[string]func(*idClaims){
		"expired":       func(c *idClaims) { c.Exp = float64(time.Now().Add(-time.Hour).Unix()) },
		"no exp":        func(c *idClaims) { c.Exp = 0 },
		"future iat":    func(c *idClaims) { c.Iat = float64(time.Now().Add(time.Hour).Unix()) },
		"nbf":           func(c *idClaims) { c.Nbf = float64(time.Now().Add(time.Hour).Unix()) },
		"aud":           func(c *idClaims) { c.Aud = []string{"other"} },
		"multi aud/azp": func(c *idClaims) { c.Aud = []string{o.idp.ClientID, "other"} },
		"iss":           func(c *idClaims) { c.Issuer = "http://other" },
		"nonce":         func(c *idClaims) { c.Nonce = "m" },
		"sub":           func(c *idClaims) { c.Sub = "" },
	} {
		x := *c
		mod(&x)
		if err := o.s.oidc.checkClaims(&x, "n"); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

var _ = http.StatusOK
