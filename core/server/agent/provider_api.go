package agent

import (
	"context"
	"net/http"
	"net/url"

	"nebula.dev/nebula/core/server/apierr"
	"nebula.dev/nebula/core/server/httpapi"
	"nebula.dev/nebula/core/server/tenant"
)

// provider returns the model provider for the caller's tenant: the per-tenant resolver when configured, else the
// fixed Provider (tests, dev), else 503.
func (s *Service) provider(ctx context.Context) (Provider, error) {
	if s.cfg.Resolver != nil {
		return s.cfg.Resolver.Resolve(ctx)
	}
	if s.cfg.Provider == nil {
		return nil, apierr.New(http.StatusServiceUnavailable, "agent_not_configured", "no model provider is configured for the agent",
			"An operator must start Nebula with --agent-provider (anthropic, openai or fake).")
	}
	return s.cfg.Provider, nil
}

func (s *Service) keySecretName(ctx context.Context) string {
	if s.cfg.ProviderSpec != nil {
		if n := s.cfg.ProviderSpec(ctx).KeySecret; n != "" {
			return n
		}
	}
	return DefaultKeySecret
}

// getProvider reports the effective provider settings and whether a key is stored. It never returns the key.
func (s *Service) getProvider(ctx context.Context, r *httpapi.Request) (any, error) {
	var sp ProviderSpec
	if s.cfg.ProviderSpec != nil {
		sp = s.cfg.ProviderSpec(ctx)
	}
	out := map[string]any{"provider": sp.Provider, "model": sp.Model, "baseUrl": sp.BaseURL, "keySecret": s.keySecretName(ctx), "keyStored": false}
	if s.cfg.KeyStore != nil {
		if st := s.cfg.KeyStore(); st != nil {
			if v, err := st.Get(ctx, s.keySecretName(ctx)); err == nil && v["apiKey"] != "" {
				out["keyStored"] = true
			}
		}
	}
	_, perr := s.provider(ctx)
	out["ready"] = perr == nil
	if perr != nil {
		if e, ok := perr.(*apierr.Error); ok {
			out["problem"] = e.Code
		}
	}
	return out, nil
}

func (s *Service) keyStore() (SecretStore, error) {
	if s.cfg.KeyStore != nil {
		if st := s.cfg.KeyStore(); st != nil {
			return st, nil
		}
	}
	return nil, apierr.New(http.StatusNotImplemented, "vault_unavailable", "the credential vault is not available", "Start Nebula with the datasource module (vault) enabled.")
}

// putProviderKey stores the tenant's provider API key in the vault. The key is write only: no response or audit
// row ever contains it.
func (s *Service) putProviderKey(ctx context.Context, r *httpapi.Request) (any, error) {
	body, err := decodeBody[struct {
		APIKey string `json:"apiKey"`
	}](r.Body)
	if err != nil {
		return nil, err
	}
	if len(body.APIKey) < 8 || len(body.APIKey) > 4096 {
		return nil, apierr.Validation("apiKey must be 8 to 4096 characters", "")
	}
	name := s.keySecretName(ctx)
	if err := ValidKeySecret(name); err != nil {
		return nil, apierr.Validation("agent.key_secret "+err.Error(), "")
	}
	st, err := s.keyStore()
	if err != nil {
		return nil, err
	}
	if r.DryRun {
		return map[string]any{"keySecret": name, "keyStored": true}, nil
	}
	// R146-02: the row first. No row, no stored key; a failed store afterwards leaves a row that says what was attempted, never a key without a row.
	if err := s.auditKey(ctx, "provider_key_set", name); err != nil {
		return nil, err
	}
	if err := st.Put(ctx, name, map[string]string{"apiKey": body.APIKey}); err != nil {
		return nil, err
	}
	return map[string]any{"keySecret": name, "keyStored": true}, nil
}

func (s *Service) deleteProviderKey(ctx context.Context, r *httpapi.Request) (any, error) {
	st, err := s.keyStore()
	if err != nil {
		return nil, err
	}
	name := s.keySecretName(ctx)
	if err := s.auditKey(ctx, "provider_key_deleted", name); err != nil {
		return nil, err
	}
	if err := st.Delete(ctx, name); err != nil {
		return nil, err
	}
	return nil, nil
}

func (s *Service) auditKey(ctx context.Context, kind, name string) error {
	p, ok := tenant.PrincipalFrom(ctx)
	if !ok {
		return apierr.Unauthorized("missing or invalid credentials")
	}
	return s.auditStrict(ctx, p.TenantID, p.UserID, "", kind, map[string]any{"keySecret": name})
}

// providerHost names the destination host of the tenant's model calls for the audit row (never a key or a path).
func (s *Service) providerHost(ctx context.Context) string {
	if s.cfg.ProviderSpec == nil {
		return ""
	}
	sp := s.cfg.ProviderSpec(ctx)
	if sp.BaseURL != "" {
		if u, err := url.Parse(sp.BaseURL); err == nil {
			return u.Host
		}
		return ""
	}
	return vendorHosts[sp.Provider]
}
