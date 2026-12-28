package svcid

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"nebula.dev/nebula/core/server/audit"
	"nebula.dev/nebula/core/server/redact"
	"nebula.dev/nebula/core/server/tenant"
)

const ver = "GET /v1/version"

func split(t *testing.T, tok string) (kid, claims, secret string) {
	t.Helper()
	k, c, s, ok := parseToken(tok)
	if !ok {
		t.Fatalf("token does not parse: %q", tok)
	}
	return k, c, s
}

// a good identity with a credential, credentials switched on, level open
func credEnv(t *testing.T) (*env, *Identity, *IssuedCredential) {
	e := newEnv(t, "open")
	e.creds = true
	a := admin("A", "alice")
	x := e.create(a, "ci-caller", []string{"read", "query"}, ds("p", "q"))
	return e, x, e.issue(a, x.ID, false)
}

// Credentials are off by default (ADR 0009 decision 3) and the switch also refuses ones already issued.
func TestCredentialsOffByDefault(t *testing.T) {
	e := newEnv(t, "open")
	a := admin("A", "alice")
	x := e.create(a, "no-cred", []string{"read"}, ds())
	if _, err := e.svc.IssueCredential(as(a), x.ID, IssueRequest{}); code(err) != "credentials_disabled" {
		t.Fatalf("issue while off: %v", err)
	}
	e.creds = true
	c := e.issue(a, x.ID, false)
	if _, ok := e.call(c.Token, ver, "203.0.113.5:1"); !ok {
		t.Fatal("a valid credential was refused")
	}
	e.creds = false
	if _, ok := e.call(c.Token, ver, "203.0.113.5:1"); ok {
		t.Fatal("switching credentials off did not refuse an issued one")
	}
	// the identity of the first test never had one: mode none refuses even a forged but self-consistent row
	if g, _ := e.svc.Get(as(a), x.ID); g.CredentialMode != "issued" {
		t.Fatalf("mode %s", g.CredentialMode)
	}
}

func TestIssueFormatAndStorage(t *testing.T) {
	e, x, c := credEnv(t)
	if !strings.HasPrefix(c.Token, "nbsi_sc_") || c.Version != 1 || c.PreviousValidUntil != nil {
		t.Fatalf("credential %+v", c)
	}
	kid, claims, secret := split(t, c.Token)
	if !kidRe.MatchString(kid) || kid != c.Kid || len(secret) != 43 {
		t.Fatalf("kid %q secret %d", kid, len(secret))
	}
	raw, _ := base64.RawURLEncoding.DecodeString(secret)
	if len(raw) != 32 {
		t.Fatalf("secret is %d bytes, want 256 bits", len(raw))
	}
	cd, err := decodeClaims(claims)
	if err != nil || cd.V != 1 || cd.Tid != "A" || cd.Sid != x.ID || cd.Ver != 1 || !slices.Equal(cd.Scp, []string{"query", "read"}) || cd.Ds == nil || !slices.Equal(*cd.Ds, []string{"p", "q"}) || cd.Exp <= cd.Iat {
		t.Fatalf("claims %+v %v", cd, err)
	}
	// the stored form is the hash over kid | claims | secret and the claims; the secret is nowhere in the database or the audit rows
	row, err := e.svc.db.credByKid(context.Background(), kid)
	if err != nil || row.tenant != "A" || row.identity != x.ID || len(row.hash) != 32 || row.claims != claims {
		t.Fatalf("row %+v %v", row, err)
	}
	if string(row.hash) != string(credHash(kid, claims, secret)) {
		t.Fatal("stored hash is not SHA-256(nbsi|kid|claims|secret)")
	}
	rows, _ := e.svc.db.Query(`SELECT kid||tenant||identity||hex(hash)||claims FROM si_credential UNION ALL SELECT scopes||datasources||name||purpose FROM si_identity`)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		if has(s, secret) || has(s, c.Token) {
			t.Fatal("the secret is stored")
		}
	}
	rows.Close()
	e.aud.mu.Lock()
	for _, r := range e.aud.rows {
		b, _ := json.Marshal(r)
		if has(string(b), secret) || has(string(b), claims) || has(string(b), "nbsi_") {
			t.Fatalf("the audit row carries the credential: %s", b)
		}
	}
	e.aud.mu.Unlock()
	if !slices.Contains(e.aud.actions(), "serviceidentity.credential.issue:ok") {
		t.Fatalf("audit %v", e.aud.actions())
	}
	// listing shows rows without secret or hash
	list, _ := e.svc.Credentials(as(admin("A", "alice")), x.ID)
	b, _ := json.Marshal(list)
	if len(list) != 1 || has(string(b), secret) || has(string(b), "hash") || list[0].Kid != kid {
		t.Fatalf("list %s", b)
	}
	// the redaction library masks every form of it, claims and secret included
	for _, text := range []string{c.Token, "Authorization: Bearer " + c.Token, "token=" + c.Token, `{"x":"` + c.Token + `"}`, "failed for " + c.Token + " from here"} {
		out, n := redact.Floor(text, "[redacted]")
		if n == 0 || has(out, secret) || has(out, claims) {
			t.Errorf("not redacted: %q -> %q", text, out)
		}
	}
	if m := redact.Default().Message("slog", "credential "+c.Token); has(m, secret) {
		t.Errorf("log message keeps the secret: %q", m)
	}
	// every issue and rotate answer is a distinct secret
	d := e.issue(admin("A", "alice"), x.ID, false)
	_, _, s2 := split(t, d.Token)
	if s2 == secret || d.Kid == kid || d.Version != 2 {
		t.Fatal("rotation reused material")
	}
}

