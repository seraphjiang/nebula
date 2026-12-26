package connector

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type plain struct{}

func (plain) Type() string                                              { return "plain" }
func (plain) Title() string                                             { return "Plain" }
func (plain) ConfigSchema() json.RawMessage                             { return nil }
func (plain) SecretsSchema() json.RawMessage                            { return json.RawMessage(`{"type":"object"}`) }
func (plain) QuerySchema() json.RawMessage                              { return nil }
func (plain) Test(context.Context, Instance) error                      { return nil }
func (plain) Query(context.Context, Instance, Request) ([]Frame, error) { return nil, nil }

type typed struct{ plain }

func (typed) Capabilities() []string   { return []string{"metrics", "query"} }
func (typed) QueryLanguages() []string { return []string{"promql"} }

func TestDescribeDefaultsAndTypedConnectors(t *testing.T) {
	d := Describe(plain{})
	if d.ID != "plain" || d.Label != "Plain" || d.Source != SourceBuiltin || !d.TestConnection {
		t.Fatalf("%+v", d)
	}
	if string(d.ConfigSchema) != "{}" || len(d.QueryLanguages) != 0 || strings.Join(d.Capabilities, ",") != "query,test" {
		t.Fatalf("%+v", d)
	}
	b, _ := json.Marshal(d)
	if !strings.Contains(string(b), `"queryLanguages":[]`) {
		t.Fatalf("a missing language list must serialize as []: %s", b)
	}
	d = Describe(typed{})
	if strings.Join(d.Capabilities, ",") != "query,test,metrics" || strings.Join(d.QueryLanguages, ",") != "promql" {
		t.Fatalf("%+v", d)
	}
}

type be struct{ err error }

func (b be) Test(context.Context, Instance) error { return b.err }
func (b be) Query(context.Context, Instance, Request) ([]Frame, error) {
	return []Frame{{Name: "ok"}}, b.err
}

func TestFromDescriptorValidatesAndRoutes(t *testing.T) {
	good := Descriptor{ID: "acme-db", Label: "Acme", Source: "acme.ext", ConfigSchema: json.RawMessage(`{"type":"object"}`), Capabilities: []string{"query", "logs"}, QueryLanguages: []string{"sql"}, TestConnection: true}
	c, err := FromDescriptor(good, be{})
	if err != nil {
		t.Fatal(err)
	}
	d := Describe(c)
	if d.Source != "acme.ext" || d.ID != "acme-db" || strings.Join(d.QueryLanguages, ",") != "sql" {
		t.Fatalf("%+v", d)
	}
	if _, err := c.Query(context.Background(), Instance{}, Request{}); err != nil {
		t.Fatal(err)
	}
	c2, _ := FromDescriptor(good, nil)
	if err := c2.Test(context.Background(), Instance{}); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("%v", err)
	}
	for name, bad := range map[string]Descriptor{
		"id with caps":   {ID: "Acme", Label: "x", Source: "e"},
		"id with space":  {ID: "a b", Label: "x", Source: "e"},
		"id with slash":  {ID: "a/b", Label: "x", Source: "e"},
		"no label":       {ID: "a", Source: "e"},
		"builtin source": {ID: "a", Label: "x", Source: SourceBuiltin},
		"no source":      {ID: "a", Label: "x"},
		"schema array":   {ID: "a", Label: "x", Source: "e", ConfigSchema: json.RawMessage(`[1]`)},
	} {
		if _, err := FromDescriptor(bad, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestRegistryReplaceNeverOverwritesOtherSources(t *testing.T) {
	r := NewRegistry()
	r.Register(plain{})
	mk := func(id, src string) Connector {
		c, err := FromDescriptor(Descriptor{ID: id, Label: "x", Source: src}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if err := r.Replace(mk("plain", "ext.a")); err == nil {
		t.Fatal("an extension replaced a built-in type")
	}
	if err := r.Replace(mk("new-db", "ext.a")); err != nil {
		t.Fatal(err)
	}
	if err := r.Replace(mk("new-db", "ext.a")); err != nil {
		t.Fatalf("same source may reload: %v", err)
	}
	if err := r.Replace(mk("new-db", "ext.b")); err == nil {
		t.Fatal("another extension took over a type")
	}
	r.UnregisterSource("ext.a")
	if _, ok := r.Get("new-db"); ok {
		t.Fatal("type survived UnregisterSource")
	}
	r.UnregisterSource(SourceBuiltin)
	if _, ok := r.Get("plain"); !ok {
		t.Fatal("built-in types are never unregistered")
	}
	ds := r.Descriptors()
	if len(ds) != 1 || ds[0].ID != "plain" {
		t.Fatalf("%+v", ds)
	}
}
