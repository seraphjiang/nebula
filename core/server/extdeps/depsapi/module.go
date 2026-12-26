// Package depsapi serves the extension dependency and extension point operations. It is separate from package
// extdeps because httpapi imports the extensions service, which imports extdeps.
package depsapi

import (
	"bytes"
	"context"
	"encoding/json"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/extdeps"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module serves planExtensionChange, getExtensionDependencies and listExtensionPoints.
func Module(s *extdeps.Service) httpapi.Module {
	return httpapi.Module{Name: "extdeps", Handlers: map[string]httpapi.Handler{
		"planExtensionChange": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var req extdeps.PlanRequest
			dec := json.NewDecoder(bytes.NewReader(r.Body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&req); err != nil {
				return nil, apierr.Validation("the request body does not match the schema: "+err.Error(), "")
			}
			p, err := s.Plan(ctx, req, s.Candidate)
			if err != nil {
				return nil, err
			}
			return p, s.Record(ctx, "extension.plan", req.Action+" "+req.ID, nil, map[string]any{"ok": p.OK, "problems": len(p.Problems)})
		},
		"getExtensionDependencies": func(ctx context.Context, r *httpapi.Request) (any, error) {
			return s.Describe(ctx, r.Path["id"], s.Candidate)
		},
		"listExtensionPoints": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.Points(ctx, r.Query.Get("point"))
			return map[string]any{"items": items}, err
		},
	}}
}
