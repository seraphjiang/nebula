package datasource_test

import (
	"testing"
	"time"

	"nebula.dev/nebula/core/server/connector"
	"nebula.dev/nebula/core/server/connector/static"
	"nebula.dev/nebula/core/server/datasource"
)

// The built-in static connector end to end through the HTTP API: this is what demos and Playwright tests use.
func TestStaticConnectorThroughTheAPI(t *testing.T) {
	reg := connector.NewRegistry()
	reg.Register(static.New())
	e := newEnv(t, func(c *datasource.Config) { c.Registry = reg; c.HardCap = 50; c.Timeout = time.Second })
	r := e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "demo", "type": "static", "secrets": map[string]any{"token": "tok-123"},
		"config": map[string]any{"requireToken": true}})
	e.want(r, 201, "")
	id := r.JSON["id"].(string)
	e.want(e.do("POST", "/v1/datasources/"+id+"/test", "user-a", nil), 200, "")
	r = e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"mode": "generate", "rows": 100000}})
	e.want(r, 200, "")
	fr := r.JSON["frames"].([]any)[0].(map[string]any)
	if n := len(fr["values"].([]any)[0].([]any)); n != 50 || fr["meta"].(map[string]any)["truncated"] != true {
		t.Fatalf("rows=%d %v", n, fr["meta"])
	}
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"mode": "bogus"}}), 422, "validation_failed")
	e.want(e.do("POST", "/v1/datasources/"+id+"/query", "user-a", map[string]any{"query": map[string]any{"sleepMs": 5000}}), 504, "query_timeout")
	e.want(e.do("POST", "/v1/datasources", "admin-a", map[string]any{"name": "x", "type": "static", "secrets": map[string]any{"token": ""}}), 422, "validation_failed")
}
