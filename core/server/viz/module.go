package viz

import (
	"bytes"
	"context"
	"encoding/json"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

type toggle struct {
	Enabled *bool `json:"enabled"`
}

func decodeToggle(r *httpapi.Request) (bool, error) {
	var b toggle
	dec := json.NewDecoder(bytes.NewReader(r.Body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil || b.Enabled == nil {
		return false, apierr.Validation("the request body must be {\"enabled\": true|false}", "")
	}
	return *b.Enabled, nil
}

// Module serves listVisualizations, getVisualization, setVisualizationState and setVisualizationPackState.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "viz", Handlers: map[string]httpapi.Handler{
		"listVisualizations": func(ctx context.Context, r *httpapi.Request) (any, error) {
			l, err := s.List(ctx)
			if err != nil {
				return nil, err
			}
			cat, state, shape := r.Query.Get("category"), r.Query.Get("state"), r.Query.Get("shape")
			if cat == "" && state == "" && shape == "" {
				return l, nil
			}
			items := []TypeInfo{}
			for _, t := range l.Items {
				if (cat != "" && t.Category != cat) || (state != "" && t.State != state) || (shape != "" && !accepts(t, shape)) {
					continue
				}
				items = append(items, t)
			}
			l.Items = items
			return l, nil
		},
		"getVisualization": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Get(ctx, r.Path["id"])
		},
		"setVisualizationState": func(ctx context.Context, r *httpapi.Request) (any, error) {
			en, err := decodeToggle(r)
			if err != nil {
				return nil, err
			}
			return s.SetType(ctx, r.Path["id"], en, r.DryRun)
		},
		"setVisualizationPackState": func(ctx context.Context, r *httpapi.Request) (any, error) {
			en, err := decodeToggle(r)
			if err != nil {
				return nil, err
			}
			return s.SetPack(ctx, r.Path["id"], en, r.DryRun)
		},
	}}
}

// accepts reports whether a type declares the data shape (types that declare none accept any).
func accepts(t TypeInfo, shape string) bool {
	if len(t.Accepts) == 0 {
		return true
	}
	for _, raw := range t.Accepts {
		var a struct {
			Shape string `json:"shape"`
		}
		if json.Unmarshal(raw, &a) == nil && a.Shape == shape {
			return true
		}
	}
	return false
}
