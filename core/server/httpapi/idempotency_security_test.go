package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"nebula.dev/nebula/api"
	"nebula.dev/nebula/core/server/extensions"
	"nebula.dev/nebula/core/server/manifest"
	"nebula.dev/nebula/core/server/spec"
	"nebula.dev/nebula/core/server/store"
	"nebula.dev/nebula/core/server/tenant"
)

// S-031: the idempotency cache is bound to the caller and never holds a secret.
func idemEnv(t *testing.T, n *atomic.Int64) *env {
	t.Helper()
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cat, _ := manifest.Scan(dir)
	svc := extensions.New(store.NewMemory(), cat, extensions.Config{AllowUnsigned: true})
	pr := func(u string, scopes ...string) tenant.Principal {
		return tenant.Principal{TenantID: "A", UserID: u, Roles: []string{"r"}, Scopes: scopes}
	}
	auth := TokenAuth{
		"read-1":   pr("alice", "read"),
		"read-1b":  pr("alice", "read"), // a second token of the same user
		"read-2":   pr("bob", "read"),
		"admin-1":  pr("alice", "admin"),
		"admin-1b": pr("alice", "admin"),
		"admin-2":  pr("bob", "admin"),
	}
	secret := func(ctx context.Context, r *Request) (any, error) {
		return map[string]any{"token": "secret-" + strconv.FormatInt(n.Add(1), 10), "expiresAt": "2030-01-01T00:00:00Z"}, nil
	}
	// a plain admin operation whose answer names the caller, so a replay across callers is visible
	plain := func(ctx context.Context, r *Request) (any, error) {
		p, _ := tenant.PrincipalFrom(ctx)
		return map[string]any{"id": "ds-" + strconv.FormatInt(n.Add(1), 10), "by": p.UserID}, nil
	}
	srv, err := New(Config{Version: "test", AllowUnhandled: true, Auth: []Authenticator{auth},
		Modules: []Module{stubDatasources("createDatasource"), {Name: "idem-test", Handlers: map[string]Handler{
			"createToken": secret, "rotateToken": secret, "createDatasource": plain}}}}, sp, svc, cat)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &env{t: t, ts: ts, srv: srv, dir: dir}
}

const dsPath = "/v1/datasources"

func TestIdempotencyReplayStillWorksForTheSameCaller(t *testing.T) {
	var n atomic.Int64
	e := idemEnv(t, &n)
	body := map[string]any{"name": "d", "type": "x"}
	a := e.do("POST", dsPath, "admin-1", body, "Idempotency-Key", "k")
	b := e.do("POST", dsPath, "admin-1", body, "Idempotency-Key", "k")
	if a.Status/100 != 2 || b.Header.Get("Idempotent-Replay") != "true" || string(a.Raw) != string(b.Raw) {
		t.Fatalf("same caller must replay: %d %s / %s", a.Status, a.Raw, b.Raw)
	}
}

// S-031: scope check runs before the cache; second user and second token of the same user never see the stored answer.
func TestIdempotencyReplayIsBoundToCaller(t *testing.T) {
	var n atomic.Int64
	e := idemEnv(t, &n)
	body := map[string]any{"name": "d", "type": "x"}
	first := e.do("POST", dsPath, "admin-1", body, "Idempotency-Key", "shared")
	if first.Status/100 != 2 {
		t.Fatalf("setup: %d %s", first.Status, first.Raw)
	}
	// a lower scope token: refused by the scope check, not answered from the cache
	low := e.do("POST", dsPath, "read-1", body, "Idempotency-Key", "shared")
	e.want(low, 403, "insufficient_scope")
	if low.Header.Get("Idempotent-Replay") != "" || strings.Contains(string(low.Raw), "ds-1") {
		t.Fatal("lower scope token got the stored response")
	}
	// another user with the same scope, and another token of the same user: a fresh execution, not a replay
	for _, tok := range []string{"admin-2", "admin-1b"} {
		r := e.do("POST", dsPath, tok, body, "Idempotency-Key", "shared")
		if r.Header.Get("Idempotent-Replay") != "" || string(r.Raw) == string(first.Raw) {
			t.Fatalf("%s got the stored response of another credential: %s", tok, r.Raw)
		}
	}
}

func TestIdempotencyScopeSeparates(t *testing.T) {
	op := &spec.Operation{ID: "x"}
	base := tenant.Principal{TenantID: "A", UserID: "u", TokenID: "t1", Scopes: []string{"read"}, Roles: []string{"r"}}
	k := idemScope(base, op, "/p")
	for name, p := range map[string]tenant.Principal{
		"other user":    {TenantID: "A", UserID: "v", TokenID: "t1", Scopes: []string{"read"}, Roles: []string{"r"}},
		"other token":   {TenantID: "A", UserID: "u", TokenID: "t2", Scopes: []string{"read"}, Roles: []string{"r"}},
		"other scope":   {TenantID: "A", UserID: "u", TokenID: "t1", Scopes: []string{"read", "write"}, Roles: []string{"r"}},
		"other tenant":  {TenantID: "B", UserID: "u", TokenID: "t1", Scopes: []string{"read"}, Roles: []string{"r"}},
		"other role":    {TenantID: "A", UserID: "u", TokenID: "t1", Scopes: []string{"read"}, Roles: []string{"s"}},
		"other session": {TenantID: "A", UserID: "u", TokenID: "t1", AuthMethod: "oidc", Scopes: []string{"read"}, Roles: []string{"r"}},
	} {
		if idemScope(p, op, "/p") == k {
			t.Errorf("%s shares the idempotency scope", name)
		}
	}
	if idemScope(base, &spec.Operation{ID: "y"}, "/p") == k {
		t.Error("other operation shares the scope")
	}
}

