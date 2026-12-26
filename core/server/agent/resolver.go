package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"nebula.dev/nebula/core/server/apierr"
)

// ProviderSpec is what one tenant's effective configuration says about its model provider. It never holds a key:
// KeySecret is the name of a vault secret (a secretRef), resolved at call time.
type ProviderSpec struct {
	Provider  string // anthropic, openai, bedrock (stub), fake
	Model     string
	BaseURL   string // empty: the vendor default
	KeySecret string // vault secret name holding {"apiKey": "..."}; empty: use the platform key
}

// SecretStore is the part of the vault the resolver needs. *vault.Vault implements it. Calls carry the tenant.
type SecretStore interface {
	Get(ctx context.Context, name string) (map[string]string, error)
	Put(ctx context.Context, name string, values map[string]string) error
	Delete(ctx context.Context, name string) error
}

// DefaultKeySecret is the vault secret name used for a tenant's provider key unless agent.key_secret says otherwise.
const DefaultKeySecret = "agent/provider-key"

// ValidKeySecret reports whether name may be used as a provider key secretRef. Names are confined to the agent/
// namespace so this setting cannot be used to read datasource credentials out of the vault.
func ValidKeySecret(name string) error {
	if !strings.HasPrefix(name, "agent/") || len(name) > 128 {
		return errors.New("must start with agent/ and be at most 128 characters")
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '/' || r == '.') {
			return errors.New("may contain only a-z, 0-9, - _ . /")
		}
	}
	return nil
}

// parseBaseURL checks the shape of a base URL; an empty one yields nil, nil.
func parseBaseURL(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("base URL must be an http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("base URL must not contain credentials, a query or a fragment")
	}
	return u, nil
}

// ValidBaseURLShape is the configuration validator for base URL settings (the allowlist is checked at use).
func ValidBaseURLShape(raw string) error { _, err := parseBaseURL(raw); return err }

// Vendor default hosts that are always allowed as a base URL.
var vendorHosts = map[string]string{"anthropic": "api.anthropic.com", "openai": "api.openai.com"}

// CheckBaseURL validates a provider base URL. An empty URL means the vendor default. Otherwise the host (or
// host:port) must be on the operator allowlist or be the vendor's own host; an entry without a port allows the default port of the URL's scheme only, one with a port exactly that port;
// http is accepted only for loopback hosts the operator listed. Credentials, query strings and fragments in the URL are refused. The network
// destination is checked again at dial time by the netguard policy (SSRF).
func CheckBaseURL(provider, raw string, allow []string) error {
	u, err := parseBaseURL(raw)
	if err != nil || u == nil {
		return err
	}
	host := strings.ToLower(u.Host)
	if h := vendorHosts[provider]; h != "" && host == h && u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return errors.New("base URL must use https unless it points at the loopback interface (a key would cross the network in clear text)")
	}
	if hostAllowed(u, allow) {
		return nil
	}
	return errors.New("base URL host " + u.Hostname() + " is not on the operator allowlist (agent.base_url_allow_hosts), or its port is not the listed one")
}

// hostAllowed reports whether the URL's host and port are on an operator allowlist. An entry with a port matches exactly that port;
// an entry without one matches the default port of the URL's scheme only (R22-01, R27-05).
func hostAllowed(u *url.URL, allow []string) bool {
	defPort := map[string]string{"https": "443", "http": "80"}[u.Scheme]
	port := u.Port()
	if port == "" {
		port = defPort
	}
	name := strings.ToLower(u.Hostname())
	for _, a := range allow {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if ah, ap, err := net.SplitHostPort(a); err == nil {
			if ah == name && ap == port {
				return true
			}
		} else if strings.Trim(a, "[]") == name && port == defPort {
			return true
		}
	}
	return false
}

// Resolver builds the Provider for the calling tenant from its effective configuration, caching adapters until
// the spec or the key changes. Keys come from the vault (a secretRef) or, as a platform fallback, the operator's
// key file or environment variable; they never come from configuration values.
type Resolver struct {
	Spec        func(ctx context.Context) ProviderSpec
	Secrets     func() SecretStore           // may return nil (no vault): only the platform key is available
	PlatformKey func(sp ProviderSpec) string // the operator's key; it must only be handed out for the operator's own provider and URL
	AllowHosts  func(ctx context.Context) []string
	HTTP        func() *http.Client // SSRF-guarded client; nil: the adapter default
	Retry       RetryPolicy
	Timeout     time.Duration // per model call (default 5m)

	mu    sync.Mutex
	cache map[string]Provider
}

