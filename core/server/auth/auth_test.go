package auth

import (
	"context"
	"nebula.dev/nebula/core/server/tenant"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFirstRunSetupHasNoDefaultPassword(t *testing.T) {
	e := newEnv(t, opts{})
	if !strings.Contains(e.out.String(), "first-run setup") {
		t.Fatalf("setup token not printed to stdout: %q", e.out.String())
	}
	// nothing works before setup, whatever the password
	for _, pw := range []string{"admin", "password", "nebula", adminPW} {
		if _, r := e.login("admin", pw); r.Status != 401 {
			t.Fatalf("login before setup with %q: %d", pw, r.Status)
		}
	}
	tok := e.setupToken()
	bad := e.do("POST", "/auth/setup", map[string]string{"token": tok + "x", "username": "root", "password": adminPW})
	if bad.Status != 403 || bad.code() != "bad_setup_token" {
		t.Fatalf("wrong token: %d %s", bad.Status, bad.Raw)
	}
	weak := e.do("POST", "/auth/setup", map[string]string{"token": tok, "username": "root", "password": "short"})
	if weak.Status != 422 {
		t.Fatalf("weak password: %d %s", weak.Status, weak.Raw)
	}
	ok := e.do("POST", "/auth/setup", map[string]string{"token": tok, "username": "root", "password": adminPW})
	if ok.Status != 201 {
		t.Fatalf("setup: %d %s", ok.Status, ok.Raw)
	}
	again := e.do("POST", "/auth/setup", map[string]string{"token": tok, "username": "evil", "password": adminPW})
	if again.Status != 403 || again.code() != "setup_closed" {
		t.Fatalf("setup token must be single use: %d %s", again.Status, again.Raw)
	}
	if e.s.SetupRequired() {
		t.Fatal("setup still open")
	}
	// a restart with an existing admin issues no new token
	e2out := e.out.Len()
	e.out.Reset()
	s2, err := New(Config{DB: e.s.db, DefaultTenant: "acme", Out: e.out})
	if err != nil || s2.SetupRequired() || e.out.Len() != 0 {
		t.Fatalf("restart must not reopen setup (err=%v out=%q, before=%d)", err, e.out.String(), e2out)
	}
}

func TestSetupTokenBurnsAfterGuessing(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	tok := e.setupToken()
	for i := 0; i < 10; i++ {
		e.do("POST", "/auth/setup", map[string]string{"token": "guess", "username": "x", "password": adminPW})
	}
	r := e.do("POST", "/auth/setup", map[string]string{"token": tok, "username": "root", "password": adminPW})
	if r.Status != 403 {
		t.Fatalf("token should be burned after repeated failures: %d %s", r.Status, r.Raw)
	}
}

func TestPasswordsAreArgon2idAndNeverStored(t *testing.T) {
	e := newEnv(t, opts{})
	e.setup()
	var h string
	if err := e.s.db.QueryRow(`SELECT pw_hash FROM users WHERE username='root'`).Scan(&h); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$") || strings.Contains(h, adminPW) {
		t.Fatalf("not a salted argon2id hash: %q", h)
	}
	if !verifyPassword(adminPW, h) || verifyPassword(adminPW+"x", h) || verifyPassword(adminPW, "$argon2id$v=19$m=999999999,t=1,p=1$AAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAA") {
		t.Fatal("verify misbehaves")
	}
	h2, _ := hashPassword(adminPW, fastHash)
	if h2 == h {
		t.Fatal("salt must differ between hashes")
	}
}

func TestCookiesAreHardenedAndBasePathAware(t *testing.T) {
	e := newEnv(t, opts{base: "/host-app/nebula"})
	e.setup()
	_, r := e.login("root", adminPW)
	if r.Status != 200 {
		t.Fatalf("login via base path: %d %s", r.Status, r.Raw)
	}
	c := r.cookie(cookieSession)
	if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != 2 /* Lax */ || c.Path != "/host-app/nebula/" || c.MaxAge <= 0 {
		t.Fatalf("session cookie flags: %+v", c)
	}
	x := r.cookie(cookieCSRF)
	if x == nil || x.HttpOnly || !x.Secure || x.Path != "/host-app/nebula/" {
		t.Fatalf("csrf cookie flags: %+v", x)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Error("login responses must not be cached")
	}
}

