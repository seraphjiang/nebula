// Package static is a built-in connector with no external system behind it. It is for demos, docs and UI or
// end-to-end tests: it can echo a query back, return fixed frames from its config, or generate N rows of
// deterministic time-series data (useful to exercise row caps and charts).
//
// Importing the package registers type "static" in connector.Default.
package static

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"nebula.dev/nebula/core/server/connector"
)

const Type = "static"

func init() { connector.Register(New()) }

type Connector struct{}

func New() *Connector { return &Connector{} }

func (*Connector) Type() string  { return Type }
func (*Connector) Title() string { return "Static demo data" }

func (*Connector) ConfigSchema() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "frames": {"type": "array", "description": "Fixed frames returned by mode \"frames\".", "items": {"type": "object", "required": ["fields", "values"]}},
    "requireToken": {"type": "boolean", "description": "Make test and queries fail unless the secret token is set."},
    "failTest": {"type": "boolean", "description": "Make the connectivity test fail (for demos)."}
  }
}`)
}

func (*Connector) SecretsSchema() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {"token": {"type": "string", "minLength": 1, "description": "Demo credential. Stored in the vault and never returned."}}
}`)
}

func (*Connector) QuerySchema() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "mode": {"enum": ["echo", "frames", "generate"], "default": "echo"},
    "text": {"type": "string", "description": "Echoed back in mode echo."},
    "rows": {"type": "integer", "minimum": 0, "maximum": 1000000, "description": "Row count for mode generate."},
    "sleepMs": {"type": "integer", "minimum": 0, "maximum": 60000, "description": "Delay before answering (to demo timeouts)."}
  }
}`)
}

func (*Connector) Examples() []map[string]any {
	return []map[string]any{
		{"name": "echo", "query": map[string]any{"mode": "echo", "text": "hello"}},
		{"name": "100 rows of series", "query": map[string]any{"mode": "generate", "rows": 100}},
	}
}

type config struct {
	Frames       []connector.Frame `json:"frames"`
	RequireToken bool              `json:"requireToken"`
	FailTest     bool              `json:"failTest"`
}

func (c config) check(in connector.Instance) error {
	if c.RequireToken && in.Secrets["token"] == "" {
		return errors.New("static: the token secret is required")
	}
	return nil
}

func parse(in connector.Instance) (config, error) {
	var c config
	if len(in.Config) > 0 {
		if err := json.Unmarshal(in.Config, &c); err != nil {
			return c, err
		}
	}
	return c, nil
}

func (*Connector) Test(ctx context.Context, in connector.Instance) error {
	c, err := parse(in)
	if err != nil {
		return err
	}
	if c.FailTest {
		return errors.New("static: failTest is set")
	}
	return c.check(in)
}

type query struct {
	Mode    string `json:"mode"`
	Text    string `json:"text"`
	Rows    int    `json:"rows"`
	SleepMs int    `json:"sleepMs"`
}

func (*Connector) Query(ctx context.Context, in connector.Instance, req connector.Request) ([]connector.Frame, error) {
	c, err := parse(in)
	if err != nil {
		return nil, err
	}
	if err := c.check(in); err != nil {
		return nil, err
	}
	var q query
	if len(req.Query) > 0 {
		if err := json.Unmarshal(req.Query, &q); err != nil {
			return nil, err
		}
	}
	if q.SleepMs > 0 {
		select {
		case <-time.After(time.Duration(q.SleepMs) * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	switch q.Mode {
	case "", "echo":
		return []connector.Frame{{Name: "echo",
			Fields: []connector.Field{{Name: "text", Type: connector.TypeString}},
			Values: [][]any{{q.Text}}, Meta: connector.Meta{ExecutedQuery: string(req.Query)}}}, nil
	case "frames":
		return c.Frames, nil
	default: // generate
		// Hard cap: even a connector must not build more than it was allowed to return (plus one, so the caller sees truncation).
		n := q.Rows
		if req.MaxRows > 0 && n > req.MaxRows+1 {
			n = req.MaxRows + 1
		}
		base := req.From
		if base.IsZero() {
			base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		ts, vs := make([]any, n), make([]any, n)
		for i := 0; i < n; i++ {
			ts[i] = base.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339)
			vs[i] = float64((i*7)%50) + 10
		}
		return []connector.Frame{{Name: "series",
			Fields: []connector.Field{{Name: "time", Type: connector.TypeTime}, {Name: "value", Type: connector.TypeNumber, Labels: map[string]string{"series": "demo"}}},
			Values: [][]any{ts, vs}, Meta: connector.Meta{ExecutedQuery: fmt.Sprintf("generate rows=%d", q.Rows)}}}, nil
	}
}
