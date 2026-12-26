package connector

import (
	"context"
	"encoding/json"
	"testing"
)

type fake struct{ t string }

func (f fake) Type() string                                              { return f.t }
func (f fake) Title() string                                             { return f.t }
func (f fake) ConfigSchema() json.RawMessage                             { return json.RawMessage(`{}`) }
func (f fake) SecretsSchema() json.RawMessage                            { return json.RawMessage(`{}`) }
func (f fake) QuerySchema() json.RawMessage                              { return json.RawMessage(`{}`) }
func (f fake) Test(context.Context, Instance) error                      { return nil }
func (f fake) Query(context.Context, Instance, Request) ([]Frame, error) { return nil, nil }

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	r.Register(fake{"b"})
	r.Register(fake{"a"})
	if got := r.Types(); len(got) != 2 || got[0] != "a" {
		t.Fatalf("types: %v", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate registration must panic")
		}
	}()
	r.Register(fake{"a"})
}
