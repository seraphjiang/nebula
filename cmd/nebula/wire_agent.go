package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"nebula.dev/nebula/core/server/audit"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"nebula.dev/nebula/core/server/agent"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/connector/netguard"
	"nebula.dev/nebula/core/server/datasource"
	"nebula.dev/nebula/core/server/httpapi"
)

// Agent gateway flags (M2b). API keys are never flags: --agent-key-env names the environment variable that holds
// the key, or --agent-key-file points at a file (mode 0600). They are never logged.
func init() {
	config.Default.Register(
		config.Key{Name: "agent.provider", Type: config.String, Flag: "agent-provider", Env: "NEBULA_AGENT_PROVIDER",
			Validate: func(v any) error {
				switch v {
				case "", "anthropic", "openai", "fake", "bedrock":
					return nil
				}
				return errors.New("must be anthropic, openai, fake, bedrock or empty")
			},
			Tenant:      true,
			Description: "Model provider for the agent: anthropic (Messages API), openai (any OpenAI-compatible endpoint, including vLLM and Ollama), fake (dev echo); bedrock is reserved and answers 503 provider_unsupported in this build; empty disables the agent. A tenant admin may select its own provider."},
		config.Key{Name: "agent.model", Type: config.String, Flag: "agent-model", Env: "NEBULA_AGENT_MODEL", Tenant: true,
			Description: "Model name for the agent provider. A tenant admin may set its own."},
		config.Key{Name: "agent.base_url", Type: config.String, Flag: "agent-base-url", Env: "NEBULA_AGENT_BASE_URL", Tenant: true,
			Validate:    func(v any) error { return agent.ValidBaseURLShape(v.(string)) },
			Description: "Provider base URL (default: the vendor API; set for local OpenAI-compatible servers). Its host must be the vendor's or listed in agent.base_url_allow_hosts; the destination is also checked by the connector network policy (SSRF)."},
		config.Key{Name: "agent.base_url_allow_hosts", Type: config.List, Flag: "agent-base-url-allow-hosts", Env: "NEBULA_AGENT_BASE_URL_ALLOW_HOSTS",
			Description: "Hosts a provider base URL may point at (an entry without a port allows the default port only, host:port exactly that port; https required except for loopback), besides the vendors' own API hosts. Operator only; tenants cannot extend it. The platform agent.base_url host is always accepted. Loopback and private addresses additionally need connectors.allowed_address_ranges."},
		config.Key{Name: "agent.key_secret", Type: config.String, Tenant: true,
			Validate: func(v any) error {
				if s := v.(string); s != "" {
					return agent.ValidKeySecret(s)
				}
				return nil
			},
			Description: "Name of the vault secret (secretRef, must start with agent/) that holds the provider API key; default agent/provider-key. Store the key with PUT /v1/agent/provider/key. The key is never a setting."},
		config.Key{Name: "agent.call_timeout", Type: config.Duration, Default: 5 * time.Minute, Min: ptr(int64(1)), Max: ptr(int64(3600)),
			Description: "Time limit for one model call, including streaming. Applies at restart."},
		config.Key{Name: "agent.retries", Type: config.Int, Default: 2, Min: ptr(int64(0)), Max: ptr(int64(10)),
			Description: "Retries of a failed model call (429, 5xx, transport) before any output was streamed, with exponential backoff and jitter that honours Retry-After. Applies at restart."},
		config.Key{Name: "agent.guard.calls_per_minute", Type: config.Int, Default: 120, Hot: true, Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Model calls one tenant may make per minute (cost guard). Over the limit the run ends with 429 rate_limited. A tenant may lower it, never raise it."},
		config.Key{Name: "agent.guard.token_calls_per_minute", Type: config.Int, Default: 60, Hot: true, Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(1000000)),
			Description: "Model calls one bearer token may make per minute (cost guard). A tenant may lower it, never raise it."},
		config.Key{Name: "agent.guard.cost_per_minute", Type: config.Int, Default: 2000, Hot: true, Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(100000000)),
			Description: "Estimated model cost one tenant may spend per minute, in units of 1000 tokens (input estimate plus the output cap of each call). A tenant may lower it, never raise it."},
		config.Key{Name: "agent.guard.max_concurrent", Type: config.Int, Default: 8, Hot: true, Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(10000)),
			Description: "Model calls one tenant may have in flight at once. A tenant may lower it, never raise it."},
		config.Key{Name: "agent.session_retention", Type: config.Duration, Default: 30 * 24 * time.Hour, Min: ptr(int64(0)), Max: ptr(int64(10 * 365 * 24 * 3600)), Hot: true,
			Description: "How long a conversation with the assistant (its messages, which hold prompts and tool results such as query rows, and its approvals) is kept after its last activity. Older conversations are deleted by an hourly sweep; the audit rows stay (they hold no message text). 0 keeps conversations until the owner or an administrator deletes them (DELETE /v1/agent/sessions/{id}) or the person is removed. Operator only."},
		config.Key{Name: "agent.key_env", Type: config.String, Flag: "agent-key-env", Default: "NEBULA_AGENT_API_KEY",
			Description: "Name of the environment variable that holds the provider API key. The key itself is never a setting."},
		config.Key{Name: "agent.key_file", Type: config.String, Flag: "agent-key-file", Env: "NEBULA_AGENT_KEY_FILE",
			Description: "File holding the provider API key (mode 0600); overrides agent.key_env."},
		config.Key{Name: "agent.max_steps", Type: config.Int, Flag: "agent-max-steps", Default: 8, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(100)),
			Description: "Max model calls per message. A tenant may lower it for itself, never raise it."},
		config.Key{Name: "agent.max_tokens", Type: config.Int, Flag: "agent-max-tokens", Default: 2048, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(200000)),
			Description: "Max output tokens per model call. A tenant may lower it for itself, never raise it."},
		config.Key{Name: "agent.session_budget", Type: config.Int, Flag: "agent-session-budget", Default: 200000, Hot: true,
			Tenant: true, TenantBound: "max", Min: ptr(int64(1)), Max: ptr(int64(100000000)),
			Description: "Token budget per session. A tenant may lower it for itself, never raise it."},
		config.Key{Name: "agent.send_page_context", Type: config.Bool, Default: false, Hot: true,
			Description: "Whether the view context (page state the browser sends with a session or message) may be put in the model prompt. Off by default: the model sees only the user's message, tool results and history. Operator only. Every prompt is redacted for credentials and every model call leaves an audit row with the payload hash and size (never the text)."},
		config.Key{Name: "agent.mcp_proxy_rate_per_minute", Type: config.Int, Flag: "agent-mcp-proxy-rate", Default: 30, Min: ptr(int64(1)), Max: ptr(int64(100000)),
			Description: "List and call requests one person may send to the MCP proxy per minute (M6.2, R110-04); over the limit the answer is 429 mcp_busy with an audit row. Applies at restart."},
		config.Key{Name: "agent.mcp_allow_hosts", Type: config.List, Flag: "agent-mcp-allow-hosts", Env: "NEBULA_AGENT_MCP_ALLOW_HOSTS",
			Description: "Hosts admins may configure as external MCP servers; a bare host allows the default port of the scheme only (443 for https), host:port allows exactly that port; empty allows none."},
	)
	RegisterServeModule(ServeModule{Name: "agent", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			c := env.Config
			cfg := agent.Config{Log: env.Log, ResumeGrace: 20 * time.Second, MaxSteps: int(c.Int("agent.max_steps")), MaxTokens: int(c.Int("agent.max_tokens")),
				SessionTokenBudget: int(c.Int("agent.session_budget")), MCPAllowHosts: c.List("agent.mcp_allow_hosts"), MCPProxyRatePerMinute: int(c.Int("agent.mcp_proxy_rate_per_minute")),
				Limits: agentLimits(c), SendPageContext: func(ctx context.Context) bool { return c.For(ctx).Bool("agent.send_page_context") }}
			keyEnv, keyFile := c.String("agent.key_env"), c.String("agent.key_file")
			platformKey := os.Getenv(keyEnv)
			if keyFile != "" {
				k, err := readSecretFile(keyFile)
				if err != nil {
					return httpapi.Module{}, nil, errors.New("agent key file: " + err.Error())
				}
				platformKey = strings.TrimSpace(k)
			}
			if p := c.String("agent.provider"); p == "anthropic" || p == "openai" {
				if c.String("agent.model") == "" {
					return httpapi.Module{}, nil, errors.New("--agent-model is required with --agent-provider " + p)
				}
				if p == "anthropic" && platformKey == "" {
					env.Log.Info("agent: no platform API key; tenants must store one with PUT /v1/agent/provider/key")
				}
			}
			spec := func(ctx context.Context) agent.ProviderSpec {
				v := c.For(ctx)
				return agent.ProviderSpec{Provider: v.String("agent.provider"), Model: v.String("agent.model"),
					BaseURL: v.String("agent.base_url"), KeySecret: v.String("agent.key_secret")}
			}
			vaultOf := func() agent.SecretStore {
				if env.Services != nil && env.Services.Secrets != nil {
					return env.Services.Secrets
				}
				return nil
			}
			cfg.Resolver = &agent.Resolver{
				Spec: spec, Secrets: vaultOf,
				// The operator's key is only handed to the operator's own provider and URL, never to a tenant
				// override that points elsewhere.
				PlatformKey: func(sp agent.ProviderSpec) string {
					if sp.Provider == c.String("agent.provider") && sp.BaseURL == c.String("agent.base_url") {
						return platformKey
					}
					return ""
				},
				AllowHosts: func(context.Context) []string {
					allow := c.List("agent.base_url_allow_hosts")
					if u, err := url.Parse(c.String("agent.base_url")); err == nil && u.Host != "" {
						allow = append(slices.Clone(allow), u.Host)
					}
					return allow
				},
				HTTP: func() *http.Client {
					return netguard.NewClient(netguard.Options{Timeout: c.Duration("agent.call_timeout")})
				},
				Retry:   agent.RetryPolicy{Max: int(c.Int("agent.retries"))},
				Timeout: c.Duration("agent.call_timeout"),
			}
			cfg.KeyStore, cfg.ProviderSpec = vaultOf, spec
			guard := datasource.NewGuard(func(ctx context.Context) datasource.GuardLimits {
				v := c.For(ctx)
				return datasource.GuardLimits{TenantPerMinute: int(v.Int("agent.guard.calls_per_minute")), TokenPerMinute: int(v.Int("agent.guard.token_calls_per_minute")),
					TenantCostPerMinute: int(v.Int("agent.guard.cost_per_minute")), MaxConcurrent: int(v.Int("agent.guard.max_concurrent"))}
			})
			cfg.Admit = func(ctx context.Context, tenantID, tokenID string, tokens int) (func(), error) {
				return guard.Admit(ctx, tenantID, tokenID, (tokens+999)/1000)
			}
			cfg.AuditMirror = agentAuditMirror(func() *audit.Log {
				if env.Services == nil {
					return nil
				}
				return env.Services.Audit
			})
			svc, err := agent.New(env.DBDir, cfg)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if env.Services != nil {
				env.Services.Agent = svc // its erasure hook is registered by wire_zerasure.go: the identity module is built after this one
			}
			if c.String("agent.provider") == "" {
				env.Log.Info("agent: no provider configured (agent.provider); tenants may select one, otherwise messages answer 503")
			} else {
				env.Log.Info("agent: provider configured", "provider", c.String("agent.provider"))
			}
			return svc.Module(), svc, nil
		}
	}})
}

// agentLimits reads the guardrails per message: hot reload and the caller's tenant overrides apply at once.
func agentLimits(c *config.Config) func(context.Context) agent.Limits {
	return func(ctx context.Context) agent.Limits {
		v := c.For(ctx)
		return agent.Limits{MaxSteps: int(v.Int("agent.max_steps")), MaxTokens: int(v.Int("agent.max_tokens")),
			SessionTokenBudget: int(v.Int("agent.session_budget"))}
	}
}
