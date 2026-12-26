package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"strings"

	"nebula.dev/nebula/core/server/agent"
	"nebula.dev/nebula/core/server/httpapi"
)

// Agent gateway flags (M2b). API keys are never flags: --agent-key-env names the environment variable that holds
// the key, or --agent-key-file points at a file (mode 0600). They are never logged.
func init() {
	RegisterServeModule(ServeModule{Name: "agent", Flags: func(fs *flag.FlagSet) func(ServeEnv) (httpapi.Module, io.Closer, error) {
		provider := fs.String("agent-provider", envOr("NEBULA_AGENT_PROVIDER", ""), "model provider for the agent: anthropic, openai (any OpenAI-compatible endpoint), fake (dev echo); empty disables the agent")
		model := fs.String("agent-model", envOr("NEBULA_AGENT_MODEL", ""), "model name for the agent provider")
		baseURL := fs.String("agent-base-url", envOr("NEBULA_AGENT_BASE_URL", ""), "provider base URL (default: the vendor API; set for local OpenAI-compatible servers)")
		keyEnv := fs.String("agent-key-env", "NEBULA_AGENT_API_KEY", "environment variable holding the provider API key")
		keyFile := fs.String("agent-key-file", envOr("NEBULA_AGENT_KEY_FILE", ""), "file holding the provider API key (mode 0600); overrides --agent-key-env")
		maxSteps := fs.Int("agent-max-steps", 8, "max model calls per message")
		maxTokens := fs.Int("agent-max-tokens", 2048, "max output tokens per model call")
		budget := fs.Int("agent-session-budget", 200000, "token budget per session")
		allow := fs.String("agent-mcp-allow-hosts", envOr("NEBULA_AGENT_MCP_ALLOW_HOSTS", ""), "comma-separated hosts (host or host:port) admins may configure as external MCP servers; empty allows none")
		return func(env ServeEnv) (httpapi.Module, io.Closer, error) {
			cfg := agent.Config{Log: env.Log, MaxSteps: *maxSteps, MaxTokens: *maxTokens, SessionTokenBudget: *budget}
			for _, h := range strings.Split(*allow, ",") {
				if h = strings.TrimSpace(h); h != "" {
					cfg.MCPAllowHosts = append(cfg.MCPAllowHosts, h)
				}
			}
			key := os.Getenv(*keyEnv)
			if *keyFile != "" {
				k, err := readSecretFile(*keyFile)
				if err != nil {
					return httpapi.Module{}, nil, errors.New("agent key file: " + err.Error())
				}
				key = strings.TrimSpace(k)
			}
			switch *provider {
			case "":
			case "fake":
				cfg.Provider = agent.DevProvider{}
			case "anthropic", "openai":
				if *model == "" {
					return httpapi.Module{}, nil, errors.New("--agent-model is required with --agent-provider " + *provider)
				}
				if key == "" && *provider == "anthropic" {
					return httpapi.Module{}, nil, errors.New("--agent-provider anthropic needs an API key in $" + *keyEnv + " or --agent-key-file")
				}
				if *provider == "anthropic" {
					cfg.Provider = agent.NewAnthropic(*baseURL, *model, key)
				} else {
					cfg.Provider = agent.NewOpenAICompat(*baseURL, *model, key)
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