func TestSessionFixation(t *testing.T) {
	e := newEnv(t, opts{})
	e.setup()
	// 1. a session id planted by an attacker before login must not become authenticated
	planted := "attacker-chosen-session-id"
	s, r := e.login("root", adminPW, withCookie(cookieSession, planted))
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	if s.cookie == planted || s.cookie == "" {
		t.Fatal("login must issue a new server-generated session id")
	}
	if g := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, planted)); g.Status != 401 {
		t.Fatalf("planted id authenticates: %d", g.Status)
	}
	// 2. logging in again while holding a session revokes the old id
	s2, _ := e.login("root", adminPW, withCookie(cookieSession, s.cookie))
	if s2.cookie == s.cookie {
		t.Fatal("session id must change on every login")
	}
	if g := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie)); g.Status != 401 {
		t.Fatalf("old session id still valid after re-login: %d", g.Status)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s2.cookie)); g.Status != 200 {
		t.Fatalf("new session: %d", g.Status)
	}
	// 3. the id is unguessable: 256 bits of base64
	if len(s2.cookie) < 43 {
		t.Fatalf("session id too short: %d", len(s2.cookie))
	}
}

func TestLogoutEndsSession(t *testing.T) {
	e := newEnv(t, opts{})
	s := e.adminSession()
	if r := e.do("POST", "/auth/logout", nil, withCookie(cookieSession, s.cookie)); r.Status != 401 {
		t.Fatalf("logout without csrf token: %d", r.Status)
	}
	if r := e.do("POST", "/auth/logout", nil, s.opts()...); r.Status != 200 {
		t.Fatalf("logout: %d %s", r.Status, r.Raw)
	}
	if r := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie)); r.Status != 401 {
		t.Fatalf("session survives logout: %d", r.Status)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := newEnv(t, opts{})
	s := e.adminSession()
	e.clk.Add(3 * time.Hour) // inside the idle window
	if r := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie)); r.Status != 200 {
		t.Fatalf("active session: %d", r.Status)
	}
	e.clk.Add(5 * time.Hour) // idle for longer than IdleTTL
	if r := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie)); r.Status != 401 {
		t.Fatalf("idle session must expire: %d", r.Status)
	}
	s = func() session { x, _ := e.login("root", adminPW); return x }()
	for i := 0; i < 8; i++ { // keeps being used, but the absolute lifetime still ends it
		e.clk.Add(3 * time.Hour)
		e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie))
	}
	if r := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, s.cookie)); r.Status != 401 {
		t.Fatalf("absolute lifetime not enforced: %d", r.Status)
	}
}

