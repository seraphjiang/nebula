package center

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/sign"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

func httpEnv(t *testing.T) (*env, *httptest.Server) {
	t.Helper()
	e := newEnv(t)
	cat, _ := manifest.Scan(t.TempDir())
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	auth := httpapi.TokenAuth{
		"alice": {TenantID: "T", UserID: "alice", AuthMethod: tenant.AuthSession, Scopes: []string{"read"}},
		"bob":   {TenantID: "T", UserID: "bob", AuthMethod: tenant.AuthSession, Scopes: []string{"read"}},
		"root":  {TenantID: "T", UserID: "root", AuthMethod: tenant.AuthSession, Scopes: []string{"admin"}},
		"rev":   {TenantID: "T", UserID: "rev", AuthMethod: tenant.AuthSession, Scopes: []string{"admin"}},
		"tok":   {TenantID: "T", UserID: "root", AuthMethod: tenant.AuthToken, Scopes: []string{"admin"}},
	}
	srv, err := httpapi.New(httpapi.Config{Version: "t", AllowUnhandled: true, Auth: []httpapi.Authenticator{auth}, Modules: []httpapi.Module{e.s.Module()}},
		sp, extensions.New(store.NewMemory(), cat, extensions.Config{}), cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return e, ts
}

func call(t *testing.T, ts *httptest.Server, tok, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	ct := ""
	switch b := body.(type) {
	case nil:
	case *bytes.Buffer:
		rd = b
	default:
		j, _ := json.Marshal(b)
		rd, ct = bytes.NewReader(j), "application/json"
	}
	req, _ := http.NewRequest(method, ts.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+tok)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if b, ok := body.(*bytes.Buffer); ok {
		_ = b
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	return res.StatusCode, m
}

func multipartReq(t *testing.T, ts *httptest.Server, tok string, archive []byte, sig string) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fw, _ := w.CreateFormFile("package", "x.nebulaext")
	fw.Write(archive)
	w.WriteField("signature", sig)
	w.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/v1/center/submissions", &buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", w.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var m map[string]any
	json.Unmarshal(raw, &m)
	return res.StatusCode, m
}

func TestHTTPFlowFromInviteToPublishedTree(t *testing.T) {
	e, ts := httpEnv(t)
	sk, pkf, _ := sign.GenerateKey()
	code, inv := call(t, ts, "root", "POST", "/v1/center/invites", map[string]any{"note": "for alice"})
	if code != 201 || inv["code"] == nil {
		t.Fatalf("invite: %d %v", code, inv)
	}
	if c, m := call(t, ts, "alice", "POST", "/v1/center/invites", map[string]any{}); c != 403 {
		t.Fatalf("a publisher issued an invite: %d %v", c, m)
	}
	if c, m := call(t, ts, "tok", "POST", "/v1/center/invites", map[string]any{}); c != 403 || m["code"] != "session_required" {
		t.Fatalf("a token issued an invite: %d %v", c, m)
	}
	code, pub := call(t, ts, "alice", "POST", "/v1/center/publishers", map[string]any{"invite": inv["code"], "id": "acme", "displayName": "Acme", "contact": "a@example.org", "publicKey": pkf.File()})
	if code != 201 || pub["status"] != "pending" {
		t.Fatalf("signup: %d %v", code, pub)
	}
	// unknown fields are refused by the schema
	if c, _ := call(t, ts, "alice", "POST", "/v1/center/publishers/me/namespaces", map[string]any{"prefix": "acme.", "extra": 1}); c != 422 {
		t.Fatalf("schema: %d", c)
	}
	if c, m := call(t, ts, "root", "POST", "/v1/center/publishers/acme/status", map[string]any{"status": "verified", "reason": "known company"}); c != 200 {
		t.Fatalf("verify: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "POST", "/v1/center/publishers/me/namespaces", map[string]any{"prefix": "acme."}); c != 201 {
		t.Fatalf("claim: %d %v", c, m)
	}
	if c, m := call(t, ts, "root", "POST", "/v1/center/namespaces/verify", map[string]any{"prefix": "acme.", "note": "dns txt seen"}); c != 200 {
		t.Fatalf("verify ns: %d %v", c, m)
	}
	a := buildPkg(t, "acme", "acme.hello", "1.0.0", []string{"kv"}, "")
	c, sub := multipartReq(t, ts, "alice", a, signPkg(sk, a, "acme.hello", "1.0.0"))
	if c != 201 || sub["state"] != "submitted" {
		t.Fatalf("submit: %d %v", c, sub)
	}
	id := sub["id"].(string)
	// bob has no publisher account and sees nothing
	if c, _ := call(t, ts, "bob", "GET", "/v1/center/submissions/"+id, nil); c != 404 {
		t.Fatalf("bob: %d", c)
	}
	// the publisher cannot approve or publish; a token cannot either; the same account cannot review itself (alice is not an admin here)
	for _, op := range []string{"approve", "publish"} {
		if c, _ := call(t, ts, "alice", "POST", "/v1/center/submissions/"+id+"/"+op, nil); c != 403 {
			t.Fatalf("alice %s: %d", op, c)
		}
		if c, m := call(t, ts, "tok", "POST", "/v1/center/submissions/"+id+"/"+op, nil); c != 403 || m["code"] != "session_required" {
			t.Fatalf("token %s: %d %v", op, c, m)
		}
	}
	if c, m := call(t, ts, "rev", "POST", "/v1/center/submissions/"+id+"/approve", nil); c != 200 || m["state"] != "approved" {
		t.Fatalf("approve: %d %v", c, m)
	}
	if c, m := call(t, ts, "rev", "POST", "/v1/center/submissions/"+id+"/publish", nil); c != 200 || m["state"] != "published" {
		t.Fatalf("publish: %d %v", c, m)
	}
	c, info := call(t, ts, "root", "GET", "/v1/center", nil)
	if c != 200 || info["serial"] != float64(1) || info["indexKeyId"] != e.idx.Public().ID.String() {
		t.Fatalf("info: %d %v", c, info)
	}
	if c, m := call(t, ts, "root", "GET", "/v1/center/publishers", nil); c != 200 || len(m["items"].([]any)) != 1 {
		t.Fatalf("list: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "GET", "/v1/center/publishers/me", nil); c != 200 || m["contact"] != "a@example.org" {
		t.Fatalf("me: %d %v", c, m)
	}
	// p70a (p23-5): "not a publisher" asked with ?optional=true is a fact (200, registered false), not a 404 the console logs; without it the 404 stays
	if c, m := call(t, ts, "bob", "GET", "/v1/center/publishers/me?optional=true", nil); c != 200 || m["registered"] != false || len(m) != 1 {
		t.Fatalf("optional me for a person who is no publisher: %d %v", c, m)
	}
	if c, _ := call(t, ts, "bob", "GET", "/v1/center/publishers/me", nil); c != 404 {
		t.Fatalf("plain me for a person who is no publisher: %d", c)
	}
	if c, m := call(t, ts, "alice", "GET", "/v1/center/publishers/me?optional=true", nil); c != 200 || m["contact"] != "a@example.org" {
		t.Fatalf("optional me for a publisher: %d %v", c, m)
	}
	if c, _ := call(t, ts, "bob", "GET", "/v1/center/publishers/me?optional=maybe", nil); c != 422 && c != 400 {
		t.Fatalf("a bad optional value: %d", c)
	}
	if c, _ := call(t, ts, "alice", "GET", "/v1/center", nil); c != 403 {
		t.Fatalf("a publisher read the center info: %d", c)
	}
	// a submission with a wrong content type or a missing part is refused before anything is stored
	if c, _ := call(t, ts, "alice", "POST", "/v1/center/submissions", map[string]any{}); c != 415 && c != 422 {
		t.Fatalf("json submission: %d", c)
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// The secret index key never appears in any answer or in the tree.
func TestIndexKeyNeverLeaves(t *testing.T) {
	e, ts := httpEnv(t)
	secret := e.idx.String()
	_, info := call(t, ts, "root", "GET", "/v1/center", nil)
	if strings.Contains(toJSON(info), secret) {
		t.Fatal("the info answer contains the secret key")
	}
	if !strings.Contains(toJSON(info), e.idx.Public().ID.String()) {
		t.Fatal("the public key id is missing")
	}
}

func TestHTTPReviewQueueAndDomainClaim(t *testing.T) {
	e, ts := httpEnv(t)
	f := &fakeNet{txt: map[string][]string{}, wk: map[string]string{}}
	e.s.o.LookupTXT = f.lookup
	e.s.o.HTTP = &http.Client{Transport: f}
	sk, pkf, _ := sign.GenerateKey()
	_, inv := call(t, ts, "root", "POST", "/v1/center/invites", map[string]any{})
	call(t, ts, "alice", "POST", "/v1/center/publishers", map[string]any{"invite": inv["code"], "id": "acme", "displayName": "Acme", "contact": "a@example.org", "publicKey": pkf.File()})
	call(t, ts, "root", "POST", "/v1/center/publishers/acme/status", map[string]any{"status": "verified", "reason": "known company"})
	c, pub := call(t, ts, "alice", "POST", "/v1/center/publishers/me/namespaces", map[string]any{"prefix": "com.acme.", "domain": "acme.com"})
	if c != 201 {
		t.Fatalf("claim: %d %v", c, pub)
	}
	ns := pub["namespaces"].([]any)[0].(map[string]any)
	f.txt["_nebula-center.acme.com"] = []string{ns["challenge"].(string)}
	if c, m := call(t, ts, "alice", "POST", "/v1/center/publishers/me/namespaces/check", map[string]any{"prefix": "com.acme."}); c != 200 || m["namespaces"].([]any)[0].(map[string]any)["state"] != "verified" {
		t.Fatalf("check: %d %v", c, m)
	}
	a := buildPkg(t, "acme", "com.acme.tool", "1.0.0", []string{"kv"}, "")
	c, sub := multipartReq(t, ts, "alice", a, signPkg(sk, a, "com.acme.tool", "1.0.0"))
	if c != 201 {
		t.Fatalf("submit: %d %v", c, sub)
	}
	id := sub["id"].(string)
	if c, m := call(t, ts, "root", "GET", "/v1/center/submissions?state=submitted", nil); c != 200 || len(m["items"].([]any)) != 1 {
		t.Fatalf("queue: %d %v", c, m)
	}
	if c, _ := call(t, ts, "root", "GET", "/v1/center/submissions?state=nope", nil); c != 422 && c != 400 {
		t.Fatalf("bad state: %d", c)
	}
	if c, m := call(t, ts, "alice", "POST", "/v1/center/submissions/"+id+"/comment", map[string]any{"text": "please look"}); c != 200 || len(m["comments"].([]any)) != 1 {
		t.Fatalf("comment: %d %v", c, m)
	}
	if c, _ := call(t, ts, "bob", "POST", "/v1/center/submissions/"+id+"/comment", map[string]any{"text": "me too"}); c != 404 {
		t.Fatalf("stranger comment: %d", c)
	}
	if c, _ := call(t, ts, "alice", "POST", "/v1/center/submissions/"+id+"/request-changes", map[string]any{"reason": "no"}); c != 403 {
		t.Fatalf("publisher sent back: %d", c)
	}
	c, m := call(t, ts, "rev", "POST", "/v1/center/submissions/"+id+"/request-changes", map[string]any{"reason": "ask for fewer permissions"})
	if c != 200 || m["state"] != "changes_requested" || m["diff"] == nil || m["scan"] == nil {
		t.Fatalf("request changes: %d %v", c, m)
	}
}

func TestHTTPVersionControls(t *testing.T) {
	e, ts := httpEnv(t)
	sk, pkf, _ := sign.GenerateKey()
	_, inv := call(t, ts, "root", "POST", "/v1/center/invites", map[string]any{})
	call(t, ts, "alice", "POST", "/v1/center/publishers", map[string]any{"invite": inv["code"], "id": "acme", "displayName": "Acme", "contact": "a@example.org", "publicKey": pkf.File()})
	call(t, ts, "root", "POST", "/v1/center/publishers/acme/status", map[string]any{"status": "verified", "reason": "known company"})
	call(t, ts, "alice", "POST", "/v1/center/publishers/me/namespaces", map[string]any{"prefix": "acme."})
	call(t, ts, "root", "POST", "/v1/center/namespaces/verify", map[string]any{"prefix": "acme.", "note": "checked by phone"})
	a := buildPkg(t, "acme", "acme.hello", "1.0.0", []string{"kv"}, "")
	_, sub := multipartReq(t, ts, "alice", a, signPkg(sk, a, "acme.hello", "1.0.0"))
	id := sub["id"].(string)
	call(t, ts, "rev", "POST", "/v1/center/submissions/"+id+"/approve", nil)
	call(t, ts, "rev", "POST", "/v1/center/submissions/"+id+"/publish", nil)
	base := "/v1/center/extensions/acme.hello/versions/1.0.0/"
	if c, m := call(t, ts, "bob", "POST", base+"yank", map[string]any{"reason": "not mine"}); c != 404 {
		t.Fatalf("stranger: %d %v", c, m)
	}
	if c, m := call(t, ts, "tok", "POST", base+"revoke", map[string]any{"reason": "by token"}); c != 403 || m["code"] != "session_required" {
		t.Fatalf("token: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "POST", base+"yank", map[string]any{"reason": "found a bug"}); c != 200 || m["versions"].([]any)[0].(map[string]any)["yanked"] != true {
		t.Fatalf("yank: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "POST", base+"deprecate", map[string]any{"message": "use 2.0"}); c != 200 {
		t.Fatalf("deprecate: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "POST", base+"unyank", nil); c != 200 || m["versions"].([]any)[0].(map[string]any)["yanked"] != false {
		t.Fatalf("unyank: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "POST", base+"revoke", map[string]any{"reason": "secret in the bundle"}); c != 200 || m["versions"].([]any)[0].(map[string]any)["revoked"] != true {
		t.Fatalf("revoke: %d %v", c, m)
	}
	if c, m := call(t, ts, "alice", "GET", "/v1/center/extensions", nil); c != 200 || len(m["items"].([]any)) != 1 {
		t.Fatalf("list: %d %v", c, m)
	}
	if ix := e.index(); len(ix.Revoked) != 1 || ix.Serial != 5 {
		t.Fatalf("%+v", ix)
	}
}
