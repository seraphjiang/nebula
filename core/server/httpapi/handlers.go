package httpapi

import (
	"context"
	"encoding/json"
	"strconv"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/extensions"
)

func decode[T any](body json.RawMessage) (T, error) {
	var v T
	if len(body) == 0 {
		return v, nil
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return v, apierr.Validation("the request body does not match the schema", err.Error())
	}
	return v, nil
}

func pageArgs(r *Request) (string, int) {
	n, _ := strconv.Atoi(r.Query.Get("limit"))
	return r.Query.Get("cursor"), n
}

func (s *Server) buildHandlers() map[string]Handler {
	return map[string]Handler{
		"getHealth": func(ctx context.Context, r *Request) (any, error) {
			out := map[string]string{"status": "ok"}
			if s.cfg.Degraded != nil && s.cfg.Degraded() {
				out["status"] = "degraded"
			}
			if s.cfg.HealthNotes != nil {
				for k, v := range s.cfg.HealthNotes() {
					out[k] = v
				}
			}
			if s.cfg.HealthVersion {
				out["version"] = s.cfg.Version
			}
			return out, nil
		},
		"getVersion": func(ctx context.Context, r *Request) (any, error) {
			out := map[string]string{"version": s.cfg.Version}
			if info, ok := s.spec.Raw["info"].(map[string]any); ok {
				if v, ok := info["version"].(string); ok && v != "" {
					out["apiVersion"] = v
				}
			}
			return out, nil
		},
		"getBoot": func(ctx context.Context, r *Request) (any, error) { return s.ext.Boot(ctx) },
		"listExtensions": func(ctx context.Context, r *Request) (any, error) {
			c, n := pageArgs(r)
			return s.ext.List(ctx, c, n)
		},
		"getExtension": func(ctx context.Context, r *Request) (any, error) { return s.ext.Get(ctx, r.Path["id"]) },
		"installExtension": func(ctx context.Context, r *Request) (any, error) {
			req, err := decode[extensions.InstallRequest](r.Body)
			if err != nil {
				return nil, err
			}
			return s.ext.Install(ctx, req, r.DryRun)
		},
		"updateExtensionPolicy": func(ctx context.Context, r *Request) (any, error) {
			patch, err := decode[extensions.PolicyPatch](r.Body)
			if err != nil {
				return nil, err
			}
			return s.ext.Patch(ctx, r.Path["id"], patch, r.DryRun)
		},
		"uninstallExtension": func(ctx context.Context, r *Request) (any, error) {
			return nil, s.ext.UninstallCascade(ctx, r.Path["id"], r.Query.Get("cascade") == "true", r.Query.Get("confirm"))
		},
		"setMyExtensionEnabled": func(ctx context.Context, r *Request) (any, error) {
			b, err := decode[struct {
				Enabled bool   `json:"enabled"`
				Cascade bool   `json:"cascade"`
				Confirm string `json:"confirm"`
			}](r.Body)
			if err != nil {
				return nil, err
			}
			return s.ext.SetMineCascade(ctx, r.Path["id"], b.Enabled, b.Cascade, b.Confirm)
		},
		"searchStore": func(ctx context.Context, r *Request) (any, error) {
			c, n := pageArgs(r)
			return s.ext.Search(ctx, r.Query.Get("q"), r.Query.Get("category"), c, n)
		},
	}
}