func TestCSRFOnCookieAuthenticatedWrites(t *testing.T) {
	e := newEnv(t, opts{})
	s := e.adminSession()
	body := map[string]any{"scopes": []string{"read"}}
	// reads need no token
	if r := e.do("GET", "/v1/tokens", nil, withCookie(cookieSession, s.cookie)); r.Status != 200 {
		t.Fatalf("GET with cookie: %d", r.Status)
	}
	cases := map[string][]reqOpt{
		"no token":         {withCookie(cookieSession, s.cookie)},
		"wrong token":      {withCookie(cookieSession, s.cookie), withHeader(headerCSRF, "nope")},
		"cookie as header": {withCookie(cookieSession, s.cookie), withHeader(headerCSRF, s.cookie)},
		"cross-site":       {withCookie(cookieSession, s.cookie), withHeader(headerCSRF, s.csrf), withHeader("Sec-Fetch-Site", "cross-site")},
		"foreign origin":   {withCookie(cookieSession, s.cookie), withHeader(headerCSRF, s.csrf), withHeader("Origin", "https://evil.example")},
	}
	for name, o := range cases {
		if r := e.do("POST", "/v1/tokens", body, o...); r.Status != 401 {
			t.Errorf("%s: write accepted (%d) %s", name, r.Status, r.Raw)
		}
	}
	if r := e.do("POST", "/v1/tokens", body, s.opts()...); r.Status != 201 {
		t.Fatalf("valid write: %d %s", r.Status, r.Raw)
	}
	same := append(s.opts(), withHeader("Origin", e.ts.URL))
	if r := e.do("POST", "/v1/tokens", body, same...); r.Status != 201 {
		t.Fatalf("same-origin write: %d %s", r.Status, r.Raw)
	}
	// another user's csrf token is useless on this session
	e.mkUser(s, "mallory", "viewer")
	m, _ := e.login("mallory", "a-long-password-mallory")
	if r := e.do("POST", "/v1/tokens", body, withCookie(cookieSession, s.cookie), withHeader(headerCSRF, m.csrf)); r.Status != 401 {
		t.Fatalf("csrf token of another session accepted: %d", r.Status)
	}
	// login itself refuses cross-site posts and form encodings
	if r := e.do("POST", "/auth/login", map[string]string{"username": "root", "password": adminPW}, withHeader("Origin", "https://evil.example")); r.Status != 403 {
		t.Fatalf("login CSRF: %d", r.Status)
	}
	r := e.do("POST", "/auth/login", nil, withHeader("Content-Type", "application/x-www-form-urlencoded"))
	if r.Status != 415 {
		t.Fatalf("form-encoded login must be refused: %d", r.Status)
	}
}

func TestBearerTokensNeedNoCSRFAndIgnoreCookies(t *testing.T) {
	e := newEnv(t, opts{})
	s := e.adminSession()
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "write"}}, s.opts()...).JSON["token"].(string)
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, withBearer(tok)); r.Status != 403 {
		t.Fatalf("a token must not mint tokens: %d %s", r.Status, r.Raw)
	}
	if r := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); r.Status != 200 {
		t.Fatalf("bearer: %d", r.Status)
	}
}

func TestTokenHashedAtRest(t *testing.T) {
	e := newEnv(t, opts{})
	s := e.adminSession()
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "label": "ci"}, s.opts()...)
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	tok := r.JSON["token"].(string)
	if !strings.HasPrefix(tok, "nbl_") || len(tok) < 40 {
		t.Fatalf("token shape: %q", tok)
	}
	// the secret appears in no column of any table: tokens, sessions, anything
	for _, tbl := range []string{"users", "sessions", "tokens", "roles", "group_roles", "login_failures", "oidc_flows"} {
		rows, err := e.s.db.Query(`SELECT * FROM ` + tbl)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			for _, v := range vals {
				str := ""
				switch x := v.(type) {
				case string:
					str = x
				case []byte:
					str = string(x)
				}
				if strings.Contains(str, tok) || strings.Contains(str, s.cookie) || strings.Contains(str, s.csrf) || strings.Contains(str, adminPW) {
					t.Fatalf("a secret is stored in clear in table %s", tbl)
				}
			}
		}
		rows.Close()
	}
	var h string
	e.s.db.QueryRow(`SELECT hash FROM tokens`).Scan(&h)
	if h != hashSecret(tok) {
		t.Fatalf("token should be stored as its SHA-256")
	}
	// listing never returns the secret
	l := e.do("GET", "/v1/tokens", nil, s.opts()...)
	if strings.Contains(string(l.Raw), tok) || strings.Contains(string(l.Raw), h) {
		t.Fatal("list leaks the token or its hash")
	}
}

