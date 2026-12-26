package datasource_test

import (
	"testing"

	"nebula.dev/nebula/core/server/datasource"
)

// R9-01: stored credentials are bound to the connection target they were given for.

func TestRepointingConfigWithoutFreshSecretsIsRefusedAndTheOldTargetKeepsWorking(t *testing.T) {
	e := newEnv(t, nil)
	id := e.create("admin-a", "main") // type fake, secret password=canary, url http://x
	r := e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://attacker.example"}})
	e.want(r, 422, "credential_required")
	g := e.do("GET", "/v1/datasources/"+id, "user-a", nil)
	if g.JSON["config"].(map[string]any)["url"] != "http://x" {
		t.Fatalf("the refused update changed the config: %s", g.Raw)
	}
	if tr := e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil); tr.JSON["ok"] != true {
		t.Fatalf("test of the unchanged datasource: %s", tr.Raw)
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if e.fake.lastInst.Secrets["password"] != canary || string(e.fake.lastInst.Config) == "" {
		t.Fatal("the original target lost its credential")
	}
	// only fresh credentials move it, and only the fresh ones are used
	e.want(e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://new.example"}, "secrets": map[string]any{"password": "fresh"}}), 200, "")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if e.fake.lastInst.Secrets["password"] != "fresh" {
		t.Fatalf("got %v", e.fake.lastInst.Secrets)
	}
}

func TestRepointedDatasourceWithOptionalCredentialsDropsTheStoredOnesAndSaysSo(t *testing.T) {
	var fakes *langFake
	e := newEnv(t, func(c *datasource.Config) { fakes, _, _ = addLangFakes(c) })
	r := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "logs", "type": "opensearch", "config": map[string]any{"url": "http://good.example"}, "secrets": map[string]any{"password": "stored-secret"}})
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	up := e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"config": map[string]any{"url": "http://attacker.example"}})
	e.want(up, 200, "")
	if up.JSON["credentialsDropped"] != true {
		t.Fatalf("the answer must say the credentials were dropped: %s", up.Raw)
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if len(fakes.inst.Secrets) != 0 {
		t.Fatalf("the connector got stored credentials for the new target: %v", fakes.inst.Secrets)
	}
}

func TestHarmlessSettingsKeepTheStoredCredentials(t *testing.T) {
	var fakes *langFake
	e := newEnv(t, func(c *datasource.Config) { fakes, _, _ = addLangFakes(c) })
	r := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "logs", "type": "opensearch", "config": map[string]any{"url": "http://good.example"}, "secrets": map[string]any{"password": "stored-secret"}})
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	// a timeout is not a place; a rename is not a place
	up := e.do("PATCH", "/v1/datasources/"+id, "admin-a", map[string]any{"name": "logs2", "config": map[string]any{"url": "http://good.example", "timeoutSeconds": 5}})
	e.want(up, 200, "")
	if up.JSON["credentialsDropped"] == true {
		t.Fatal("credentials dropped for a harmless change")
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if fakes.inst.Secrets["password"] != "stored-secret" {
		t.Fatalf("got %v", fakes.inst.Secrets)
	}
	// a dry run answers the same way and stores nothing
	dry := e.do("PATCH", "/v1/datasources/"+id+"?dryRun=true", "admin-a", map[string]any{"config": map[string]any{"url": "http://other.example"}})
	e.want(dry, 200, "")
	if dry.JSON["credentialsDropped"] != true {
		t.Fatalf("a dry run must show the credentials would be dropped: %s", dry.Raw)
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"q": "x"}}), 200, "")
	if fakes.inst.Secrets["password"] != "stored-secret" {
		t.Fatal("a dry run dropped the stored credential")
	}
}
