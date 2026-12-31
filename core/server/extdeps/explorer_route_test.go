package extdeps

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// R165-01: the server validates every contribution to explorer.row-actions against the schema the Explorer declares; a route with a dot segment
// (also encoded) or a backslash is refused there, whatever the browser would do. The schema is read from the shipped manifest.
func TestExplorerRowActionRouteSchemaRefusesDotSegments(t *testing.T) {
	raw, err := os.ReadFile("../../../extensions/explorer/nebula.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Provides struct {
			Points []struct {
				ID     string          `json:"id"`
				Schema json.RawMessage `json:"schema"`
			} `json:"points"`
		} `json:"provides"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	var schema json.RawMessage
	for _, p := range m.Provides.Points {
		if p.ID == "explorer.row-actions" {
			schema = p.Schema
		}
	}
	if schema == nil {
		t.Fatal("explorer.row-actions is not declared")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("mem://route.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("mem://route.json")
	if err != nil {
		t.Fatal(err)
	}
	check := func(route string) error {
		b, _ := json.Marshal(map[string]string{"id": "a", "label": "A", "route": route})
		return validateAgainst(sch, b)
	}
	for _, ok := range []string{"/traces?service={service}", "/a/..y", "/a/.b/c", "/a/{x}/...", "/x?next=a..b"} {
		if err := check(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"/..//evil.example", "/a/%2e%2e//e", "/a/%2E/b", "/a/./b", "/a/..", "/..", "/a/..?x", "/a/../b", "/a\\b", "/a/%5cb", "//evil", "/ x"} {
		if err := check(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
