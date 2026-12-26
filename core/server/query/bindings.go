package query

import (
	"encoding/json"
	"fmt"
)

// builtinBindings route the shared languages to the built-in connectors. Their native query schemas are the
// ones in core/server/connector/<type>/.
var builtinBindings = []Binding{
	{Type: "opensearch", Language: "ppl", Build: func(p Prepared) (json.RawMessage, error) {
		return osQuery("ppl", p)
	}},
	{Type: "opensearch", Language: "sql", Build: func(p Prepared) (json.RawMessage, error) {
		return osQuery("sql", p)
	}},
	{Type: "prometheus", Language: "promql", Build: func(p Prepared) (json.RawMessage, error) {
		q := map[string]any{"type": p.Mode, "expr": p.Text}
		if p.Mode == "range" && p.Req.Step != "" {
			q["step"] = p.Req.Step
		}
		return json.Marshal(q)
	}},
	{Type: "clickhouse", Language: "sql", Build: func(p Prepared) (json.RawMessage, error) {
		q := map[string]any{"sql": p.Text}
		if len(p.Req.Params) > 0 {
			for k, v := range p.Req.Params {
				switch v.(type) {
				case string, float64, bool, int, int64:
				default:
					return nil, fmt.Errorf("params.%s must be a string, number or boolean", k)
				}
			}
			q["params"] = p.Req.Params
		}
		return json.Marshal(q)
	}},
}

func osQuery(kind string, p Prepared) (json.RawMessage, error) {
	q := map[string]any{"type": kind, "query": p.Text}
	// The connector's own default is 100 rows; a query layer user expects the service default instead.
	q["limit"] = 1000
	if p.Req.MaxRows > 0 {
		q["limit"] = p.Req.MaxRows
	}
	return json.Marshal(q)
}