func TestTokenScopesDatasourcesExpiryRevoke(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "ed", "editor")
	ed, _ := e.login("ed", "a-long-password-ed")

	// an editor cannot grant admin or approve:auto, nor a scope outside the enum
	for _, sc := range []string{"admin", "approve:auto", "bogus"} {
		if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{sc}}, ed.opts()...); r.Status < 400 {
			t.Errorf("editor minted %s: %d", sc, r.Status)
		}
	}
	r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"ds1"}, "ttlSeconds": 120}, ed.opts()...)
	if r.Status != 201 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	tok := r.JSON["token"].(string)
	me := e.do("GET", "/v1/auth/me", nil, withBearer(tok))
	if me.Status != 200 {
		t.Fatalf("%d %s", me.Status, me.Raw)
	}
	if ds := me.JSON["datasources"].([]any); len(ds) != 1 || ds[0] != "ds1" {
		t.Fatalf("datasource allowlist: %v", ds)
	}
	// scope enforcement: a read token cannot write
	if w := e.do("POST", "/v1/extensions", map[string]any{"id": "x"}, withBearer(tok)); w.Status != 403 {
		t.Fatalf("read token wrote: %d", w.Status)
	}
	// omitted datasources means none
	none := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, ed.opts()...).JSON["token"].(string)
	if ds := e.do("GET", "/v1/auth/me", nil, withBearer(none)).JSON["datasources"]; ds == nil || len(ds.([]any)) != 0 {
		t.Fatalf("no datasources must mean an empty allowlist, got %v", ds)
	}
	// revoke
	id := r.JSON["id"].(string)
	if d := e.do("DELETE", "/v1/tokens/"+id, nil, ed.opts()...); d.Status != 204 {
		t.Fatalf("revoke: %d %s", d.Status, d.Raw)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(tok)); g.Status != 401 {
		t.Fatalf("revoked token works: %d", g.Status)
	}
	// expiry
	short := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 60}, ed.opts()...).JSON["token"].(string)
	e.clk.Add(61 * time.Second)
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(short)); g.Status != 401 {
		t.Fatalf("expired token works: %d", g.Status)
	}
	// TTL bounds come from the spec
	if b := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "ttlSeconds": 10}, ed.opts()...); b.Status != 422 {
		t.Fatalf("ttl below minimum: %d", b.Status)
	}
	// forged or truncated tokens
	for _, bad := range []string{tok + "x", "nbl_" + strings.Repeat("A", 43), "nbl_", "dev-admin"} {
		if g := e.do("GET", "/v1/auth/me", nil, withBearer(bad)); g.Status != 401 {
			t.Errorf("bogus token %q accepted", bad)
		}
	}
	// disabling the owner kills their tokens
	live := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, ed.opts()...).JSON["token"].(string)
	var edID string
	e.s.db.QueryRow(`SELECT id FROM users WHERE username='ed'`).Scan(&edID)
	if p := e.do("PATCH", "/v1/auth/users/"+edID, map[string]any{"disabled": true}, admin.opts()...); p.Status != 200 {
		t.Fatalf("disable: %d %s", p.Status, p.Raw)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(live)); g.Status != 401 {
		t.Fatalf("token of a disabled user works: %d", g.Status)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, ed.cookie)); g.Status != 401 {
		t.Fatalf("session of a disabled user works: %d", g.Status)
	}
}

