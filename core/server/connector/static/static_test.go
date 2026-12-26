package static

import (
	"context"
	"encoding/json"
	"testing"

	"nebula.dev/nebula/core/server/connector"
)

func TestRegisteredInDefault(t *testing.T) {
	if c, ok := connector.Default.Get(Type); !ok || c.Type() != "static" {
		t.Fatal("static connector is not registered by import")
	}
}

func TestSchemasAreValidJSON(t *testing.T) {
	c := New()
	for _, s := range []json.RawMessage{c.ConfigSchema(), c.SecretsSchema(), c.QuerySchema()} {
		var v map[string]any
		if err := json.Unmarshal(s, &v); err != nil {
			t.Fatal(err)
		}
	}
}

func TestModes(t *testing.T) {
	c := New()
	ctx := context.Background()
	fr, err := c.Query(ctx, connector.Instance{}, connector.Request{Query: json.RawMessage(`{"mode":"echo","text":"hi"}`)})
	if err != nil || fr[0].Values[0][0] != "hi" {
		t.Fatalf("echo: %v %v", fr, err)
	}
	fr, err = c.Query(ctx, connector.Instance{}, connector.Request{Query: json.RawMessage(`{"mode":"generate","rows":20}`)})
	if err != nil || len(fr[0].Values[0]) != 20 || len(fr[0].Values[1]) != 20 {
		t.Fatalf("generate: %v", err)
	}
	fr, _ = c.Query(ctx, connector.Instance{}, connector.Request{Query: json.RawMessage(`{"mode":"generate","rows":1000000}`), MaxRows: 5})
	if len(fr[0].Values[0]) != 6 {
		t.Fatalf("generate must stop at cap+1, got %d", len(fr[0].Values[0]))
	}
	fixed := connector.Instance{Config: json.RawMessage(`{"frames":[{"name":"f","fields":[{"name":"a","type":"number"}],"values":[[1,2]]}]}`)}
	fr, err = c.Query(ctx, fixed, connector.Request{Query: json.RawMessage(`{"mode":"frames"}`)})
	if err != nil || fr[0].Name != "f" {
		t.Fatalf("frames: %v %v", fr, err)
	}
}

func TestTokenRequirementAndFailTest(t *testing.T) {
	c := New()
	ctx := context.Background()
	need := connector.Instance{Config: json.RawMessage(`{"requireToken":true}`)}
	if c.Test(ctx, need) == nil {
		t.Fatal("missing token accepted")
	}
	need.Secrets = map[string]string{"token": "x"}
	if err := c.Test(ctx, need); err != nil {
		t.Fatal(err)
	}
	if c.Test(ctx, connector.Instance{Config: json.RawMessage(`{"failTest":true}`)}) == nil {
		t.Fatal("failTest ignored")
	}
}
