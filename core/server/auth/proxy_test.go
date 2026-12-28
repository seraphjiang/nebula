package auth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
)

const (
	pxSecret = "0123456789abcdef0123456789abcdef-proxy-secret"
	pxBase   = "/nebula"
	pxSigner = "arn:aws:elasticloadbalancing:us-west-2:<account>:loadbalancer/app/example/50dc6c495c0c9188"
	pxKid    = "aaaaaaaa-1111-2222-3333-bbbbbbbbbbbb"
)

// pxEnv runs the identity module and trusted-proxy auth in one real server behind a base path, the hosted setup.
type pxEnv struct {
	t     *testing.T
	svc   *Service
	ts    *httptest.Server
	pa    *httpapi.ProxyAuth
	alb   *ecdsa.PrivateKey
	admin []string
}

func newPxEnv(t *testing.T, admins []string, withALB bool) *pxEnv {
	t.Helper()
	db, err := OpenDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var out bytes.Buffer
	svc, err := New(Config{DB: db, BasePath: pxBase, DefaultTenant: "local", HashParams: &fastHash, Out: &out, InsecureCookies: true, Audit: &recAudit{}})
	if err != nil {
		t.Fatal(err)
	}
	e := &pxEnv{t: t, svc: svc, admin: admins}
	e.pa, err = httpapi.NewProxyAuth(pxSecret, "demo", admins)
	if err != nil {
		t.Fatal(err)
	}
	if withALB {
		e.alb, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		der, _ := x509.MarshalPKIXPublicKey(&e.alb.PublicKey)
		keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/"+pxKid {
				w.Write(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(keys.Close)
		v, err := httpapi.NewALBVerifier(pxSigner)
		if err != nil {
			t.Fatal(err)
		}
		v.SetKeyEndpoint(keys.URL)
		e.pa.WithALB(v, nil)
	}
	e.pa.WithMapper(svc.MapProxy)
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	cat, _ := manifest.Scan(t.TempDir())
	// the proxy authenticator goes first, exactly as in `nebula serve`; the module appends its own after it
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, BasePath: pxBase, Auth: []httpapi.Authenticator{e.pa},
		Modules: []httpapi.Module{svc.Module()}}, sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	e.ts = httptest.NewServer(srv)
	t.Cleanup(e.ts.Close)
	return e
}