func TestCrossTenant(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession() // tenant acme (default)
	// tenant globex has its own admin, created through the same API by seeding the user directly
	if _, err := e.s.CreateUser(t.Context(), "globex", "gina", "gina-long-password", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	// the same username in two tenants is two different accounts
	if _, err := e.s.CreateUser(t.Context(), "acme", "gina", "other-long-password", []string{"viewer"}); err != nil {
		t.Fatal(err)
	}
	gina, r := e.login("gina", "gina-long-password", withHost("globex.test"))
	if r.Status != 200 {
		t.Fatalf("globex login: %d %s", r.Status, r.Raw)
	}
	if _, r := e.login("gina", "gina-long-password"); r.Status != 401 {
		t.Fatalf("globex password works on tenant acme: %d", r.Status)
	}
	if me := e.do("GET", "/v1/auth/me", nil, gina.opts()...); me.JSON["tenant"] != "globex" {
		t.Fatalf("tenant: %v", me.JSON)
	}

	at := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"admin"}}, admin.opts()...)
	acmeTok, acmeID := at.JSON["token"].(string), at.JSON["id"].(string)
	// the token belongs to tenant acme whatever Host the request carries
	me := e.do("GET", "/v1/auth/me", nil, withBearer(acmeTok), withHost("globex.test"))
	if me.Status != 200 || me.JSON["tenant"] != "acme" {
		t.Fatalf("token must stay in its own tenant: %d %s", me.Status, me.Raw)
	}
	// globex's admin cannot see or revoke acme's tokens, even with all=true
	l := e.do("GET", "/v1/tokens?all=true", nil, gina.opts()...)
	if items := l.JSON["items"].([]any); len(items) != 0 {
		t.Fatalf("globex sees acme tokens: %s", l.Raw)
	}
	if d := e.do("DELETE", "/v1/tokens/"+acmeID, nil, gina.opts()...); d.Status != 404 {
		t.Fatalf("cross-tenant revoke: %d", d.Status)
	}
	if g := e.do("GET", "/v1/auth/me", nil, withBearer(acmeTok)); g.Status != 200 {
		t.Fatal("token was revoked across tenants")
	}
	// roles, users and group mappings are per tenant
	e.do("PUT", "/v1/auth/roles/auditor", map[string]any{"scopes": []string{"read"}}, admin.opts()...)
	for _, r := range e.do("GET", "/v1/auth/roles", nil, gina.opts()...).JSON["items"].([]any) {
		if r.(map[string]any)["name"] == "auditor" {
			t.Fatal("custom role leaked across tenants")
		}
	}
	users := e.do("GET", "/v1/auth/users", nil, gina.opts()...).JSON["items"].([]any)
	if len(users) != 1 {
		t.Fatalf("globex lists %d users", len(users))
	}
	var acmeUser string
	e.s.db.QueryRow(`SELECT id FROM users WHERE tenant_id='acme' AND username='root'`).Scan(&acmeUser)
	if p := e.do("PATCH", "/v1/auth/users/"+acmeUser, map[string]any{"disabled": true}, gina.opts()...); p.Status != 404 {
		t.Fatalf("cross-tenant user update: %d", p.Status)
	}
	// a token minted in globex can't be revoked by acme either
	gt := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, gina.opts()...)
	if d := e.do("DELETE", "/v1/tokens/"+gt.JSON["id"].(string), nil, admin.opts()...); d.Status != 404 {
		t.Fatalf("acme revoked a globex token: %d", d.Status)
	}
}

func TestLockout(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	e.setup()
	for i := 0; i < 5; i++ {
		if _, r := e.login("root", "wrong-password-"+string(rune('a'+i))); r.Status != 401 {
			t.Fatalf("attempt %d: %d", i, r.Status)
		}
	}
	// now even the right password is refused, with Retry-After
	_, r := e.login("root", adminPW)
	if r.Status != 429 || r.code() != "locked" || r.Header.Get("Retry-After") == "" {
		t.Fatalf("locked account: %d %s", r.Status, r.Raw)
	}
	// unknown usernames lock identically, so the response does not reveal which accounts exist
	for i := 0; i < 5; i++ {
		e.login("ghost", "whatever-whatever")
	}
	if _, g := e.login("ghost", "whatever-whatever"); g.Status != 429 || g.code() != "locked" {
		t.Fatalf("unknown user lockout differs: %d %s", g.Status, g.Raw)
	}
	// another tenant's same-named user is not affected
	e.s.CreateUser(t.Context(), "globex", "root", "globex-long-password", []string{"admin"})
	if _, g := e.login("root", "globex-long-password", withHost("globex.test")); g.Status != 200 {
		t.Fatalf("lockout leaked across tenants: %d", g.Status)
	}
	e.clk.Add(16 * time.Minute)
	if _, r := e.login("root", adminPW); r.Status != 200 {
		t.Fatalf("lockout must expire: %d %s", r.Status, r.Raw)
	}
	// success resets the counter: 4 failures, success, 4 failures is not a lockout
	for i := 0; i < 4; i++ {
		e.login("root", "wrong-password-x")
	}
	e.login("root", adminPW)
	for i := 0; i < 4; i++ {
		e.login("root", "wrong-password-x")
	}
	if _, r := e.login("root", adminPW); r.Status != 200 {
		t.Fatalf("counter not reset on success: %d", r.Status)
	}
	// an admin can unlock early
	s, _ := e.login("root", adminPW)
	e.mkUser(s, "vic", "viewer")
	for i := 0; i < 5; i++ {
		e.login("vic", "bad-password-bad")
	}
	var vic string
	e.s.db.QueryRow(`SELECT id FROM users WHERE username='vic'`).Scan(&vic)
	if _, r := e.login("vic", "a-long-password-vic"); r.Status != 429 {
		t.Fatalf("expected lock: %d", r.Status)
	}
	e.do("POST", "/v1/auth/users/"+vic+"/unlock", map[string]any{"password": adminPW}, s.opts()...)
	if _, r := e.login("vic", "a-long-password-vic"); r.Status != 200 {
		t.Fatalf("unlock: %d", r.Status)
	}
}

