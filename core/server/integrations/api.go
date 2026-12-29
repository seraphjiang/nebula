package integrations

import (
	"context"
	"net/http"
	"strconv"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
)

// Module is the httpapi module: the admin operations of api/openapi.yaml (area M6 integrations) and the public OAuth callback route.
func (s *Service) Module() httpapi.Module {
	return httpapi.Module{
		Name: "integrations",
		Handlers: map[string]httpapi.Handler{
			"listIntegrations": func(ctx context.Context, r *httpapi.Request) (any, error) {
				p, err := principal(ctx)
				if err != nil {
					return nil, err
				}
				items, err := s.listIntegrations(ctx, p.TenantID)
				return map[string]any{"items": items}, err
			},
			"putIntegration": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return s.putIntegration(ctx, r.Path["name"], r.Body, r.DryRun)
			},
			"deleteIntegration": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return nil, s.revokeIntegration(ctx, r.Path["name"], true)
			},
			"revokeIntegration": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return map[string]any{"revoked": true}, s.revokeIntegration(ctx, r.Path["name"], false)
			},
			"authorizeIntegration": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return s.Authorize(ctx, r.Path["name"])
			},
			"testIntegration": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return s.testIntegration(ctx, r.Path["name"])
			},
			"listWebhooks": func(ctx context.Context, r *httpapi.Request) (any, error) {
				p, err := principal(ctx)
				if err != nil {
					return nil, err
				}
				items, err := s.listWebhooks(ctx, p.TenantID)
				for i := range items {
					items[i].URL = maskURL(items[i].URL)
				}
				return map[string]any{"items": items}, err
			},
			"putWebhook": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return s.putWebhook(ctx, r.Path["name"], r.Body, r.DryRun)
			},
			"deleteWebhook": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return nil, s.deleteWebhook(ctx, r.Path["name"])
			},
			"testWebhook": func(ctx context.Context, r *httpapi.Request) (any, error) {
				return s.testWebhook(ctx, r.Path["name"])
			},
			"listWebhookDeliveries": func(ctx context.Context, r *httpapi.Request) (any, error) {
				p, err := principal(ctx)
				if err != nil {
					return nil, err
				}
				if _, err := s.getWebhook(ctx, p.TenantID, r.Path["name"]); err != nil {
					return nil, webhookNotFound()
				}
				limit := 50
				if n, err := strconv.Atoi(r.Query.Get("limit")); err == nil && n > 0 {
					limit = min(n, 200)
				}
				items, err := s.deliveries(ctx, p.TenantID, r.Path["name"], "", limit)
				if err != nil {
					return nil, apierr.From(err)
				}
				return map[string]any{"items": items}, nil
			},
		},
		Routes: func(mux *http.ServeMux, base string) {
			mux.HandleFunc("GET "+base+"/integrations/oauth/callback", s.hCallback)
		},
	}
}

// hCallback is the public redirect target of the provider. Nothing in the request names a tenant or a destination: the state does, and it is
// single use and short lived. The answer never echoes a parameter, and it redirects to a fixed local address.
func (s *Service) hCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // the code is in this URL
	w.Header().Set("X-Content-Type-Options", "nosniff")
	q := r.URL.Query()
	name, err := s.Callback(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"))
	if err != nil && (name == "" || err.Error() == "invalid state") {
		http.Error(w, "This link is not valid or has expired. Start the authorization again from Nebula.", http.StatusBadRequest)
		return
	}
	status := "connected"
	if err != nil {
		status = "failed"
	}
	http.Redirect(w, r, s.o.BasePath+"/?integration="+name+"&status="+status, http.StatusSeeOther) // name comes from the stored state and matches the name pattern
}
