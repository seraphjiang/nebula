package auth

import (
	"context"
	"testing"
)

// R87-01: revoking another person's token is the same "take away what you cannot give" as R86-02: an administrator who is not the owner
// must hold the token's scopes and data sources.
func TestRestrictedAdminCannotRevokeTokensHeDoesNotHold(t *testing.T) {
	e := newEnv(t, opts{})
	admin := e.adminSession()
	if err := e.s.PutRole(context.Background(), "acme", Role{Name: "delegate", Scopes: []string{"admin", "read", "query"}, Datasources: []string{"prometheus"}}); err != nil {
		t.Fatal(err)
	}
	e.mkUser(admin, "frank", "delegate")
	frank, r := e.login("frank", "a-long-password-frank")
	if r.Status != 200 {
		t.Fatalf("login: %d", r.Status)
	}
	mint := func(body map[string]any) string {
		t.Helper()
		r := e.do("POST", "/v1/tokens", body, admin.opts()...)
		if r.Status/100 != 2 {
			t.Fatalf("mint: %d %s", r.Status, r.Raw)
		}
		return r.JSON["id"].(string)
	}
	wide := mint(map[string]any{"scopes": []string{"admin"}, "datasources": []string{"*"}})            // full administrator's token
	loki := mint(map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"loki"}}) // another data source
	prom := mint(map[string]any{"scopes": []string{"read", "query"}, "datasources": []string{"prometheus"}})
	for name, id := range map[string]string{"an administrator's token": wide, "a token for another data source": loki} {
		if r := e.do("DELETE", "/v1/tokens/"+id, nil, frank.opts()...); r.Status != 403 || r.code() != "escalation_refused" {
			t.Errorf("revoke %s: %d %s", name, r.Status, r.Raw)
		}
	}
	if r := e.do("DELETE", "/v1/tokens/"+prom, nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("revoke a token within the hold: %d %s", r.Status, r.Raw)
	}
	// the list says which ones he cannot revoke, so the screen can say why
	if r := e.do("GET", "/v1/tokens?all=true", nil, frank.opts()...); r.Status != 200 {
		t.Errorf("list: %d %s", r.Status, r.Raw)
	} else {
		for _, it := range r.JSON["items"].([]any) {
			m := it.(map[string]any)
			if want := m["id"] != wide && m["id"] != loki; m["canRevoke"] != want {
				t.Errorf("canRevoke of %v = %v, want %v", m["id"], m["canRevoke"], want)
			}
		}
	}
	// the owner and an unrestricted administrator are unchanged
	if r := e.do("DELETE", "/v1/tokens/"+loki, nil, admin.opts()...); r.Status/100 != 2 {
		t.Errorf("administrator revokes: %d %s", r.Status, r.Raw)
	}
	own := e.do("POST", "/v1/tokens", map[string]any{"scopes": []string{"read"}, "datasources": []string{"prometheus"}}, frank.opts()...)
	if own.Status/100 != 2 {
		t.Fatalf("own mint: %d %s", own.Status, own.Raw)
	}
	if r := e.do("DELETE", "/v1/tokens/"+own.JSON["id"].(string), nil, frank.opts()...); r.Status/100 != 2 {
		t.Errorf("owner revokes: %d %s", r.Status, r.Raw)
	}
	if r := e.do("DELETE", "/v1/tokens/"+wide, nil, admin.opts()...); r.Status/100 != 2 {
		t.Errorf("administrator revokes the wide token: %d %s", r.Status, r.Raw)
	}
}
