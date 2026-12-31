package config

import (
	"context"
	"encoding/json"
	"errors"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// Module serves GET /v1/config (listConfig) and PATCH /v1/config (patchConfig). Both need the admin scope,
// declared in api/openapi.yaml. Secrets are redacted in every response.
func (c *Config) Module() httpapi.Module {
	return httpapi.Module{Name: "config", Handlers: map[string]httpapi.Handler{
		"listConfig": func(ctx context.Context, r *httpapi.Request) (any, error) {
			items, err := c.Describe(ctx)
			if err != nil {
				return nil, apierr.Internal()
			}
			return map[string]any{"items": items, "notes": c.notes(), "security": c.SecurityStatus(ctx)}, nil
		},
		"patchConfig": func(ctx context.Context, r *httpapi.Request) (any, error) {
			var p Patch
			if err := json.Unmarshal(r.Body, &p); err != nil {
				return nil, apierr.Validation("the request body does not match the schema", err.Error())
			}
			res, err := c.PatchTenant(ctx, p, r.DryRun)
			if err != nil {
				return nil, toAPIError(err)
			}
			return map[string]any{"dryRun": r.DryRun, "changes": res}, nil
		},
	}}
}

func toAPIError(err error) error {
	var ve *ValidationError
	if errors.As(err, &ve) {
		var d []apierr.Detail
		for _, i := range ve.Issues {
			d = append(d, apierr.Detail{Path: i.Key, Issue: i.Message})
		}
		return apierr.Validation("the configuration change is invalid", "Fix the listed keys; GET /v1/config shows which keys tenants may override.", d...)
	}
	if errors.Is(err, ErrLoosensSecurity) {
		return apierr.Forbidden("security_setting_locked", err.Error(), "Security settings only tighten. Leave the value as it is; there is no in-product way to loosen it.")
	}
	if errors.Is(err, tenant.ErrNoTenant) {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	return apierr.Internal()
}

// Note is a server wide fact shown to administrators in GET /v1/config (never on the unauthenticated /healthz).
type Note struct {
	Code string `json:"code"`
	Text string `json:"text"`
}

// SetNotes sets the provider of the notes; it is called on every GET /v1/config.
func (c *Config) SetNotes(f func() []Note) {
	c.smu.Lock()
	c.noteFn = f
	c.smu.Unlock()
}

func (c *Config) notes() []Note {
	c.smu.Lock()
	f := c.noteFn
	c.smu.Unlock()
	out := []Note{}
	if f != nil {
		out = append(out, f()...)
	}
	return out
}