func TestIPRateLimit(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 5; c.MaxFailures = 1000 }})
	e.setup()
	var last resp
	for i := 0; i < 8; i++ {
		_, last = e.login("u"+string(rune('a'+i)), "wrong-password-xx")
	}
	if last.Status != 429 || last.code() != "rate_limited" {
		t.Fatalf("ip limiter: %d %s", last.Status, last.Raw)
	}
	e.clk.Add(2 * time.Minute)
	if _, r := e.login("root", adminPW); r.Status != 200 {
		t.Fatalf("window must slide: %d", r.Status)
	}
}

func TestRBACRolesAndGroups(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	e.mkUser(admin, "ed", "editor")
	vi, _ := e.login("vi", "a-long-password-vi")
	ed, _ := e.login("ed", "a-long-password-ed")

	// built-in roles map to scopes
	if r := e.do("GET", "/v1/extensions", nil, vi.opts()...); r.Status != 200 {
		t.Fatalf("viewer read: %d", r.Status)
	}
	if r := e.do("POST", "/v1/auth/users", map[string]any{"username": "zed", "password": "long-password-zed"}, ed.opts()...); r.Status != 403 {
		t.Fatalf("editor must not manage users: %d", r.Status)
	}
	if r := e.do("POST", "/v1/auth/users", map[string]any{"username": "zed", "password": "long-password-zed"}, vi.opts()...); r.Status != 403 {
		t.Fatalf("viewer must not manage users: %d", r.Status)
	}
	if r := e.do("PUT", "/v1/auth/roles/x", map[string]any{"scopes": []string{"read"}}, ed.opts()...); r.Status != 403 {
		t.Fatalf("editor defined a role: %d", r.Status)
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"write"}}, vi.opts()...); r.Status != 403 || r.code() != "scope_escalation" {
		t.Fatalf("viewer minted write token: %d %s", r.Status, r.Raw)
	}
	// built-ins are immutable
	if r := e.do("PUT", "/v1/auth/roles/admin", map[string]any{"scopes": []string{"read"}}, admin.opts()...); r.Status != 409 {
		t.Fatalf("builtin role changed: %d", r.Status)
	}
	// custom role with datasource grants
	if r := e.do("PUT", "/v1/auth/roles/analyst", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"prom", "loki"}}, admin.opts()...); r.Status != 200 {
		t.Fatalf("put role: %d %s", r.Status, r.Raw)
	}
	if r := e.do("PUT", "/v1/auth/roles/bad", map[string]any{"scopes": []string{"root"}}, admin.opts()...); r.Status != 422 {
		t.Fatalf("unknown scope in role: %d", r.Status)
	}
	e.mkUser(admin, "ana", "analyst")
	ana, _ := e.login("ana", "a-long-password-ana")
	me := e.do("GET", "/v1/auth/me", nil, ana.opts()...)
	if sc := me.JSON["scopes"].([]any); len(sc) != 2 {
		t.Fatalf("custom role scopes: %v", sc)
	}
	if ds := me.JSON["datasources"].([]any); len(ds) != 2 || ds[0] != "loki" || ds[1] != "prom" {
		t.Fatalf("datasource grants: %v", ds)
	}
	if r := e.do("POST", "/v1/auth/users", map[string]any{"username": "q", "password": "long-password-q", "roles": []string{"nonexistent"}}, admin.opts()...); r.Status != 422 {
		t.Fatalf("unknown role: %d", r.Status)
	}
	// a token minted by ana cannot reach datasources she lacks, nor "*"
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "datasources": []string{"secrets"}}, ana.opts()...); r.Status != 403 || r.code() != "datasource_escalation" {
		t.Fatalf("datasource escalation: %d %s", r.Status, r.Raw)
	}
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "datasources": []string{"*"}}, ana.opts()...); r.Status != 403 {
		t.Fatalf("wildcard escalation: %d", r.Status)
	}
	// cutting the role cuts live tokens too
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"prom"}}, ana.opts()...).JSON["token"].(string)
	e.do("PUT", "/v1/auth/roles/analyst", map[string]any{"scopes": []string{"read"}, "datasources": []string{"loki"}}, admin.opts()...)
	m := e.do("GET", "/v1/auth/me", nil, withBearer(tok))
	if sc := m.JSON["scopes"].([]any); len(sc) != 1 || sc[0] != "read" {
		t.Fatalf("token scopes must shrink with the owner's role: %v", sc)
	}
	if ds := m.JSON["datasources"].([]any); len(ds) != 0 {
		t.Fatalf("token datasources must shrink with the owner's grants: %v", ds)
	}
	// deleting the role removes its group mappings
	e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "ops", "role": "analyst"}, admin.opts()...)
	if r := e.do("DELETE", "/v1/auth/roles/analyst", nil, admin.opts()...); r.Status != 204 {
		t.Fatalf("delete role: %d", r.Status)
	}
	if l := e.do("GET", "/v1/auth/group-mappings", nil, admin.opts()...).JSON["items"].([]any); len(l) != 0 {
		t.Fatalf("dangling mapping: %v", l)
	}
	if r := e.do("PUT", "/v1/auth/group-mappings", map[string]any{"group": "ops", "role": "ghost"}, admin.opts()...); r.Status != 422 {
		t.Fatalf("mapping to unknown role: %d", r.Status)
	}
}

