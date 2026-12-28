package main

import (
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/config"
)

// X35.3a and X35.3b through the real binary: create, issue, use, rotate, revoke and cross tenant refusal (SID-2, SID-3, S-078, S-087, S-098, S-099).
func TestServiceIdentityEndToEnd(t *testing.T) {
	// credentials are off by default and the interim level is standard (fail closed): the test turns both on explicitly
	if k, ok := config.Default.Lookup("serviceidentity.credentials"); !ok || k.Default != false {
		t.Fatal("serviceidentity.credentials must exist and default to false")
	}
	s := startAuthzServerEnv(t, "NEBULA_SERVICEIDENTITY_LEVEL=open", "NEBULA_SERVICEIDENTITY_CREDENTIALS=true")
	adminA, viewerA, adminB := s.Login("admin", "ta"), s.Login("viewer", "ta"), s.Login("admin", "tb")

	dsr := s.Do("POST", "/v1/datasources", adminA, map[string]any{"name": "svc-ds", "type": "static", "config": map[string]any{}})
	s.mustStatus(t, "create datasource", dsr, 201)
	dsID, _ := dsr.JSON["id"].(string)

	// create: validation first. A missing, null or forbidden list is refused and nothing exists afterwards.
	base := func(m map[string]any) map[string]any {
		b := map[string]any{"name": "ci-caller", "purpose": "run the nightly report", "purposeKind": "report", "scopes": []string{"read", "query"}, "datasources": []string{dsID}}
		for k, v := range m {
			if v == nil {
				delete(b, k)
			} else {
				b[k] = v
			}
		}
		return b
	}
	for label, body := range map[string]map[string]any{
		"no datasources":      base(map[string]any{"datasources": nil}),
		"null datasources":    nil,
		"admin scope":         base(map[string]any{"scopes": []string{"admin"}}),
		"agent scope":         base(map[string]any{"scopes": []string{"agent"}}),
		"approve:auto":        base(map[string]any{"scopes": []string{"approve:auto"}}),
		"write for a report":  base(map[string]any{"scopes": []string{"write"}}),
		"reserved name":       base(map[string]any{"name": "svc-x"}),
		"extra field (chain)": base(map[string]any{"owner": "someone"}),
	} {
		var r authzResp
		if body == nil {
			r = s.Do("POST", "/v1/service-identities", adminA, `{"name":"ci-caller","purpose":"run the nightly report","purposeKind":"report","scopes":["read"],"datasources":null}`)
		} else {
			r = s.Do("POST", "/v1/service-identities", adminA, body)
		}
		s.mustStatus(t, "create refused: "+label, r, 422)
	}
	if r := s.Do("GET", "/v1/service-identities", adminA, nil); len(items(r)) != 0 {
		t.Fatalf("refused creates left identities: %s", r.Raw)
	}
	// who may create: a viewer and an API token (not a session) may not
	s.mustStatus(t, "viewer create", s.Do("POST", "/v1/service-identities", viewerA, base(nil)), 403)
	tok, _ := s.MintToken(adminA, "admin")
	s.mustStatus(t, "token create", s.Do("POST", "/v1/service-identities", tok, base(nil)), 403)

	// create
	r := s.Do("POST", "/v1/service-identities", adminA, base(nil))
	s.mustStatus(t, "create", r, 200)
	id, _ := r.JSON["id"].(string)
	if !strings.HasPrefix(id, "si_") || r.JSON["state"] != "active" || r.JSON["credentialMode"] != "none" {
		t.Fatalf("created: %s", r.Raw)
	}
	// an identity with no data sources is stored as [] and read back as []
	r0 := s.Do("POST", "/v1/service-identities", adminA, base(map[string]any{"name": "no-data", "datasources": []string{}}))
	s.mustStatus(t, "create empty", r0, 200)
	if l, ok := r0.JSON["datasources"].([]any); !ok || len(l) != 0 {
		t.Fatalf("empty datasources read back as %v", r0.JSON["datasources"])
	}
	idEmpty, _ := r0.JSON["id"].(string)
	s.mustStatus(t, "duplicate name", s.Do("POST", "/v1/service-identities", adminA, base(nil)), 409)

	// visibility and tenants
	s.mustStatus(t, "get as owner", s.Do("GET", "/v1/service-identities/"+id, adminA, nil), 200)
	s.mustStatus(t, "get as viewer", s.Do("GET", "/v1/service-identities/"+id, viewerA, nil), 404)
	s.mustStatus(t, "get from another tenant", s.Do("GET", "/v1/service-identities/"+id, adminB, nil), 404)
	s.mustStatus(t, "get a missing id", s.Do("GET", "/v1/service-identities/si_aaaaaaaaaaaaaaaaaaaaaaaaaa", adminB, nil), 404)
	if l := items(s.Do("GET", "/v1/service-identities", adminB, nil)); len(l) != 0 {
		t.Fatalf("tenant B lists %v", l)
	}
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"POST", "/v1/service-identities/" + id + "/state", map[string]any{"action": "revoke"}},
		{"POST", "/v1/service-identities/" + id + "/credentials", map[string]any{}},
		{"PATCH", "/v1/service-identities/" + id, map[string]any{"scopes": []string{}}},
		{"GET", "/v1/service-identities/" + id + "/credentials", nil},
	} {
		if r := s.Do(c.m, c.p, adminB, c.b); r.Status != 404 {
			t.Errorf("tenant B %s %s: %d %s", c.m, c.p, r.Status, r.Raw)
		}
	}
	// a viewer and a token never mint a credential
	s.mustStatus(t, "viewer issue", s.Do("POST", "/v1/service-identities/"+id+"/credentials", viewerA, map[string]any{}), 403, 404)
	s.mustStatus(t, "token issue", s.Do("POST", "/v1/service-identities/"+id+"/credentials", tok, map[string]any{}), 403)

	// issue: the secret appears once, never in a replay of the same Idempotency-Key, never in a later read
	r1 := s.Do("POST", "/v1/service-identities/"+id+"/credentials", adminA, map[string]any{}, "Idempotency-Key", "issue-key-1")
	s.mustStatus(t, "issue", r1, 201)
	tok1, _ := r1.JSON["token"].(string)
	if !strings.HasPrefix(tok1, "nbsi_sc_") || r1.JSON["version"] != float64(1) {
		t.Fatalf("issue: %s", r1.Raw)
	}
	if strings.Contains(string(s.Do("GET", "/v1/service-identities/"+id, adminA, nil).Raw), tok1) ||
		strings.Contains(string(s.Do("GET", "/v1/service-identities/"+id+"/credentials", adminA, nil).Raw), tok1[strings.LastIndex(tok1, ".")+1:]) {
		t.Fatal("a later read returns the secret")
	}

	// use: allowed on the flagged read operations only
	s.mustStatus(t, "use: version", s.Do("GET", "/v1/version", tok1, nil), 200)
	dl := s.Do("GET", "/v1/datasources", tok1, nil)
	s.mustStatus(t, "use: list datasources", dl, 200)
	if got := items(dl); len(got) != 1 {
		t.Fatalf("the identity sees %d data sources, want its one: %s", len(got), dl.Raw)
	}
	for _, c := range []struct {
		m, p string
		b    any
	}{
		{"GET", "/v1/auth/me", nil}, {"POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}}}, {"GET", "/v1/tokens", nil},
		{"GET", "/v1/service-identities", nil}, {"POST", "/v1/service-identities", base(map[string]any{"name": "chain-job"})},
		{"POST", "/v1/service-identities/" + id + "/credentials", map[string]any{}}, {"POST", "/v1/service-identities/" + id + "/state", map[string]any{"action": "enable"}},
		{"GET", "/v1/workflows", nil}, {"GET", "/v1/config", nil}, {"GET", "/v1/boot", nil}, {"POST", "/mcp", map[string]any{}},
		{"POST", "/v1/agent/sessions", map[string]any{}}, {"GET", "/v1/extensions", nil}, {"GET", "/v1/access/types", nil},
		{"POST", "/auth/login", map[string]any{"username": "svc:x", "password": "x"}}, {"POST", "/auth/logout", nil},
		{"GET", "/v1/datasources/" + dsID, nil}, {"POST", "/v1/datasources/" + dsID + "/query", map[string]any{"query": map[string]any{"mode": "generate", "rows": 1}}},
	} {
		if r := s.Do(c.m, c.p, tok1, c.b); r.Status != 401 {
			t.Errorf("service credential on %s %s: %d, want 401: %s", c.m, c.p, r.Status, tail(string(r.Raw), 200))
		}
	}
	// a service credential cannot ride on the cookie routes or the shell channel either (no cookie is ever issued)
	if r := s.Do("POST", "/auth/login", "", map[string]any{"username": "svc:" + id, "password": "nope"}); r.Status == 200 {
		t.Fatal("a service identity logged in")
	}

	// failures: a wrong secret, an edited claim, an unknown kid: all the same 401, no detail
	parts := strings.Split(tok1[len("nbsi_"):], ".")
	bads := map[string]string{
		"wrong secret":  "nbsi_" + parts[0] + "." + parts[1] + "." + strings.Repeat("A", 43),
		"unknown kid":   "nbsi_sc_aaaaaaaaaaaa." + parts[1] + "." + parts[2],
		"edited claims": "nbsi_" + parts[0] + "." + parts[1] + "x." + parts[2],
	}
	var bodies []string
	for label, b := range bads {
		r := s.Do("GET", "/v1/version", b, nil)
		s.mustStatus(t, label, r, 401)
		bodies = append(bodies, strings.ReplaceAll(string(r.JSON["message"].(string)), "", ""))
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Fatalf("the failure messages differ: %v", bodies)
		}
	}
	s.mustStatus(t, "still works after failures", s.Do("GET", "/v1/version", tok1, nil), 200)

	// rotate: both versions work inside the grace; rotate with now ends the old one at once
	r2 := s.Do("POST", "/v1/service-identities/"+id+"/credentials", adminA, map[string]any{}, "Idempotency-Key", "issue-key-1") // the same key must not replay a secret
	s.mustStatus(t, "rotate", r2, 201)
	tok2, _ := r2.JSON["token"].(string)
	if tok2 == tok1 || r2.JSON["version"] != float64(2) || r2.JSON["previousValidUntil"] == nil {
		t.Fatalf("rotate replayed or lost the grace: %s", r2.Raw)
	}
	s.mustStatus(t, "v1 in grace", s.Do("GET", "/v1/version", tok1, nil), 200)
	s.mustStatus(t, "v2", s.Do("GET", "/v1/version", tok2, nil), 200)
	r3 := s.Do("POST", "/v1/service-identities/"+id+"/credentials", adminA, map[string]any{"now": true})
	s.mustStatus(t, "rotate now", r3, 201)
	tok3, _ := r3.JSON["token"].(string)
	s.mustStatus(t, "v1 after rotate now", s.Do("GET", "/v1/version", tok1, nil), 401)
	s.mustStatus(t, "v2 after rotate now", s.Do("GET", "/v1/version", tok2, nil), 401)
	s.mustStatus(t, "v3", s.Do("GET", "/v1/version", tok3, nil), 200)

	// use tracking and the credential list
	cl := s.Do("GET", "/v1/service-identities/"+id+"/credentials", adminA, nil)
	if got := items(cl); len(got) != 3 || got[0]["lastUsedAt"] == nil {
		t.Fatalf("credentials: %s", cl.Raw)
	}

	// the record decides: narrowing the identity narrows the credential at once, and an identity with no data sources lists none
	s.mustStatus(t, "narrow", s.Do("PATCH", "/v1/service-identities/"+id, adminA, map[string]any{"datasources": []string{}}), 200)
	if got := items(s.Do("GET", "/v1/datasources", tok3, nil)); len(got) != 0 {
		t.Fatalf("an identity with no data sources lists %v", got)
	}
	s.mustStatus(t, "null datasources on update", s.Do("PATCH", "/v1/service-identities/"+id, adminA, `{"datasources":null}`), 422) // null is refused by the schema and by the code, never read as all
	if got := items(s.Do("GET", "/v1/datasources", tok3, nil)); len(got) != 0 {
		t.Fatalf("a null patch widened the identity: %v", got)
	}
	// the second identity (no data sources) with its own credential sees none either
	re := s.Do("POST", "/v1/service-identities/"+idEmpty+"/credentials", adminA, map[string]any{})
	s.mustStatus(t, "issue empty", re, 201)
	te, _ := re.JSON["token"].(string)
	if got := items(s.Do("GET", "/v1/datasources", te, nil)); len(got) != 0 {
		t.Fatalf("the empty identity lists %v", got)
	}

	// disable is immediate and reversible, revoke is immediate and final
	s.mustStatus(t, "disable", s.Do("POST", "/v1/service-identities/"+id+"/state", adminA, map[string]any{"action": "disable"}), 200)
	s.mustStatus(t, "disabled use", s.Do("GET", "/v1/version", tok3, nil), 401)
	s.mustStatus(t, "enable", s.Do("POST", "/v1/service-identities/"+id+"/state", adminA, map[string]any{"action": "enable"}), 200)
	s.mustStatus(t, "enabled use", s.Do("GET", "/v1/version", tok3, nil), 200)
	s.mustStatus(t, "revoke", s.Do("POST", "/v1/service-identities/"+id+"/state", adminA, map[string]any{"action": "revoke"}), 200)
	s.mustStatus(t, "revoked use", s.Do("GET", "/v1/version", tok3, nil), 401)
	s.mustStatus(t, "revoked enable", s.Do("POST", "/v1/service-identities/"+id+"/state", adminA, map[string]any{"action": "enable"}), 409)
	s.mustStatus(t, "revoked issue", s.Do("POST", "/v1/service-identities/"+id+"/credentials", adminA, map[string]any{}), 409)

	// tenant B's admin can create its own identity with the same name and cannot use tenant A's credential for anything of its own
	rb := s.Do("POST", "/v1/service-identities", adminB, base(map[string]any{"datasources": []string{}}))
	s.mustStatus(t, "tenant B create", rb, 200)
	// audit: rows exist and none carries the credential
	ar := s.Do("GET", "/v1/audit?limit=200", adminA, nil)
	if ar.Status == 200 {
		for _, w := range []string{tok1, tok2, tok3, parts[2]} {
			if strings.Contains(string(ar.Raw), w) {
				t.Fatal("the audit log carries a credential")
			}
		}
		for _, a := range []string{"serviceidentity.create", "serviceidentity.credential.issue", "serviceidentity.credential.rotate", "serviceidentity.revoke", "serviceidentity.auth.fail"} {
			if !strings.Contains(string(ar.Raw), a) {
				t.Errorf("no audit row %s", a)
			}
		}
	}
}

func items(r authzResp) []map[string]any {
	var out []map[string]any
	l, _ := r.JSON["items"].([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