func TestSecretResponsesAreNeverReplayed(t *testing.T) {
	var n atomic.Int64
	e := idemEnv(t, &n)
	sp, _ := spec.Parse(api.Spec)
	for _, id := range []string{"createToken", "rotateToken", "putAgentProviderKey"} {
		if !sp.ByID[id].SecretResponse {
			t.Errorf("%s is not flagged x-nebula-secret-response", id)
		}
	}
	// every operation whose success response is the Token schema (it carries the secret) must be flagged
	for _, op := range sp.Ops {
		if returnsToken(sp, op) && !op.SecretResponse {
			t.Errorf("%s returns a Token but is not flagged x-nebula-secret-response", op.ID)
		}
	}
	body := map[string]any{"scopes": []string{"read"}}
	a := e.do("POST", "/v1/tokens", "read-1", body, "Idempotency-Key", "tk")
	b := e.do("POST", "/v1/tokens", "read-1", body, "Idempotency-Key", "tk")
	e.want(a, 201, "")
	e.want(b, 201, "")
	if b.Header.Get("Idempotent-Replay") != "" || string(a.Raw) == string(b.Raw) {
		t.Fatalf("secret response replayed: %s / %s", a.Raw, b.Raw)
	}
	for _, tok := range []string{"read-2", "read-1b"} {
		c := e.do("POST", "/v1/tokens", tok, body, "Idempotency-Key", "tk")
		if string(c.Raw) == string(a.Raw) || string(c.Raw) == string(b.Raw) {
			t.Fatalf("%s got a stored secret", tok)
		}
	}
}

func returnsToken(sp *spec.Spec, op *spec.Operation) bool {
	paths, _ := sp.Raw["paths"].(map[string]any)
	item, _ := paths[op.Path].(map[string]any)
	ov, _ := item[strings.ToLower(op.Method)].(map[string]any)
	rs, _ := ov["responses"].(map[string]any)
	for code, v := range rs {
		if code == "default" {
			continue
		}
		j, _ := json.Marshal(v)
		if strings.Contains(string(j), `schemas/Token"`) {
			return true
		}
	}
	return false
}

// secretProps are property names that mean a response carries a credential (R48-11). A match is judged on the lower case name.
func secretPropName(n string) bool {
	l := strings.ToLower(n)
	for _, w := range []string{"secret", "token", "password", "passwd", "credential", "apikey", "api_key", "privatekey", "private_key"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return l == "key"
}

// walkSecretProps follows $ref and returns the secret looking property names of a schema (depth bounded, cycles cut).
func walkSecretProps(sp *spec.Spec, node any, seen map[string]bool, depth int, out *[]string) {
	if depth > 8 {
		return
	}
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok {
			if seen[ref] {
				return
			}
			seen[ref] = true
			cur := any(sp.Raw)
			for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
				m, _ := cur.(map[string]any)
				cur = m[part]
			}
			walkSecretProps(sp, cur, seen, depth+1, out)
			return
		}
		if props, ok := v["properties"].(map[string]any); ok {
			for name, p := range props {
				if secretPropName(name) {
					*out = append(*out, name)
				}
				walkSecretProps(sp, p, seen, depth+1, out)
			}
		}
		for _, k := range []string{"items", "allOf", "oneOf", "anyOf", "additionalProperties"} {
			walkSecretProps(sp, v[k], seen, depth+1, out)
		}
	case []any:
		for _, x := range v {
			walkSecretProps(sp, x, seen, depth+1, out)
		}
	}
}

// secretLintReviewed lists operations whose success response has a secret looking property that is not a secret (reviewed, with the reason).
var secretLintReviewed = map[string]string{}

// TestEveryPostWithASecretInItsResponseIsFlagged is the spec lint of R48-11: a POST whose 2xx response schema has a property named
// secret, token, password, key or credential must carry x-nebula-secret-response (so the idempotency cache never stores the value).
func TestEveryPostWithASecretInItsResponseIsFlagged(t *testing.T) {
	sp, err := spec.Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	paths, _ := sp.Raw["paths"].(map[string]any)
	checked := 0
	for _, op := range sp.Ops {
		if op.Method != http.MethodPost {
			continue
		}
		item, _ := paths[op.Path].(map[string]any)
		ov, _ := item["post"].(map[string]any)
		rs, _ := ov["responses"].(map[string]any)
		var found []string
		for code, r := range rs {
			if !strings.HasPrefix(code, "2") {
				continue
			}
			walkSecretProps(sp, r, map[string]bool{}, 0, &found)
		}
		checked++
		if len(found) > 0 && !op.SecretResponse && secretLintReviewed[op.ID] == "" {
			t.Errorf("%s returns %v but is not flagged x-nebula-secret-response (flag it, or review it into secretLintReviewed with a reason)", op.ID, found)
		}
	}
	if checked < 30 {
		t.Fatalf("only %d POST operations scanned", checked)
	}
	// the lint itself: an unflagged copy of createToken is caught
	var found []string
	walkSecretProps(sp, map[string]any{"$ref": "#/components/schemas/Token"}, map[string]bool{}, 0, &found)
	if len(found) == 0 {
		t.Error("the walker does not see the Token secret")
	}
}