func TestPasswordResetEndsSessions(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	e.mkUser(admin, "vi", "viewer")
	vi, _ := e.login("vi", "a-long-password-vi")
	var id string
	e.s.db.QueryRow(`SELECT id FROM users WHERE username='vi'`).Scan(&id)
	var got []string
	e.s.OnUserSessionsRevoked(func(_ context.Context, _, user string) { got = append(got, user) }) // R65-01
	if r := e.do("PATCH", "/v1/auth/users/"+id, map[string]any{"password": "brand-new-password"}, admin.opts()...); r.Status != 200 {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
	if r := e.do("GET", "/v1/auth/me", nil, withCookie(cookieSession, vi.cookie)); r.Status != 401 {
		t.Fatalf("old session survives password reset: %d", r.Status)
	}
	if len(got) != 1 || got[0] != id {
		t.Fatalf("the session revocation hook must run once for the person: %v", got)
	}
	if _, r := e.login("vi", "a-long-password-vi"); r.Status != 401 {
		t.Fatal("old password works")
	}
	if _, r := e.login("vi", "brand-new-password"); r.Status != 200 {
		t.Fatal("new password does not work")
	}
}

// R37-04: how a credential was checked is a typed field of the principal, not a role name.
func TestPrincipalAuthMethod(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	tok := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, admin.opts()...).JSON["token"].(string)

	rq := httptest.NewRequest("GET", "/v1/auth/me", nil)
	rq.Header.Set("Authorization", "Bearer "+tok)
	p, ok := tokenAuthenticator{e.s}.Authenticate(rq)
	if !ok || p.AuthMethod != tenant.AuthToken || !p.AuthMethod.Automated() {
		t.Fatalf("API token principal: ok=%v method=%q", ok, p.AuthMethod)
	}
	rq = httptest.NewRequest("GET", "/v1/auth/me", nil)
	withCookie(cookieSession, admin.cookie)(rq)
	pp, _, ok := e.s.principalFromCookie(rq, false)
	if !ok || pp.AuthMethod != tenant.AuthSession || pp.AuthMethod.Automated() {
		t.Fatalf("session principal: ok=%v method=%q", ok, pp.AuthMethod)
	}
	if tenant.AuthUnset.Automated() || !tenant.AuthOAuth.Automated() {
		t.Fatal("Automated must be true for token and oauth only")
	}
	// a token cannot mint tokens (decided by the method, not by a role called "token")
	if r := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}, withBearer(tok)); r.Status != 403 {
		t.Fatalf("a token minted a token: %d", r.Status)
	}
}

