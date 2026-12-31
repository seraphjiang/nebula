package datasource_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/datasource"
)

// p73a: a connector may refuse a configuration the schema allows (it depends on the operator's settings and the workspace), and may name the
// server owned identity a datasource uses. The refusal is a 422 on create and on update, and the audit rows carry the name.

type lentFake struct{ fake }

func (l *lentFake) Type() string { return "lent" }
func (l *lentFake) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["url"],"additionalProperties":false,"properties":{"url":{"type":"string","minLength":1},"label":{"type":"string"}}}`)
}
func (l *lentFake) CheckConfig(_ context.Context, cfg json.RawMessage) error {
	if strings.Contains(string(cfg), "evil") {
		return errors.New("this host may not receive the server's identity")
	}
	return nil
}
func (l *lentFake) CheckSecrets(_ context.Context, cfg json.RawMessage, sec map[string]string) error {
	if strings.Contains(string(cfg), "mixed") && sec["password"] != "" {
		return errors.New("remove the stored keys")
	}
	return nil
}
func (l *lentFake) LentIdentity(cfg json.RawMessage) string {
	var c struct{ Label string }
	_ = json.Unmarshal(cfg, &c)
	return c.Label
}

func TestAConnectorGuardRefusesCreateAndUpdateAndAuditsTheLentIdentity(t *testing.T) {
	e := newEnv(t, func(c *datasource.Config) { c.Registry.Register(&lentFake{fake: fake{rows: 1}}) })
	body := func(url string) map[string]any {
		return map[string]any{"name": "g", "type": "lent", "config": map[string]any{"url": url, "label": "role-a"}, "secrets": map[string]any{"password": canary}}
	}
	r := e.do("POST", "/v1/datasources", "admin-a", body("http://evil.example"))
	e.want(r, 422, "")
	if !strings.Contains(string(r.Raw), "may not receive the server's identity") {
		t.Fatalf("%s", r.Raw)
	}
	if r := e.do("POST", "/v1/datasources?dryRun=true", "admin-a", body("http://evil.example")); r.Status != 422 {
		t.Fatalf("dry run: %d %s", r.Status, r.Raw)
	}
	r = e.do("POST", "/v1/datasources", "admin-a", body("http://fine.example"))
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://evil.example", "label": "role-a"}}), 422, "")
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://fine2.example", "label": "role-a"}, "secrets": map[string]any{"password": canary}}), 200, "")
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "admin-a", nil), 200, "")
	seen := map[string]string{}
	for _, ev := range e.aud.snapshot() {
		if ev.Type == "lent" {
			seen[ev.Action] = ev.Identity
		}
	}
	for _, a := range []string{"create", "update", "test"} {
		if seen[a] != "role-a" {
			t.Errorf("the %s audit event does not name the lent identity: %v", a, seen)
		}
	}
	// a type that lends nothing carries no name
	e.create("admin-a", "plain")
	for _, ev := range e.aud.snapshot() {
		if ev.Type == "fake" && ev.Identity != "" {
			t.Errorf("a plain datasource names an identity: %+v", ev)
		}
	}
	var _ connector.ConfigGuard = (*lentFake)(nil)
}

// p75a: a rule that needs the secrets too (the server's identity together with stored keys) is a 422 on create and on update, the update seeing
// the secrets already stored.
func TestASecretsGuardRefusesTheMixOnCreateAndOnUpdate(t *testing.T) {
	e := newEnv(t, func(c *datasource.Config) { c.Registry.Register(&lentFake{fake: fake{rows: 1}}) })
	cfg := func(u string) map[string]any { return map[string]any{"url": u, "label": "r"} }
	r := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "m", "type": "lent", "config": cfg("http://mixed.example"), "secrets": map[string]any{"password": canary}})
	e.want(r, 422, "")
	if !strings.Contains(string(r.Raw), "remove the stored keys") || strings.Contains(string(r.Raw), canary) {
		t.Fatalf("%s", r.Raw)
	}
	r = e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "m2", "type": "lent", "config": cfg("http://fine.example"), "secrets": map[string]any{"password": canary}})
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": cfg("http://mixed.example")}), 422, "")
}