func (e *pxEnv) albToken(sub, email string, key *ecdsa.PrivateKey) string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	signing := enc(map[string]any{"alg": "ES256", "kid": pxKid, "signer": pxSigner}) + "." +
		enc(map[string]any{"sub": sub, "email": email, "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix()})
	d := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, key, d[:])
	if err != nil {
		e.t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type pxResp struct {
	status int
	json   map[string]any
	list   []any
	raw    string
}

func (e *pxEnv) get(path string, hdr map[string]string) pxResp {
	return e.call("GET", path, nil, hdr)
}

func (e *pxEnv) call(method, path string, body any, hdr map[string]string) pxResp {
	e.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := pxResp{status: res.StatusCode, raw: string(raw)}
	_ = json.Unmarshal(raw, &out.json)
	if out.json != nil {
		out.list, _ = out.json["items"].([]any)
	}
	return out
}

func proxyHdr(user string, extra ...string) map[string]string {
	h := map[string]string{httpapi.HeaderProxySecret: pxSecret, httpapi.HeaderUser: user}
	for i := 0; i+1 < len(extra); i += 2 {
		h[extra[i]] = extra[i+1]
	}
	return h
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestProxyIdentityBecomesAUserWithRoles(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	me := pxBase + "/v1/auth/me"

	// the admin allowlist grants admin and the account shows up in the user list
	r := e.get(me, proxyHdr("boss@example.com"))
	if r.status != 200 || !slices.Contains(strs(r.json["scopes"]), "admin") || r.json["tenant"] != "demo" {
		t.Fatalf("admin via proxy: %d %s", r.status, r.raw)
	}
	adminID := r.json["id"].(string)
	if !strings.HasPrefix(adminID, "u_") {
		t.Errorf("principal should be the stored user, got %q", adminID)
	}
	if again := e.get(me, proxyHdr("boss@example.com")); again.json["id"] != adminID {
		t.Errorf("the same identity must map to the same user: %v vs %v", again.json["id"], adminID)
	}
	users := e.get(pxBase+"/v1/auth/users", proxyHdr("boss@example.com"))
	if users.status != 200 || len(users.list) != 1 || users.list[0].(map[string]any)["external"] != true {
		t.Fatalf("users: %d %s", users.status, users.raw)
	}

	// a plain user gets the old baseline and nothing more
	r = e.get(me, proxyHdr("pat@example.com"))
	sc := strs(r.json["scopes"])
	if r.status != 200 || slices.Contains(sc, "admin") || slices.Contains(sc, "write") || !slices.Contains(sc, "read") || !slices.Contains(sc, "agent") {
		t.Fatalf("plain user: %d %s", r.status, r.raw)
	}
	if c := e.get(pxBase+"/v1/auth/users", proxyHdr("pat@example.com")); c.status != 403 {
		t.Errorf("plain user listed users: %d", c.status)
	}

	// an admin maps a group to a role; forwarded groups then grant it, and only with the secret
	if r := e.call("PUT", pxBase+"/v1/auth/group-mappings", map[string]string{"group": "ops", "role": "editor"}, proxyHdr("boss@example.com")); r.status/100 != 2 {
		t.Fatalf("put group mapping: %d %s", r.status, r.raw)
	}
	if sc := strs(e.get(me, proxyHdr("pat@example.com")).json["scopes"]); slices.Contains(sc, "write") {
		t.Error("write granted without the group")
	}
	withGroup := e.get(me, proxyHdr("pat@example.com", httpapi.HeaderGroups, "eng, ops"))
	if sc := strs(withGroup.json["scopes"]); !slices.Contains(sc, "write") || slices.Contains(sc, "admin") {
		t.Errorf("group mapping not applied: %s", withGroup.raw)
	}
	// removing the group from the next request revokes the role; the mapping cannot be self asserted without the secret
	if sc := strs(e.get(me, proxyHdr("pat@example.com")).json["scopes"]); slices.Contains(sc, "write") {
		t.Error("role survived the group disappearing")
	}
	forged := e.get(me, map[string]string{httpapi.HeaderUser: "pat@example.com", httpapi.HeaderGroups: "ops"})
	if forged.status != 401 {
		t.Errorf("identity headers without the proxy secret were accepted: %d", forged.status)
	}
	wrong := proxyHdr("pat@example.com", httpapi.HeaderGroups, "ops")
	wrong[httpapi.HeaderProxySecret] = strings.Repeat("x", 40)
	if r := e.get(me, wrong); r.status != 401 {
		t.Errorf("wrong secret accepted: %d", r.status)
	}
}

func TestProxyAdminAllowlistIsTheSourceOfTruth(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	me := pxBase + "/v1/auth/me"
	if !slices.Contains(strs(e.get(me, proxyHdr("boss@example.com")).json["scopes"]), "admin") {
		t.Fatal("not admin")
	}
	// the allowlist shrinks (new process with the same database): the stored admin role must not linger
	pa2, _ := httpapi.NewProxyAuth(pxSecret, "demo", []string{"someone-else@example.com"})
	pa2.WithMapper(e.svc.MapProxy)
	r, _ := http.NewRequest("GET", pxBase+"/v1/auth/me", nil)
	r.Header.Set(httpapi.HeaderProxySecret, pxSecret)
	r.Header.Set(httpapi.HeaderUser, "boss@example.com")
	p, ok := pa2.Authenticate(r)
	if !ok || slices.Contains(p.Scopes, "admin") || slices.Contains(p.Roles, "admin") {
		t.Fatalf("removed from the allowlist but still admin: %+v %v", p, ok)
	}
	// and with nobody on the allowlist nobody is admin
	pa3, _ := httpapi.NewProxyAuth(pxSecret, "demo", nil)
	pa3.WithMapper(e.svc.MapProxy)
	if p, ok := pa3.Authenticate(r); !ok || slices.Contains(p.Scopes, "admin") {
		t.Fatalf("empty allowlist: %+v", p)
	}
}

func TestProxyUserCanBeDisabledAndStaysInItsTenant(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	me := pxBase + "/v1/auth/me"
	id := e.get(me, proxyHdr("pat@example.com")).json["id"].(string)
	// disabling the stored user locks the proxied identity out even though the proxy still vouches for it
	d := true
	if _, err := e.svc.UpdateUser(t.Context(), "demo", id, UserPatch{Disabled: &d}); err != nil {
		t.Fatal(err)
	}
	if r := e.get(me, proxyHdr("pat@example.com")); r.status != 401 {
		t.Errorf("disabled proxy user: %d %s", r.status, r.raw)
	}
	// a user of the same name in another tenant is a different account
	if u, _ := e.svc.userByName(t.Context(), "local", "pat@example.com"); u != nil {
		t.Error("proxy user leaked into another tenant")
	}
}

func TestProxyUserNeverMergesWithALocalAccount(t *testing.T) {
	e := newPxEnv(t, nil, false)
	// a local admin called "root" exists in the proxy tenant; a proxied identity displayed as "root" must not inherit it
	if _, err := e.svc.CreateUser(t.Context(), "demo", "root", "a long enough password 123", []string{"admin"}); err != nil {
		t.Fatal(err)
	}
	r := e.get(pxBase+"/v1/auth/me", proxyHdr("root"))
	if r.status != 200 || slices.Contains(strs(r.json["scopes"]), "admin") {
		t.Fatalf("proxy identity took over a local admin: %d %s", r.status, r.raw)
	}
	names := map[string]bool{}
	local, _ := e.svc.ListUsers(t.Context(), "demo")
	for _, u := range local {
		names[u.Username] = u.External
	}
	if len(local) != 2 || names["root"] {
		t.Errorf("want the local root plus a separate, disambiguated proxy user: %v", names)
	}
}

// Both authenticators are live: a browser with a cookie session (local login, behind the base path) and a
// proxied request are told apart, each as its own user.
func TestCookieSessionsStillWorkNextToProxyAuth(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	if _, err := e.svc.CreateUser(t.Context(), "local", "lena", "a long enough password 123", []string{"editor"}); err != nil {
		t.Fatal(err)
	}
	login := e.call("POST", pxBase+"/auth/login", map[string]string{"username": "lena", "password": "a long enough password 123"}, nil)
	if login.status != 200 {
		t.Fatalf("login behind the base path: %d %s", login.status, login.raw)
	}
	// replay the cookie the way a browser would: it is scoped to the base path
	r, _ := http.NewRequest("POST", e.ts.URL+pxBase+"/auth/login", strings.NewReader(`{"username":"lena","password":"a long enough password 123"}`))
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	var sess *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == cookieSession {
			sess = c
		}
	}
	if sess == nil || sess.Path != pxBase+"/" || !sess.HttpOnly {
		t.Fatalf("session cookie: %+v", sess)
	}
	get := func(path string, addCookie bool, hdr map[string]string) pxResp {
		req, _ := http.NewRequest("GET", e.ts.URL+path, nil)
		if addCookie {
			req.AddCookie(sess)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rs, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer rs.Body.Close()
		b, _ := io.ReadAll(rs.Body)
		out := pxResp{status: rs.StatusCode, raw: string(b)}
		_ = json.Unmarshal(b, &out.json)
		return out
	}
	me := pxBase + "/v1/auth/me"
	if r := get(me, true, nil); r.status != 200 || r.json["name"] != "lena" || r.json["tenant"] != "local" {
		t.Fatalf("cookie session: %d %s", r.status, r.raw)
	}
	if r := get(me, false, nil); r.status != 401 {
		t.Errorf("anonymous: %d", r.status)
	}
	if r := get(me, false, proxyHdr("boss@example.com")); r.status != 200 || r.json["tenant"] != "demo" || !slices.Contains(strs(r.json["scopes"]), "admin") {
		t.Fatalf("proxied request: %d %s", r.status, r.raw)
	}
	// a cookie plus a bogus proxy secret still falls through to the cookie, not to the proxy identity
	if r := get(me, true, map[string]string{httpapi.HeaderProxySecret: "nope", httpapi.HeaderUser: "boss@example.com"}); r.json["name"] != "lena" {
		t.Errorf("bad secret must not change who the cookie says you are: %s", r.raw)
	}
}

func TestProxyWithSignedLoadBalancerToken(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, true)
	me := pxBase + "/v1/auth/me"
	good := e.albToken("sub-1", "boss@example.com", e.alb)
	h := proxyHdr("sub-1", httpapi.HeaderALBData, good)
	if r := e.get(me, h); r.status != 200 || !slices.Contains(strs(r.json["scopes"]), "admin") {
		t.Fatalf("signed token: %d %s", r.status, r.raw)
	}
	if r := e.get(me, proxyHdr("sub-1")); r.status != 401 {
		t.Errorf("missing signed token accepted: %d", r.status)
	}
	// identity header must agree with the signed subject
	if r := e.get(me, proxyHdr("sub-2", httpapi.HeaderALBData, good)); r.status != 401 {
		t.Errorf("mismatching forwarded user accepted: %d", r.status)
	}
	// a token signed by some other key is rejected
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if r := e.get(me, proxyHdr("sub-1", httpapi.HeaderALBData, e.albToken("sub-1", "boss@example.com", other))); r.status != 401 {
		t.Errorf("forged token accepted: %d", r.status)
	}
	// the stored user is keyed by the signed subject, not the email, so the email can change without orphaning it
	id1 := e.get(me, h).json["id"]
	if id2 := e.get(me, proxyHdr("sub-1", httpapi.HeaderALBData, e.albToken("sub-1", "renamed@example.com", e.alb))).json["id"]; id1 != id2 {
		t.Errorf("same subject, different email, different user: %v %v", id1, id2)
	}
}

// P10-14 (X25.86): through the proxy too, the admin scope of a ROLE does not widen the role's data source list, while an operator
// configured administrator (the allowlist) keeps every data source.
func TestProxyRoleAdminKeepsItsDatasourceList(t *testing.T) {
	e := newPxEnv(t, []string{"boss@example.com"}, false)
	boss := proxyHdr("boss@example.com")
	me := pxBase + "/v1/auth/me"
	if r := e.call("PUT", pxBase+"/v1/auth/roles/delegate", map[string]any{"scopes": []string{"admin", "read", "query"}, "datasources": []string{"prometheus"}}, boss); r.status/100 != 2 {
		t.Fatalf("put role: %d %s", r.status, r.raw)
	}
	if r := e.call("PUT", pxBase+"/v1/auth/group-mappings", map[string]string{"group": "ops", "role": "delegate"}, boss); r.status/100 != 2 {
		t.Fatalf("group mapping: %d %s", r.status, r.raw)
	}
	if r := e.get(me, boss); r.json["datasources"] != nil {
		t.Errorf("the allowlisted administrator lost data sources: %v", r.json["datasources"])
	}
	// a new proxy user also holds the default role (all data sources); a person whose only role is the delegate role is limited
	patID := e.get(me, proxyHdr("pat@example.com")).json["id"].(string)
	if r := e.call("PATCH", pxBase+"/v1/auth/users/"+patID, map[string]any{"roles": []string{"delegate"}}, boss); r.status/100 != 2 {
		t.Fatalf("give pat the delegate role: %d %s", r.status, r.raw)
	}
	r := e.get(me, proxyHdr("pat@example.com"))
	ds, _ := r.json["datasources"].([]any)
	if !slices.Contains(strs(r.json["scopes"]), "admin") || len(ds) != 1 || ds[0] != "prometheus" {
		t.Fatalf("a delegated administrator through the proxy: %s", r.raw)
	}
	// and cannot hand out a role for all data sources
	if r := e.call("PUT", pxBase+"/v1/access/roles/wide", map[string]any{"scopes": []string{"read"}, "datasources": []string{"*"}}, proxyHdr("pat@example.com")); r.status != 403 {
		t.Errorf("a role for all data sources by a delegated administrator: %d %s", r.status, r.raw)
	}
}