func TestIssueRules(t *testing.T) {
	a := admin("A", "alice")
	e := newEnv(t, "standard")
	e.creds, e.stepUp = true, true
	x := e.create(a, "lvl-cred", []string{"read"}, ds("p"))
	e.stepUp = false
	if _, err := e.svc.IssueCredential(as(a), x.ID, IssueRequest{}); code(err) != "step_up_required" {
		t.Fatalf("no step-up: %v", err)
	}
	e.stepUp = true
	c, err := e.svc.IssueCredential(as(a), x.ID, IssueRequest{DryRun: true})
	if err != nil || c.Version != 1 {
		t.Fatalf("dry run: %v %v", c, err)
	}
	if g, _ := e.svc.Get(as(a), x.ID); g.CredentialVersion != 0 || g.CredentialMode != "none" {
		t.Fatal("a dry run issued something")
	}
	c, err = e.svc.IssueCredential(as(a), x.ID, IssueRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.ExpiresAt.Sub(e.clock()); got != LevelLifetime["standard"] {
		t.Fatalf("credential lifetime %v", got)
	}
	// a token, a viewer, another tenant: refused
	tok := a
	tok.AuthMethod = tenant.AuthToken
	if _, err := e.svc.IssueCredential(as(tok), x.ID, IssueRequest{}); code(err) != "session_required" {
		t.Fatalf("token: %v", err)
	}
	if _, err := e.svc.IssueCredential(as(viewer("A", "vic")), x.ID, IssueRequest{}); err == nil {
		t.Fatal("viewer issued")
	}
	if _, err := e.svc.IssueCredential(as(admin("B", "mallory")), x.ID, IssueRequest{}); status(err) != 404 {
		t.Fatalf("other tenant: %v", err)
	}
	// hardened: four eyes, 501
	h := newEnv(t, "hardened")
	h.creds, h.stepUp = true, true
	if _, err := h.svc.IssueCredential(as(a), "si_aaaaaaaaaaaaaaaaaaaaaaaaaa", IssueRequest{}); status(err) == 0 {
		t.Fatal("hardened issued")
	}
	// a disabled identity cannot be given a credential
	e.svc.SetState(as(a), x.ID, ActionDisable, false)
	if _, err := e.svc.IssueCredential(as(a), x.ID, IssueRequest{}); code(err) != "identity_disabled" {
		t.Fatalf("disabled: %v", err)
	}
	// the credential is capped by the identity's own expiry
	e2 := newEnv(t, "open")
	e2.creds = true
	r := CreateRequest{Name: "short-life", Purpose: "reports", PurposeKind: "report", Scopes: []string{"read"}, Datasources: ds(), ExpiresInDays: 3}
	y, _ := e2.svc.Create(as(a), r)
	c2 := e2.issue(a, y.ID, false)
	if !c2.ExpiresAt.Equal(y.ExpiresAt) {
		t.Fatalf("credential %v outlives identity %v", c2.ExpiresAt, y.ExpiresAt)
	}
}

func TestAuthenticateAndUseTracking(t *testing.T) {
	e, x, c := credEnv(t)
	p, ok := e.call(c.Token, ver, "203.0.113.5:4000", "User-Agent", "curl/8.5")
	if !ok {
		t.Fatal("refused")
	}
	if p.AuthMethod != tenant.AuthService || p.TenantID != "A" || p.UserID != "svc:"+x.ID || p.TokenID != c.Kid || !slices.Equal(p.Scopes, []string{"query", "read"}) ||
		!slices.Equal(p.Datasources, []string{"p", "q"}) || len(p.Roles) != 0 || len(p.Groups) != 0 || p.ExtID != "" {
		t.Fatalf("principal %+v", p)
	}
	e.call(c.Token, ver, "203.0.113.5:4000", "User-Agent", "curl/8.5")
	cs, _ := e.svc.Credentials(as(admin("A", "alice")), x.ID)
	if cs[0].UseCount != 1 { // R75-04: the second use inside a minute is counted in memory, not written
		t.Fatalf("a use inside the minute wrote the database: %d", cs[0].UseCount)
	}
	e.advance(touchEvery)
	e.call(c.Token, ver, "203.0.113.5:4000", "User-Agent", "curl/8.5")
	cs, _ = e.svc.Credentials(as(admin("A", "alice")), x.ID)
	if cs[0].UseCount != 3 || cs[0].LastUsedAt == nil || !has(cs[0].LastUsedFrom, "203.0.113.5") || !has(cs[0].LastUsedFrom, "curl") {
		t.Fatalf("use tracking %+v", cs[0])
	}
	// not a service credential at all: left to the other authenticators, nothing is counted
	for _, tok := range []string{"", "nbl_abc", "bearer-ish"} {
		if _, ok := e.call(tok, ver, "203.0.113.9:1"); ok {
			t.Fatalf("%q authenticated", tok)
		}
	}
	if e.svc.addrFails.count("203.0.113.9", e.clock()) != 0 {
		t.Fatal("a request without an nbsi_ credential was counted")
	}
}

// S-087: closed by default. The operation must be marked x-nebula-service; every other route, the admin API and an unset allowlist refuse, with an audit row.
func TestRouteAllowlistIsClosedByDefault(t *testing.T) {
	e, _, c := credEnv(t)
	for _, pat := range []string{"GET /v1/auth/me", "POST /v1/tokens", "POST /v1/service-identities", "GET /v1/service-identities", "POST /mcp", "POST /v1/agent/sessions", "GET /v1/workflows", "", "GET /unknown"} {
		if _, ok := e.call(c.Token, pat, "203.0.113.5:1"); ok {
			t.Errorf("route %q accepted a service credential", pat)
		}
	}
	if e.aud.count("serviceidentity.auth.refused_route") != 1 { // aggregated: one row per kid per minute, not one per request
		t.Fatalf("refused_route rows %d", e.aud.count("serviceidentity.auth.refused_route"))
	}
	if _, ok := e.call(c.Token, ver, "203.0.113.5:1"); !ok {
		t.Fatal("the flagged route is refused")
	}
	// no allowlist set (a server that never called SetServiceRoutes): nothing is allowed
	bare := e.svc.Authenticator()
	r := newReq(c.Token, ver, "203.0.113.5:1")
	if _, ok := bare.Authenticate(r); ok {
		t.Fatal("an authenticator without a route allowlist accepted a request")
	}
	// the route refusal happens only for a correct secret: a wrong one is a plain failure, never an oracle for routes
	kid, claims, _ := split(t, c.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("A", 43)
	before := e.aud.count("serviceidentity.auth.refused_route")
	e.call(bad, "GET /v1/auth/me", "203.0.113.77:1")
	if e.aud.count("serviceidentity.auth.refused_route") != before {
		t.Fatal("a bad secret reached the route check")
	}
}

func TestTamperedAndUnknownCredentials(t *testing.T) {
	e, x, c := credEnv(t)
	kid, claims, secret := split(t, c.Token)
	cd, _ := decodeClaims(claims)
	// widening the claims while keeping the secret fails the hash check (no MAC key, the hash binds the claims)
	wide := *cd
	wide.Scp = []string{"read", "query", "write", "run"}
	all := []string{"*"}
	wide.Ds = &all
	wb, _ := json.Marshal(wide)
	wideClaims := base64.RawURLEncoding.EncodeToString(wb)
	for name, tok := range map[string]string{
		"widened claims":    credPrefix + kid + "." + wideClaims + "." + secret,
		"wrong secret":      credPrefix + kid + "." + claims + "." + strings.Repeat("B", 43),
		"another kid":       credPrefix + "sc_aaaaaaaaaaaa." + claims + "." + secret,
		"missing part":      credPrefix + kid + "." + claims,
		"extra part":        c.Token + ".x",
		"short secret":      credPrefix + kid + "." + claims + ".abc",
		"bad kid":           credPrefix + "sc_UPPER" + "." + claims + "." + secret,
		"empty":             credPrefix,
		"huge":              c.Token + strings.Repeat("A", 2000),
		"claims not base64": credPrefix + kid + ".!!!." + secret,
	} {
		if _, ok := e.call(tok, ver, "203.0.113.7:1"); ok {
			t.Errorf("%s accepted", name)
		}
	}
	if _, ok := e.call(c.Token, ver, "203.0.113.7:1"); !ok {
		t.Fatal("the real credential stopped working after failures from one address")
	}
	// an unknown kid and a bad secret on a real kid produce the same audit reason: no oracle for kids (S-099)
	e.aud.mu.Lock()
	reasons := map[string]bool{}
	for _, r := range e.aud.rows {
		if r.Action == "serviceidentity.auth.fail" {
			reasons[fmt.Sprint(r.Detail["reason"])] = true
		}
	}
	e.aud.mu.Unlock()
	if reasons["unknown_kid"] || reasons["bad_kid"] {
		t.Fatalf("reasons leak kid existence: %v", reasons)
	}
	_ = x
}

func TestClaimsAreOnlyAConsistencyCheck(t *testing.T) {
	e, x, _ := credEnv(t)
	ctx := context.Background()
	// a row of tenant B whose claims say tenant A (and the other way round): the secret is right, the claims disagree, so it is refused
	forge := func(rowTenant, claimTenant, kidSuffix string, version int) string {
		kid := "sc_" + kidSuffix
		cb, _ := json.Marshal(claimsDoc{V: 1, Tid: claimTenant, Sid: x.ID, Ver: version, Scp: []string{"read"}, Ds: &[]string{"p"}, Iat: 1, Exp: e.clock().Add(time.Hour).Unix()})
		claims := base64.RawURLEncoding.EncodeToString(cb)
		secret := strings.Repeat("C", 43)
		cr := &Credential{Kid: kid, Version: version, CreatedAt: e.clock(), ExpiresAt: e.clock().Add(time.Hour), tenant: rowTenant, identity: x.ID, hash: credHash(kid, claims, secret), claims: claims}
		if err := e.svc.db.insertCred(ctx, cr); err != nil {
			t.Fatal(err)
		}
		return credPrefix + kid + "." + claims + "." + secret
	}
	if _, ok := e.call(forge("B", "A", "bbbbbbbbbbbb", 1), ver, "203.0.113.8:1"); ok {
		t.Fatal("tenant in the claims decided the tenant")
	}
	if _, ok := e.call(forge("A", "B", "cccccccccccc", 5), ver, "203.0.113.8:1"); ok {
		t.Fatal("a tid mismatch was accepted")
	}
	// the kid is unique across tenants: the same kid cannot exist twice
	dup := &Credential{Kid: "sc_bbbbbbbbbbbb", Version: 1, tenant: "C", identity: "si_x", hash: []byte{1}, claims: "e30", CreatedAt: e.clock(), ExpiresAt: e.clock()}
	if err := e.svc.db.insertCred(ctx, dup); err == nil {
		t.Fatal("a kid was reused across tenants")
	}
	// failures were counted by address and kid, never against the identity: it still works
	if g, _ := e.svc.Get(as(admin("A", "alice")), x.ID); g.State != StateActive {
		t.Fatalf("identity state %s", g.State)
	}
}

// R73-06 / S-099: rotation with grace on the previous version's row
func TestRotationWithGrace(t *testing.T) {
	e, x, c1 := credEnv(t)
	a := admin("A", "alice")
	src := "203.0.113.5:1"
	c2 := e.issue(a, x.ID, false)
	if c2.Version != 2 || c2.PreviousValidUntil == nil || c2.PreviousValidUntil.Sub(e.clock()) != 24*time.Hour {
		t.Fatalf("c2 %+v", c2)
	}
	if _, ok := e.call(c1.Token, ver, src); !ok {
		t.Fatal("the previous version stopped working inside the grace period")
	}
	if _, ok := e.call(c2.Token, ver, src); !ok {
		t.Fatal("the new version does not work")
	}
	// previousValidUntil lives on the previous version's credential row
	r1, _ := e.svc.db.credByKid(context.Background(), c1.Kid)
	r2, _ := e.svc.db.credByKid(context.Background(), c2.Kid)
	if r1.PreviousValidUntil == nil || r2.PreviousValidUntil != nil {
		t.Fatalf("grace on the wrong row: %v %v", r1.PreviousValidUntil, r2.PreviousValidUntil)
	}
	if g, _ := e.svc.Get(as(a), x.ID); g.CredentialVersion != 2 {
		t.Fatalf("version %d", g.CredentialVersion)
	}
	e.advance(24*time.Hour - time.Second)
	if _, ok := e.call(c1.Token, ver, src); !ok {
		t.Fatal("version 1 died early")
	}
	e.advance(time.Second)
	if _, ok := e.call(c1.Token, ver, src); ok {
		t.Fatal("version 1 outlived its grace")
	}
	if _, ok := e.call(c2.Token, ver, src); !ok {
		t.Fatal("version 2 died with version 1")
	}
	if !slices.Contains(e.aud.actions(), "serviceidentity.credential.rotate:ok") {
		t.Fatalf("audit %v", e.aud.actions())
	}
	// a third rotation ends version 1 at once and gives 2 a grace: at most two versions are live
	c3 := e.issue(a, x.ID, false)
	if _, ok := e.call(c2.Token, ver, src); !ok {
		t.Fatal("version 2 should have a grace")
	}
	_ = c3
	// emergency rotation: now = no overlap
	c4 := e.issue(a, x.ID, true)
	if c4.PreviousValidUntil == nil || !c4.PreviousValidUntil.Equal(e.clock().UTC()) && c4.PreviousValidUntil.After(e.clock()) {
		t.Fatalf("emergency grace %v", c4.PreviousValidUntil)
	}
	for _, old := range []*IssuedCredential{c1, c2, c3} {
		if _, ok := e.call(old.Token, ver, src); ok {
			t.Fatalf("version %d works after rotate --now", old.Version)
		}
	}
	if _, ok := e.call(c4.Token, ver, src); !ok {
		t.Fatal("the new version does not work after rotate --now")
	}
	// a rotation never changes the scopes
	cd, _ := decodeClaims(func() string { _, c, _ := split(t, c4.Token); return c }())
	if !slices.Equal(cd.Scp, []string{"query", "read"}) {
		t.Fatalf("scopes changed by rotation: %v", cd.Scp)
	}
}

func TestRevokeDisableExpireAreImmediate(t *testing.T) {
	a := admin("A", "alice")
	src := "203.0.113.5:1"
	for _, c := range []struct {
		name string
		do   func(e *env, x *Identity)
	}{
		{"revoke", func(e *env, x *Identity) { e.svc.SetState(as(a), x.ID, ActionRevoke, false) }},
		{"disable", func(e *env, x *Identity) { e.svc.SetState(as(a), x.ID, ActionDisable, false) }},
		{"revoke credentials", func(e *env, x *Identity) { e.svc.SetState(as(a), x.ID, ActionRevokeCredentials, false) }},
		{"identity expiry", func(e *env, x *Identity) { e.advance(LevelLifetime["open"]) }},
		{"credential expiry via the identity ceiling", func(e *env, x *Identity) { e.advance(x.ExpiresAt.Sub(e.clock())) }},
	} {
		e, x, cr := credEnv(t)
		if _, ok := e.call(cr.Token, ver, src); !ok {
			t.Fatalf("%s: not valid to begin with", c.name)
		}
		c.do(e, x)
		if _, ok := e.call(cr.Token, ver, src); ok {
			t.Errorf("%s: the credential still works", c.name)
		}
		if e.aud.count("serviceidentity.auth.refused") != 1 {
			t.Errorf("%s: a correct secret refused by the record was not audited (%d)", c.name, e.aud.count("serviceidentity.auth.refused"))
		}
	}
	// enabling again brings back a disabled identity's credential (the record decides, nothing was destroyed)
	e, x, cr := credEnv(t)
	e.svc.SetState(as(a), x.ID, ActionDisable, false)
	e.svc.SetState(as(a), x.ID, ActionEnable, false)
	if _, ok := e.call(cr.Token, ver, src); !ok {
		t.Fatal("re-enabled identity credential refused")
	}
	// the revoke bumped the authz epoch (cached decisions drop)
	ep0, _ := e.w.Eng.Epoch(context.Background(), "A")
	e.svc.SetState(as(a), x.ID, ActionRevoke, false)
	if ep1, _ := e.w.Eng.Epoch(context.Background(), "A"); ep1 <= ep0 {
		t.Fatal("revoke did not bump the epoch")
	}
}

// claims can only narrow: a narrowed record narrows at once, a widened record does not widen an old credential
func TestClaimsOnlyNarrow(t *testing.T) {
	e, x, cr := credEnv(t)
	a := admin("A", "alice")
	src := "203.0.113.5:1"
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read"}, Datasources: ds("p")}); err != nil {
		t.Fatal(err)
	}
	p, ok := e.call(cr.Token, ver, src)
	if !ok || !slices.Equal(p.Scopes, []string{"read"}) || !slices.Equal(p.Datasources, []string{"p"}) {
		t.Fatalf("narrowed record: %+v %v", p, ok)
	}
	// the record is widened beyond what the credential says: the credential keeps its own claims
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Scopes: &[]string{"read", "query", "run"}, Datasources: ds("p", "q", "r")}); err != nil {
		t.Fatal(err)
	}
	p, ok = e.call(cr.Token, ver, src)
	if !ok || !slices.Equal(p.Scopes, []string{"query", "read"}) || !slices.Equal(p.Datasources, []string{"p", "q"}) {
		t.Fatalf("widened record: %+v", p)
	}
	// no data source on the record: the credential gets an allowlist of nothing, never nil
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{Datasources: ds()}); err != nil {
		t.Fatal(err)
	}
	p, ok = e.call(cr.Token, ver, src)
	if !ok || p.Datasources == nil || len(p.Datasources) != 0 || p.MayUseDatasource("p") || p.MayUseDatasource("q") {
		t.Fatalf("empty record: %#v", p.Datasources)
	}
	// a forbidden scope in the claims contributes nothing (claims are not trusted for more than narrowing)
	if _, err := e.svc.db.Exec(`UPDATE si_identity SET scopes='["read","admin"]' WHERE id=?`, x.ID); err != nil {
		t.Fatal(err)
	}
	p, _ = e.call(cr.Token, ver, src)
	if p.HasScope("admin") || p.HasScope("agent") {
		t.Fatalf("scopes %v", p.Scopes)
	}
}

