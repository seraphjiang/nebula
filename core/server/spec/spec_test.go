package spec

import (
	"strings"
	"testing"

	"nebula.dev/nebula/api"
)

func load(t *testing.T) *Spec {
	t.Helper()
	s, err := Parse(api.Spec)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseRealSpec(t *testing.T) {
	s := load(t)
	if len(s.Ops) < 20 {
		t.Fatalf("expected the full API, got %d operations", len(s.Ops))
	}
	cases := []struct {
		id     string
		scope  string
		status int
		public bool
		mcp    bool
	}{
		{"getHealth", "read", 200, true, false},
		{"listExtensions", "read", 200, false, true},
		{"installExtension", "admin", 201, false, true},
		{"uninstallExtension", "admin", 204, false, true},
		{"setMyExtensionEnabled", "read", 200, false, false},
		{"queryDatasource", "query", 200, false, true},
	}
	for _, c := range cases {
		o := s.ByID[c.id]
		if o == nil {
			t.Fatalf("missing %s", c.id)
		}
		if o.Scope != c.scope || o.Success != c.status || o.Public != c.public || (o.MCP != nil) != c.mcp {
			t.Errorf("%s: scope=%s status=%d public=%v mcp=%v", c.id, o.Scope, o.Success, o.Public, o.MCP != nil)
		}
	}
	if !s.ByID["sendAgentMessage"].SSE {
		t.Error("sendAgentMessage should be an event stream")
	}
}

func TestEveryOperationScopeIsKnown(t *testing.T) {
	ok := map[string]bool{"read": true, "write": true, "admin": true, "query": true, "agent": true, "run": true, "notify:send": true}
	for _, o := range load(t).Ops {
		if !ok[o.Scope] {
			t.Errorf("%s has unknown scope %q", o.ID, o.Scope)
		}
	}
}

func TestInputSchemaFlattensBodyAndHidesHeaders(t *testing.T) {
	o := load(t).ByID["installExtension"]
	sch, err := o.InputSchema()
	if err != nil {
		t.Fatal(err)
	}
	props := sch["properties"].(map[string]any)
	for _, want := range []string{"id", "version", "allowUnsigned", "grantPermissions", "dryRun"} {
		if _, ok := props[want]; !ok {
			t.Errorf("missing property %s", want)
		}
	}
	if _, ok := props["Idempotency-Key"]; ok {
		t.Error("header parameter leaked into tool schema")
	}
	req := sch["required"].([]string)
	if len(req) != 1 || req[0] != "id" {
		t.Errorf("required = %v", req)
	}
}

func TestInputSchemaPathParams(t *testing.T) {
	o := load(t).ByID["getExtension"]
	sch, _ := o.InputSchema()
	if r := sch["required"].([]string); len(r) != 1 || r[0] != "id" {
		t.Errorf("required = %v", r)
	}
}

func TestSplitArgs(t *testing.T) {
	o := load(t).ByID["updateExtensionPolicy"]
	path, query, body := o.SplitArgs(map[string]any{"id": "a.b", "dryRun": true, "policy": "opt-in"})
	if path["id"] != "a.b" || query["dryRun"][0] != "true" || body["policy"] != "opt-in" || len(body) != 1 {
		t.Errorf("path=%v query=%v body=%v", path, query, body)
	}
}

func TestRefsAreInlined(t *testing.T) {
	for _, o := range load(t).Ops {
		if o.Body != nil && hasRef(o.Body) {
			t.Errorf("%s: body still contains $ref", o.ID)
		}
	}
}

func hasRef(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if _, ok := x["$ref"]; ok {
			return true
		}
		for _, vv := range x {
			if hasRef(vv) {
				return true
			}
		}
	case []any:
		for _, vv := range x {
			if hasRef(vv) {
				return true
			}
		}
	}
	return false
}

func TestRejectsDuplicateAndCycles(t *testing.T) {
	dup := `openapi: 3.1.0
paths:
  /a: { get: { operationId: x, responses: { "200": { description: ok } } } }
  /b: { get: { operationId: x, responses: { "200": { description: ok } } } }
`
	if _, err := Parse([]byte(dup)); err == nil {
		t.Error("duplicate operationId accepted")
	}
	cyc := `openapi: 3.1.0
paths:
  /a:
    post:
      operationId: x
      requestBody: { content: { application/json: { schema: { $ref: "#/components/schemas/A" } } } }
      responses: { "200": { description: ok } }
components:
  schemas:
    A: { type: object, properties: { a: { $ref: "#/components/schemas/A" } } }
`
	if _, err := Parse([]byte(cyc)); err == nil {
		t.Error("cyclic $ref accepted")
	}
}

// S-032: the real spec must have an explicit scope and an authorization rule on every operation.
func TestRealSpecHasAnAuthorizationRuleOnEveryOperation(t *testing.T) {
	if probs := load(t).CheckAuthz(); len(probs) > 0 {
		t.Fatalf("authorization rules missing or inconsistent:\n%s", strings.Join(probs, "\n"))
	}
}

// The check itself must fail for each way an operation can go unreviewed.
func TestCheckAuthzFailsWhenARuleIsMissingOrWrong(t *testing.T) {
	mk := func(op string) *Spec {
		s, err := Parse([]byte("openapi: 3.1.0\npaths:\n  /v1/x:\n" + op))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	cases := map[string]struct{ op, want string }{
		"no rule":            {"    get:\n      operationId: a\n      x-nebula-scope: read\n", "no x-nebula-authz rule"},
		"default scope":      {"    get:\n      operationId: a\n      x-nebula-authz: { check: scope }\n", "no explicit x-nebula-scope"},
		"unknown check":      {"    get:\n      operationId: a\n      x-nebula-scope: read\n      x-nebula-authz: { check: whatever }\n", "unknown x-nebula-authz check"},
		"admin check, read":  {"    get:\n      operationId: a\n      x-nebula-scope: read\n      x-nebula-authz: { check: admin }\n", "check admin needs scope admin"},
		"public but secured": {"    get:\n      operationId: a\n      x-nebula-scope: read\n      x-nebula-authz: { check: public }\n", "public operation and check must agree"},
		"write behind read":  {"    post:\n      operationId: a\n      x-nebula-scope: read\n      x-nebula-authz: { check: scope }\n", "scope read must be declared read only"},
	}
	for name, c := range cases {
		probs := mk(c.op).CheckAuthz()
		if len(probs) != 1 || !strings.Contains(probs[0], c.want) {
			t.Errorf("%s: got %v, want one problem containing %q", name, probs, c.want)
		}
	}
	ok := mk("    get:\n      operationId: a\n      x-nebula-scope: read\n      x-nebula-authz: { check: scope }\n")
	if probs := ok.CheckAuthz(); len(probs) != 0 {
		t.Errorf("a complete rule must pass: %v", probs)
	}
}
