package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"nebula.dev/nebula/core/server/agent"
	"nebula.dev/nebula/core/server/config"
	"nebula.dev/nebula/core/server/httpapi"
)

// Agent gateway flags (M2b). API keys are never flags: --agent-key-env names the environment variable that holds
// the key, or --agent-key-file points at a file (mode 0600). They are never logged.
func init() {
	config.Default.Register(
		config.Key{Name: "agent.provider", Type: config.String, Flag: "agent-provider", Env: "NEBULA_AGENT_PROVIDER",
			Validate: func(v any) error {
				switch v {
				case "", "anthropic", "openai", "fake":
					return nil
				}
				return errors.New("must be anthropic, openai, fake or empty")
			},
			Description: "Model provider for the agent: anthropic, openai (any OpenAI-compatible endpoint), fake (dev echo); empty disables the agent."},
		config.Key{Name: "agent.model", Type: config.String, Flag: "agent-model", Env: "NEBULA_AGENT_MODEL",
			Description: "Model name for the agent provider."},
		config.Key{Name: "agent.base_url", Type: config.String, Flag: "agent-base-url", Env: "NEBULA_AGENT_BASE_URL",
			Description: "Provider base URL (default: the vendor API; set for local OpenAI-compatible servers)."},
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
		config.Key{Name: "agent.mcp_allow_hosts", Type: config.List, Flag: "agent-mcp-allow-hosts", Env: "NEBULA_AGENT_MCP_ALLOW_HOSTS",
			Description: "Hosts (host or host:port) admins may configure as external MCP servers; empty allows none."},
	)
	RegisterServeModule(ServeModule{Name: "agent", Flags: func(*flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			c := env.Config
			provider, model, baseURL := c.String("agent.provider"), c.String("agent.model"), c.String("agent.base_url")
			keyEnv, keyFile := c.String("agent.key_env"), c.String("agent.key_file")
			cfg := agent.Config{Log: env.Log, MaxSteps: int(c.Int("agent.max_steps")), MaxTokens: int(c.Int("agent.max_tokens")),
				SessionTokenBudget: int(c.Int("agent.session_budget")), MCPAllowHosts: c.List("agent.mcp_allow_hosts"),
				Limits: agentLimits(c)}
			key := os.Getenv(keyEnv)
			if keyFile != "" {
				k, err := readSecretFile(keyFile)
				if err != nil {
					return httpapi.Module{}, nil, errors.New("agent key file: " + err.Error())
				}
				key = strings.TrimSpace(k)
			}
			switch provider {
			case "":
			case "fake":
				cfg.Provider = agent.DevProvider{}
			case "anthropic", "openai":
				if model == "" {
					return httpapi.Module{}, nil, errors.New("--agent-model is required with --agent-provider " + provider)
				}
				if key == "" && provider == "anthropic" {
					return httpapi.Module{}, nil, errors.New("--agent-provider anthropic needs an API key in $" + keyEnv + " or --agent-key-file")
				}
				if provider == "anthropic" {
					cfg.Provider = agent.NewAnthropic(baseURL, model, key)
				} else {
					cfg.Provider = agent.NewOpenAICompat(baseURL, model, key)
				}
			default:
				return httpapi.Module{}, nil, errors.New("--agent-provider must be anthropic, openai or fake")
			}
			svc, err := agent.New(env.DBDir, cfg)
			if err != nil {
				return httpapi.Module{}, nil, err
			}
			if cfg.Provider == nil {
				env.Log.Info("agent: no provider configured (--agent-provider); sessions work, messages answer 503")
			} else {
				env.Log.Info("agent: provider ready", "provider", cfg.Provider.Name())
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