// SID-2: failures are counted by source address and kid; the identity named in the claims is never charged
func TestFloodWithTheRealKidAndClaims(t *testing.T) {
	e, x, cr := credEnv(t)
	kid, claims, _ := split(t, cr.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Z", 43)
	attacker := "198.51.100.1:5"
	for i := 0; i < 25; i++ {
		if _, ok := e.call(bad, ver, attacker); ok {
			t.Fatal("a bad secret authenticated")
		}
	}
	// the attacker's address is refused (even before any lookup); the identity is not locked and its valid use from elsewhere works
	if !e.svc.addrFails.blocked("198.51.100.1", e.clock()) {
		t.Fatal("20 failures did not block the address")
	}
	if p, ok := e.call(cr.Token, ver, "203.0.113.5:1"); !ok || p.UserID != "svc:"+x.ID {
		t.Fatal("a flood from one address locked or slowed the real caller")
	}
	if len(e.sleeps) != 0 {
		t.Fatalf("a flood from one address delayed requests: %v", e.sleeps)
	}
	g, _ := e.svc.Get(as(admin("A", "alice")), x.ID)
	rows, _ := e.svc.Credentials(as(admin("A", "alice")), x.ID)
	if g.State != StateActive || rows[0].LockedAt != nil {
		t.Fatal("anonymous input locked the identity or the credential")
	}
	// blocked addresses stay blocked for 10 minutes and are free after
	if _, ok := e.call(cr.Token, ver, attacker); ok {
		t.Fatal("a blocked source got through")
	}
	e.advance(10*time.Minute + time.Second)
	if _, ok := e.call(cr.Token, ver, attacker); !ok {
		t.Fatal("a source stayed blocked after the window")
	}
	// no per request audit rows: the bad secrets wrote few rows (one per kid and source per minute)
	if n := e.aud.count("serviceidentity.auth.fail"); n > 3 {
		t.Fatalf("%d audit rows for one flood", n)
	}
}

func TestKidFloodFromManyAddressesDelaysOnlyFailures(t *testing.T) {
	e, x, cr := credEnv(t)
	kid, claims, _ := split(t, cr.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Z", 43)
	for i := 0; i < 130; i++ {
		e.call(bad, ver, fmt.Sprintf("198.51.%d.%d:1", 100+i/200, i%200+1)) // each address fails once or twice only
	}
	if len(e.sleeps) < 25 || e.sleeps[0] != 7*time.Millisecond {
		t.Fatalf("failing requests of a flooded kid were not delayed: %d", len(e.sleeps))
	}
	if e.aud.count("serviceidentity.auth.alarm") != 1 {
		t.Fatalf("alarm rows %d", e.aud.count("serviceidentity.auth.alarm"))
	}
	n := len(e.sleeps)
	p, ok := e.call(cr.Token, ver, "203.0.113.5:1")
	if !ok || p.UserID != "svc:"+x.ID {
		t.Fatal("the valid request was refused during a kid flood")
	}
	if len(e.sleeps) != n {
		t.Fatal("the valid request was delayed")
	}
	if g, _ := e.svc.Get(as(admin("A", "alice")), x.ID); g.State != StateActive {
		t.Fatal("a flood changed the identity")
	}
}

func TestIPv6RotationInsideA64DoesNotEvadeTheLimit(t *testing.T) {
	e, _, cr := credEnv(t)
	kid, claims, _ := split(t, cr.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Z", 43)
	for i := 0; i < 20; i++ {
		e.call(bad, ver, fmt.Sprintf("[2001:db8:7:7:%x::1]:1", i+1))
	}
	if _, ok := e.call(cr.Token, ver, "[2001:db8:7:7:ffff::99]:1"); ok {
		t.Fatal("a fresh address inside the same /64 evaded the limit")
	}
	if _, ok := e.call(cr.Token, ver, "[2001:db8:7:8::1]:1"); !ok {
		t.Fatal("another /64 was refused")
	}
}

// a spoofed X-Forwarded-For from an untrusted peer neither evades nor frames an address
func TestForwardedHeaderFromAnUntrustedPeerIsIgnored(t *testing.T) {
	e, _, cr := credEnv(t)
	kid, claims, _ := split(t, cr.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Z", 43)
	for i := 0; i < 20; i++ {
		e.call(bad, ver, "198.51.100.1:5", "X-Forwarded-For", fmt.Sprintf("192.0.2.%d", i+1))
	}
	if !e.svc.addrFails.blocked("198.51.100.1", e.clock()) {
		t.Fatal("rotating X-Forwarded-For evaded the limit")
	}
	if e.svc.addrFails.blocked("192.0.2.1", e.clock()) {
		t.Fatal("an address named in a spoofed header was framed")
	}
}

func TestAllowedSourceLocksOnACorrectSecretFromElsewhere(t *testing.T) {
	e := newEnv(t, "open")
	e.creds = true
	a := admin("A", "alice")
	x, err := e.svc.Create(as(a), CreateRequest{Name: "ci-locked", Purpose: "ci caller", PurposeKind: "ci", Scopes: []string{"read"}, Datasources: ds("p"), AllowedSources: []string{"10.0.0.0/8"}})
	if err != nil {
		t.Fatal(err)
	}
	cr := e.issue(a, x.ID, false)
	if _, ok := e.call(cr.Token, ver, "10.1.2.3:1"); !ok {
		t.Fatal("the allowed source was refused")
	}
	if _, ok := e.call(cr.Token, ver, "203.0.113.5:1"); ok {
		t.Fatal("a source outside the range was accepted")
	}
	if e.aud.count("serviceidentity.credential.locked") != 1 {
		t.Fatalf("locked rows %d", e.aud.count("serviceidentity.credential.locked"))
	}
	if _, ok := e.call(cr.Token, ver, "10.1.2.3:1"); ok {
		t.Fatal("a locked credential still works")
	}
	// rotation is the way out
	cr2 := e.issue(a, x.ID, true)
	if _, ok := e.call(cr2.Token, ver, "10.1.2.3:1"); !ok {
		t.Fatal("the rotated credential is refused")
	}
	// removing the source restriction is a widening
	e.level, e.stepUp = "standard", false
	if _, err := e.svc.Update(as(a), x.ID, UpdateRequest{AllowedSources: &[]string{}}); code(err) != "step_up_required" {
		t.Fatalf("dropping the source rule: %v", err)
	}
}

// a service principal, however it was built, can administer nothing (SERVICE-IDENTITIES 7)
func TestAServicePrincipalCannotAdministerIdentities(t *testing.T) {
	e, x, cr := credEnv(t)
	p, ok := e.call(cr.Token, ver, "203.0.113.5:1")
	if !ok {
		t.Fatal("refused")
	}
	p.Scopes = []string{"read", "write", "query", "run"} // even with every scope
	ctx := as(p)
	if _, err := e.svc.Create(ctx, CreateRequest{Name: "chain-1", Purpose: "chain", PurposeKind: "ci", Scopes: []string{"read"}, Datasources: ds()}); code(err) != "session_required" {
		t.Fatalf("create: %v", err)
	}
	if _, err := e.svc.IssueCredential(ctx, x.ID, IssueRequest{}); code(err) != "session_required" {
		t.Fatalf("issue: %v", err)
	}
	if _, err := e.svc.SetState(ctx, x.ID, ActionEnable, false); code(err) != "session_required" {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.svc.Update(ctx, x.ID, UpdateRequest{Scopes: &[]string{"read"}}); code(err) != "session_required" {
		t.Fatalf("update: %v", err)
	}
	if _, err := e.svc.Get(ctx, x.ID); err == nil {
		t.Fatal("a service principal read an identity through the engine")
	}
	if l, _ := e.svc.List(ctx); len(l) != 0 {
		t.Fatal("a service principal listed identities")
	}
}

func TestAuditRowsOfAFailureNameOnlyTheKid(t *testing.T) {
	e, _, cr := credEnv(t)
	kid, claims, _ := split(t, cr.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Q", 43)
	e.call(bad, ver, "198.51.100.1:5")
	e.call(credPrefix+"sc_zzzzzzzzzzzz.e30."+strings.Repeat("Q", 43), ver, "198.51.100.2:5")
	e.aud.mu.Lock()
	defer e.aud.mu.Unlock()
	n := 0
	for _, r := range e.aud.rows {
		if r.Action != "serviceidentity.auth.fail" {
			continue
		}
		n++
		b, _ := json.Marshal(r)
		if has(string(b), strings.Repeat("Q", 43)) || has(string(b), claims) || has(string(b), "nbsi_") {
			t.Fatalf("a failure row carries credential material: %s", b)
		}
		if r.Tenant == "" || (r.Tenant != "A" && r.Tenant != audit.SystemTenant) {
			t.Fatalf("tenant %q", r.Tenant)
		}
	}
	if n != 2 {
		t.Fatalf("failure rows %d", n)
	}
}

// R75-04: a busy caller costs one write a minute, and the pending count is written when the service closes
func TestUseTrackingIsThrottled(t *testing.T) {
	e, x, c := credEnv(t)
	for i := 0; i < 50; i++ {
		if _, ok := e.call(c.Token, ver, "203.0.113.5:1"); !ok {
			t.Fatal("refused")
		}
	}
	row, _ := e.svc.db.credByKid(context.Background(), c.Kid)
	if row.UseCount != 1 {
		t.Fatalf("50 uses wrote %d times", row.UseCount)
	}
	e.svc.flushTouches()
	row, _ = e.svc.db.credByKid(context.Background(), c.Kid)
	if row.UseCount != 50 {
		t.Fatalf("after the flush: %d", row.UseCount)
	}
	e.svc.flushTouches() // idempotent
	if row, _ = e.svc.db.credByKid(context.Background(), c.Kid); row.UseCount != 50 {
		t.Fatalf("double flush: %d", row.UseCount)
	}
	_ = x
}

// R75-04: the flood delay holds at most maxDelayed requests at once; the rest are refused without waiting
func TestFloodDelayIsCapped(t *testing.T) {
	e, _, c := credEnv(t)
	kid, claims, _ := split(t, c.Token)
	bad := credPrefix + kid + "." + claims + "." + strings.Repeat("Z", 43)
	for i := 0; i < 100; i++ {
		e.call(bad, ver, fmt.Sprintf("198.51.%d.%d:1", 100+i/200, i%200+1))
	}
	release := make(chan struct{})
	entered := make(chan struct{}, 200)
	e.svc.o.Sleep = func(ctx context.Context, d time.Duration) { entered <- struct{}{}; <-release }
	done := make(chan bool, 200)
	for i := 0; i < 100; i++ {
		go func(i int) {
			_, ok := e.call(bad, ver, fmt.Sprintf("192.0.2.%d:1", i+1))
			done <- ok
		}(i)
	}
	for i := 0; i < 36; i++ { // the requests past the cap return at once
		<-done
	}
	if n := len(entered); n > maxDelayed {
		t.Fatalf("%d requests are held in the delay, cap %d", n, maxDelayed)
	}
	close(release)
	for i := 36; i < 100; i++ {
		<-done
	}
	if got := e.svc.delayed.Load(); got != 0 {
		t.Fatalf("delay counter leaked: %d", got)
	}
}

// R75-03: a blocked source is refused (documented), unless the identity has an allowed source list that contains it
func TestBlockedSourceAndTheAllowedSourceBypass(t *testing.T) {
	e := newEnv(t, "open")
	e.creds = true
	a := admin("A", "alice")
	plain := e.create(a, "plain-ci", []string{"read"}, ds("p"))
	pc := e.issue(a, plain.ID, false)
	ranged, err := e.svc.Create(as(a), CreateRequest{Name: "ranged-ci", Purpose: "ci caller", PurposeKind: "ci", Scopes: []string{"read"}, Datasources: ds("p"), AllowedSources: []string{"10.0.0.0/8"}})
	if err != nil {
		t.Fatal(err)
	}
	rc := e.issue(a, ranged.ID, false)
	shared := "10.9.9.9:1"
	bad := credPrefix + "sc_aaaaaaaaaaaa.e30." + strings.Repeat("Z", 43)
	for i := 0; i < 25; i++ { // somebody behind the same egress address fails 20 times
		e.call(bad, ver, shared)
	}
	if !e.svc.addrFails.blocked("10.9.9.9", e.clock()) {
		t.Fatal("not blocked")
	}
	if _, ok := e.call(pc.Token, ver, shared); ok {
		t.Fatal("a blocked source with no allowed source list was served")
	}
	if _, ok := e.call(rc.Token, ver, shared); !ok {
		t.Fatal("a correct secret from inside the identity's allowed sources was refused during a block")
	}
	if _, ok := e.call(rc.Token, ver, "11.0.0.1:1"); ok {
		t.Fatal("outside the range")
	}
	// requests from a blocked address are neither counted again nor delayed
	n := e.svc.addrFails.count("10.9.9.9", e.clock())
	e.call(bad, ver, shared)
	if e.svc.addrFails.count("10.9.9.9", e.clock()) != n || len(e.sleeps) != 0 {
		t.Fatal("a blocked source kept being counted or delayed")
	}
}
