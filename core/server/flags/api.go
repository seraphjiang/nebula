package flags

import (
	"context"
	"encoding/json"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// Module serves listFlags, upsertFlag, deleteFlag (admin) and evaluateFlags (any authenticated caller), as
// declared in api/openapi.yaml.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{Name: "flags", Handlers: map[string]httpapi.Handler{
		"listFlags": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := s.List(ctx)
			if err != nil {
				return nil, mapErr(err)
			}
			return map[string]any{"items": items}, nil
		},
		"upsertFlag": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var d Def
			if err := json.Unmarshal(r.Body, &d); err != nil {
				return nil, apierr.Validation("the request body does not match the schema", err.Error())
			}
			if d.Key == "" {
				d.Key = r.Path["key"]
			}
			if d.Key != r.Path["key"] {
				return nil, apierr.Validation("the key in the body does not match the key in the path", "Omit key from the body or make them equal.",
					apierr.Detail{Path: "key", Issue: "must equal " + r.Path["key"]})
			}
			info, err := s.Upsert(ctx, d, r.DryRun)
			if err != nil {
				return nil, mapErr(err)
			}
			return info, nil
		},
		"deleteFlag": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if r.DryRun {
				return nil, nil
			}
			ok, err := s.Delete(ctx, r.Path["key"])
			if err != nil {
				return nil, mapErr(err)
			}
			if !ok {
				return nil, apierr.NotFound("this tenant has no stored definition for flag "+r.Path["key"], "GET /v1/flags lists flags and their source; only tenant definitions can be deleted.")
			}
			return nil, nil
		},
		"evaluateFlags": func(ctx context.Context, r *httpapi.Request) (any, error) {
			if _, ok := tenant.PrincipalFrom(ctx); !ok {
				return nil, apierr.Unauthorized("missing or invalid credentials")
			}
			all := s.EvaluateAll(ctx)
			out := make(map[string]map[string]any, len(all))
			for k, v := range all {
				out[k] = map[string]any{"enabled": v.Enabled, "variant": v.Variant, "reason": v.Reason}
			}
			return map[string]any{"flags": out}, nil
		},
	}}
}

func mapErr(err error) error {
	var inv *InvalidError
	switch {
	case errors.As(err, &inv):
		d := make([]apierr.Detail, len(inv.Problems))
		for i, p := range inv.Problems {
			d[i] = apierr.Detail{Issue: p}
		}
		return apierr.Validation("the flag definition is invalid", "Fix the listed problems.", d...)
	case errors.Is(err, ErrTooMany):
		return apierr.Conflict("too_many_flags", err.Error(), "Delete flag definitions you no longer need.")
	case errors.Is(err, tenant.ErrNoTenant):
		return apierr.Unauthorized("missing or invalid credentials")
	}
	return apierr.Internal()
}