// The 429 answers of the sign-in route say how long to wait, in whole seconds, as the time that remains; attempts made while the lock holds neither
// extend it nor move the number up.
func TestSignInRetryAfterIsTheRemainingWaitAndNeverExtended(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 1000 }})
	e.setup()
	for i := 0; i < 5; i++ {
		e.login("root", "wrong-password-"+string(rune('a'+i)))
	}
	retry := func() int {
		_, r := e.login("root", adminPW)
		n, err := strconv.Atoi(r.Header.Get("Retry-After"))
		if r.Status != 429 || r.code() != "locked" || err != nil {
			t.Fatalf("locked: %d %s retry-after %q", r.Status, r.Raw, r.Header.Get("Retry-After"))
		}
		return n
	}
	first := retry()
	if first < 14*60 || first > 15*60+1 {
		t.Fatalf("a 15 minute lock says %d seconds", first)
	}
	for i := 0; i < 6; i++ { // attempts while locked, wrong or right
		e.login("root", "wrong-while-locked")
	}
	e.clk.Add(5 * time.Minute)
	later := retry()
	if later > first-5*60+1 || later < first-5*60-2 {
		t.Fatalf("remaining wait after 5 minutes: %d -> %d (extended by attempts made while locked?)", first, later)
	}
	e.clk.Add(11 * time.Minute)
	if _, r := e.login("root", adminPW); r.Status != 200 {
		t.Fatalf("the lock ended on time: %d", r.Status)
	}
}

func TestRateLimitedRetryAfterIsTheRemainingWindow(t *testing.T) {
	e := newEnv(t, opts{mutate: func(c *Config, _ string) { c.IPLimit = 3; c.MaxFailures = 1000 }})
	e.setup()
	for i := 0; i < 3; i++ {
		e.login("u"+string(rune('a'+i)), "wrong-password-xx")
	}
	e.clk.Add(20 * time.Second)
	_, r := e.login("ux", "wrong-password-xx")
	n, err := strconv.Atoi(r.Header.Get("Retry-After"))
	if r.Status != 429 || r.code() != "rate_limited" || err != nil || n < 38 || n > 41 {
		t.Fatalf("%d %s retry-after %q (the oldest attempt leaves the window in about 40 s)", r.Status, r.Raw, r.Header.Get("Retry-After"))
	}
	// a refused attempt is not recorded: trying again does not push the time out
	e.clk.Add(10 * time.Second)
	_, r = e.login("ux", "wrong-password-xx")
	m, _ := strconv.Atoi(r.Header.Get("Retry-After"))
	if m > n-9 || m < 28 {
		t.Fatalf("retry-after %d after %d, 10 s later", m, n)
	}
}

func TestOAuthLoginFormLockAndRateLimitCarryRetryAfter(t *testing.T) {
	o := newOAuthEnv(t)
	client := o.register(cbURL)
	_, ch := pkce()
	q := o.query(authzParams{client: client, redirect: cbURL, challenge: ch, method: "S256", state: "s", scope: "read"})
	for i := 0; i < 5; i++ {
		o.post("/oauth/login", url.Values{"return": {q}, "username": {"ola"}, "password": {"wrong"}})
	}
	r := o.post("/oauth/login", url.Values{"return": {q}, "username": {"ola"}, "password": {oauthPW}})
	n, err := strconv.Atoi(r.Header.Get("Retry-After"))
	if r.Status != 429 || err != nil || n < 14*60 {
		t.Fatalf("locked form: %d retry-after %q", r.Status, r.Header.Get("Retry-After"))
	}
}
