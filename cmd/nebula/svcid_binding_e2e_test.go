package main

import (
	"strings"
	"testing"
)

// X35.3d through the real binary: bind a service identity to a workflow over the API, run it as the identity, and watch every stop condition,
// the MCP surface (read tools and disable and revoke only) and the refusals (token, other tenant, viewer, stale hash).
func TestServiceIdentityBindingEndToEnd(t *testing.T) {
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open")
	// the binder is a real local user: runs re-read the binder's rights live (R72-11), and a test mode principal is not in the directory
	seed, viewerA, adminB := s.Login("admin", "local"), s.Login("viewer", "local"), s.Login("admin", "tb")
	const pw = "Binder-pass-2026-xyz!"
	s.mustStatus(t, "create the binder", s.Do("POST", "/v1/auth/users", seed, map[string]any{"username": "binder", "password": pw, "roles": []string{"admin"}}), 201)
	lg := s.Do("POST", "/auth/login", "", map[string]string{"username": "binder", "password": pw})
	s.mustStatus(t, "binder login", lg, 200)
	csrf, _ := lg.JSON["csrfToken"].(string)
	cookie := ""
	for _, c := range lg.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "nebula_session=") {
			cookie = strings.SplitN(c, ";", 2)[0]
		}
	}
	if cookie == "" {
		t.Fatalf("no session cookie: %v", lg.Header)
	}
	do := func(m, p string, b any) authzResp { return s.Do(m, p, "", b, "Cookie", cookie, "X-CSRF-Token", csrf) } // the binder's session travels as a cookie
	mint := func(scopes ...string) string {
		r := do("POST", "/v1/tokens", map[string]any{"scopes": scopes, "label": "e2e-" + strings.Join(scopes, "-")})
		if r.Status != 201 {
			t.Fatalf("mint %v: %d %s", scopes, r.Status, r.Raw)
		}
		tok, _ := r.JSON["token"].(string)
		return tok
	}
	dsr := do("POST", "/v1/datasources", map[string]any{"name": "bind-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)
	idr := do("POST", "/v1/service-identities", map[string]any{"name": "nightly-bot", "purpose": "run the nightly workflow", "purposeKind": "workflow", "scopes": []string{"read", "query"}, "datasources": []string{dsID}})
	s.mustStatus(t, "create identity", idr, 200)
	id, _ := idr.JSON["id"].(string)

	def := `{"format":1,"id":"nightly","title":"Nightly","run":{"as":{"kind":"service","identity":"` + id + `","scopes":["read"]},"maxRuntimeMs":30000},"steps":[{"id":"w","type":"wait","durationMs":100}]}`
	s.mustStatus(t, "create workflow", do("POST", "/v1/workflows", def), 200)
	start := func() authzResp { return do("POST", "/v1/workflows/nightly/runs?wait=5", `{}`) }
	if r := start(); r.Status != 403 {
		t.Fatalf("start without a binding: %d %s", r.Status, r.Raw)
	}
	bind := "/v1/service-identity-bindings/workflow/nightly"
	body := map[string]any{"identity": id, "scopes": []string{"read", "write"}}
	// refusals first: a token, a viewer, another tenant, a stale hash, a missing scope list
	tok := mint("read", "write", "admin")
	s.mustStatus(t, "token bind", s.Do("PUT", bind, tok, body), 403)
	if r := s.Do("PUT", bind, viewerA, body); r.Status != 403 && r.Status != 404 {
		t.Fatalf("viewer bind: %d %s", r.Status, r.Raw)
	}
	if r := s.Do("PUT", bind, adminB, body); r.Status != 404 && r.Status != 403 {
		t.Fatalf("other tenant bind: %d %s", r.Status, r.Raw)
	}
	// the hash comes from the preview: bind without it is refused (R81-01)
	pv := do("PUT", bind+"?dryRun=true", body)
	s.mustStatus(t, "dry run", pv, 200)
	hash1, _ := pv.JSON["hash"].(string)
	if r := do("PUT", bind, body); r.Status != 400 || r.Code() != "hash_required" {
		t.Fatalf("bind without expectHash: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "stale hash", do("PUT", bind, map[string]any{"identity": id, "scopes": []string{"read"}, "expectHash": "0000000000000000"}), 409)
	s.mustStatus(t, "no scopes", do("PUT", bind, map[string]any{"identity": id}), 422)
	s.mustStatus(t, "unknown field", do("PUT", bind, map[string]any{"identity": id, "scopes": []string{"read"}, "hash": "x"}), 422)
	s.mustStatus(t, "dry run stored nothing", do("GET", bind, nil), 404)

	body["expectHash"] = hash1
	r := do("PUT", bind, body)
	s.mustStatus(t, "bind", r, 200)
	if got, _ := r.JSON["scopes"].([]any); len(got) != 1 || got[0] != "read" || r.JSON["state"] != "active" {
		t.Fatalf("ceiling: %s", r.Raw)
	}
	if cut, _ := r.JSON["cut"].([]any); len(cut) != 1 || cut[0] != "write" {
		t.Fatalf("cut: %s", r.Raw)
	}
	if r.JSON["binder"] == "" || r.JSON["hash"] == "" {
		t.Fatalf("%s", r.Raw)
	}
	// the binding is readable by the owner and invisible to another tenant
	s.mustStatus(t, "get binding", do("GET", bind, nil), 200)
	s.mustStatus(t, "other tenant get", s.Do("GET", bind, adminB, nil), 404)
	// a run as the identity, with no credential anywhere
	if r := start(); r.Status != 202 || r.JSON["state"] != "succeeded" {
		t.Fatalf("start with the binding: %d %s binding %s", r.Status, r.Raw, do("GET", bind, nil).Raw)
	}
	if got := do("GET", "/v1/service-identities/"+id, nil); got.JSON["credentialMode"] != "none" || got.JSON["credentialVersion"] != float64(0) {
		t.Fatalf("binding created a credential: %s", got.Raw)
	}
	// the workflow is edited: the hash changes, the next start is refused and the binding waits for a review
	def2 := strings.Replace(def, `"durationMs":100`, `"durationMs":150`, 1)
	s.mustStatus(t, "edit workflow", do("PUT", "/v1/workflows/nightly", def2), 200)
	if r := start(); r.Status != 403 {
		t.Fatalf("start after the edit: %d %s", r.Status, r.Raw)
	}
	if g := do("GET", bind, nil); g.JSON["state"] != "pending_review" || g.JSON["reason"] != "hash_mismatch" {
		t.Fatalf("%s", g.Raw)
	}
	// a review of the changed workflow is refused (it needs a new bind); the bind restores it
	s.mustStatus(t, "review changed", do("POST", bind+"/review", map[string]any{"expectHash": "0000000000000000"}), 409)
	pv2 := do("PUT", bind+"?dryRun=true", map[string]any{"identity": id, "scopes": []string{"read", "write"}})
	s.mustStatus(t, "preview after the edit", pv2, 200)
	if h2, _ := pv2.JSON["hash"].(string); h2 == "" || h2 == hash1 {
		t.Fatalf("the edit did not change the hash: %s", pv2.Raw)
	}
	body["expectHash"], _ = pv2.JSON["hash"].(string)
	s.mustStatus(t, "rebind", do("PUT", bind, body), 200)
	if r := start(); r.Status != 202 || r.JSON["state"] != "succeeded" {
		t.Fatalf("start after rebind: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "review unchanged", do("POST", bind+"/review", map[string]any{"expectHash": ""}), 200)

	// MCP: reads, and disable and revoke with approval; nothing that binds, widens or issues
	mt := mint("read", "write")
	tools := s.Do("POST", "/mcp", mt, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	var names []string
	if res, ok := tools.JSON["result"].(map[string]any); ok {
		for _, x := range res["tools"].([]any) {
			names = append(names, x.(map[string]any)["name"].(string))
		}
	}
	has := func(n string) bool {
		for _, x := range names {
			if x == n {
				return true
			}
		}
		return false
	}
	for _, n := range []string{"listServiceIdentities", "getServiceIdentity", "getServiceIdentityBinding", "disableServiceIdentity", "revokeServiceIdentity"} {
		if !has(n) {
			t.Fatalf("tool %s missing from %v", n, names)
		}
	}
	for _, n := range []string{"createServiceIdentity", "updateServiceIdentity", "setServiceIdentityState", "issueServiceIdentityCredential", "listServiceIdentityCredentials", "bindServiceIdentity", "reviewServiceIdentityBinding", "unbindServiceIdentity"} {
		if has(n) {
			t.Fatalf("tool %s must not be offered to agents", n)
		}
	}
	// disable by a token (the safe direction): the next run is refused, enable needs a session
	s.mustStatus(t, "disable by token", s.Do("POST", "/v1/service-identities/"+id+"/disable", mt, nil), 200)
	if r := start(); r.Status != 403 {
		t.Fatalf("start with a disabled identity: %d %s", r.Status, r.Raw)
	}
	s.mustStatus(t, "token cannot enable", s.Do("POST", "/v1/service-identities/"+id+"/state", mt, map[string]any{"action": "enable"}), 403)
	s.mustStatus(t, "read only token cannot disable", s.Do("POST", "/v1/service-identities/"+id+"/revoke", mint("read"), nil), 403)
	s.mustStatus(t, "revoke by token", s.Do("POST", "/v1/service-identities/"+id+"/revoke", mt, nil), 200)
	s.mustStatus(t, "unbind", do("DELETE", bind, nil), 204)
	if g := do("GET", bind, nil); g.Status != 200 || g.JSON["state"] != "revoked" {
		t.Fatalf("%d %s", g.Status, g.Raw)
	}
	au := do("GET", "/v1/audit?limit=200", nil)
	for _, a := range []string{"serviceidentity.bind", "serviceidentity.binding.review", "serviceidentity.unbind", "serviceidentity.binding.pending_review", "serviceidentity.disable", "serviceidentity.revoke"} {
		if !strings.Contains(string(au.Raw), a) {
			t.Errorf("no audit row %s", a)
		}
	}
}