func (r *Resolver) fail(code, msg, hint string) error {
	return apierr.New(http.StatusServiceUnavailable, code, msg, hint)
}

// Resolve returns the provider for the tenant in ctx.
func (r *Resolver) Resolve(ctx context.Context) (Provider, error) {
	sp := r.Spec(ctx)
	switch sp.Provider {
	case "":
		return nil, r.fail("agent_not_configured", "no model provider is configured for the agent",
			"An operator or tenant admin must set agent.provider (anthropic, openai) and agent.model.")
	case "fake":
		return DevProvider{}, nil
	case "bedrock":
		return nil, r.fail("provider_unsupported", "the bedrock provider is not built into this binary",
			"Use an OpenAI-compatible gateway in front of Bedrock, or see docs/AGENT-EXPERIENCE.md (Bedrock).")
	case "anthropic", "openai":
	default:
		return nil, r.fail("provider_unsupported", "unknown agent provider", "Use anthropic, openai (any OpenAI-compatible server) or fake.")
	}
	if sp.Model == "" {
		return nil, r.fail("agent_not_configured", "agent.model is not set", "Set agent.model for the provider.")
	}
	var allow []string
	if r.AllowHosts != nil {
		allow = r.AllowHosts(ctx)
	}
	if err := CheckBaseURL(sp.Provider, sp.BaseURL, allow); err != nil {
		return nil, apierr.New(http.StatusUnprocessableEntity, "provider_url_not_allowed", err.Error(), "An operator must add the host to agent.base_url_allow_hosts.")
	}
	key, err := r.key(ctx, sp)
	if err != nil {
		return nil, err
	}
	if key == "" && sp.Provider == "anthropic" {
		return nil, r.fail("agent_key_missing", "no API key is configured for the agent provider",
			"An admin can store one with putAgentProviderKey (PUT /v1/agent/provider/key); it is kept in the vault.")
	}
	sum := sha256.Sum256([]byte(sp.Provider + "\x00" + sp.Model + "\x00" + sp.BaseURL + "\x00" + key))
	ck := hex.EncodeToString(sum[:])
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.cache[ck]; ok {
		return p, nil
	}
	var p Provider
	if sp.Provider == "anthropic" {
		a := NewAnthropic(sp.BaseURL, sp.Model, key)
		r.adopt(&a.HTTP)
		p = a
	} else {
		o := NewOpenAICompat(sp.BaseURL, sp.Model, key)
		r.adopt(&o.HTTP)
		p = o
	}
	p = WithRetry(p, r.Retry)
	if r.cache == nil || len(r.cache) > 64 {
		r.cache = map[string]Provider{}
	}
	r.cache[ck] = p
	return p, nil
}

func (r *Resolver) adopt(c **http.Client) {
	if r.HTTP != nil {
		if hc := r.HTTP(); hc != nil {
			cp := *hc
			if r.Timeout > 0 {
				cp.Timeout = r.Timeout
			}
			*c = &cp
			return
		}
	}
	if r.Timeout > 0 {
		(*c).Timeout = r.Timeout
	}
}

func (r *Resolver) key(ctx context.Context, sp ProviderSpec) (string, error) {
	if sp.KeySecret != "" {
		if err := ValidKeySecret(sp.KeySecret); err != nil {
			return "", apierr.New(http.StatusUnprocessableEntity, "provider_key_ref_invalid", "agent.key_secret "+err.Error(), "")
		}
		if st := r.secrets(); st != nil {
			v, err := st.Get(ctx, sp.KeySecret)
			if err == nil && v["apiKey"] != "" {
				return v["apiKey"], nil
			}
		}
	}
	if r.PlatformKey != nil {
		return r.PlatformKey(sp), nil
	}
	return "", nil
}

func (r *Resolver) secrets() SecretStore {
	if r.Secrets == nil {
		return nil
	}
	return r.Secrets()
}
