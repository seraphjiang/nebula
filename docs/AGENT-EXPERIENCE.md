# Agent experience

The right-hand sidebar is the agent sidebar. The core experience ships in the shell; features plug in through versioned extension points in `@nebula/sdk` (`AGENT_API_VERSION = 1`).

## Core (shell/agent)

| Part | What it does |
|---|---|
| Sidebar | Opens, closes, resizes (320 px up to 70% of the window), maximizes next to the navigation and restores. Width and maximized state persist per user. Commands: `agent.panel.open`, `agent.panel.close`, `agent.panel.maximize`, `agent.panel.restore` (the older `agent.open` and `agent.close` stay as aliases), `layout.pane.toggle|resize|reset` with `pane: "agent"`. Separator: drag, arrow keys (Shift = 4x), Home, End, Enter (maximize), double-click (reset). |
| Conversation | Streaming, tool-call cards, approval cards with diffs, reconnect and resume, stop, retry (shown with an error), new chat, usage line after each run. History lives in the server session. |
| Context chips | The route, the selected datasource and each context provider (extension and id) that is sent with the next message. The person sees what the agent is told. Page state for scripts is separate: `window.nebula.page.describe()`. |
| Slash commands | `/new`, `/max`, `/help` plus extension commands. Core names win; two extensions with the same name are reached as `/<extensionId>.<name>`. Slash commands never reach the model; an unknown `/word` is sent to it as an ordinary message. |
| Palette | Lists extension views ("Agent view: ...") and extension slash commands. |

## Extension points

Every registration needs (1) the permission `agent:contribute` in `permissions`, and (2) a matching entry in `contributes.agent.<kind>` of the manifest. Anything else throws and is recorded as `denied` in `registry.audit` (and on the bus topic `core.agent.audit`). Audit entries hold kind, name, event (`registered`, `denied`, `ran`, `failed`) and an error text, never inputs or outputs. Check `ctx.agent.apiVersion` first; older hosts lack these methods.

| Call | Manifest key | Behaviour |
|---|---|---|
| `registerTool({name, description, inputSchema, readOnly?, handler})` | `tools` | Appears to the model as the frontend action `<extensionId>.<name>`. Input is validated against `inputSchema`; `readOnly: true` runs on its own, anything else waits for the person's click every time. Same allowlist as all frontend actions. |
| `registerContextProvider({id, description, provide})` | `contextProviders` | Called synchronously at send time. Output is keyed `<extensionId>:<id>`, cut at 1000 characters, a throwing provider is replaced by a marker. Treated as untrusted data by the gateway. |

Context snapshots (`publishContext(key, snapshot)`) and provider output are page data: they are sent to the model only after the person turns on "Send page data" for the conversation. An extension whose snapshot is only ids, counts or flags declares it in the manifest (`contributes.agent.contexts: [{ "key": "counts", "sensitive": false }]`, or `"sensitive": false` on the `contextProviders` entry) and passes `{ sensitive: false }` at runtime; a runtime claim without the declaration is ignored. Secret-like fields are masked either way.
| `registerRenderer({id, description, propsSchema, mount})` | `renderers` | The model emits the component `ext:<extensionId>.<id>`; props are validated, then `mount` runs in its own shadow root (chart, trace, frame views). |
| `registerSlashCommand({name, description, run})` | `slashCommands` | `run(args, {ask})` may return a string shown to the person, or call `ask(prompt)` to send a prompt. |
| `registerSidePanelView({id, title, mount})` | `views` | A view in the sidebar below the conversation, own shadow root; opened from the palette or `core.open_panel`. |

## Isolation

- Registrations are namespaced by extension id; one extension cannot replace another's tool, provider or view.
- Nothing on `ctx` reads the registry: an extension cannot see another extension's context output. Only the shell calls `provide()`.
- Views and renderers mount in their own shadow roots; the sidebar itself lives in a separate shadow root that extension DOM cannot reach.
- Destructive tools follow the automation rules: confirmation by a person, no secrets in inputs shown (inputs are not audited), requests carry `X-Nebula-Source`.

## Reference use

`extensions/agent-sample` registers one of each point (a read-only `word_count` tool, a `sample_state` provider, a `counter` renderer, `/count`, a notes view). Explorer, Metrics and Trace extensions add their query tools and chart/trace renderers the same way once they exist (M8); until then they use the earlier `registerAction` and `registerComponent`, which still work.

## Tests

- `tests/unit/agent-extension.test.mjs`: gating (with mutation proof), audit, a scripted model that finds the tool in the context and completes the task through the rendered block, renderer validation, approval of non-read-only tools, isolation, slash commands.
- `tests/ui/layout.spec.mjs`: sidebar resize, maximize, restore, persistence, commands, chips and slash commands in the real page.

## Model providers (M2b.4)

Code: `core/server/agent` (`anthropic.go`, `openai.go`, `resolver.go`, `retry.go`, `provider_api.go`); wiring and keys in `cmd/nebula/wire_agent.go` (see `docs/CONFIG.md`, `agent.*`).

- **Adapters.** `anthropic` speaks the Messages API (`POST /v1/messages`, SSE: `message_start`, `content_block_*`, `message_delta`, `message_stop`, `error`; tool use as `tool_use` / `tool_result` blocks, parallel results grouped in one user message). `openai` speaks `POST {base}/chat/completions` with `stream_options.include_usage`, so it covers OpenAI and local servers (vLLM, Ollama, llama.cpp, LiteLLM) without a key. Tests replay recorded wire formats (`adapters_test.go`), an end-to-end run uses the scripted provider, and `live_test.go` calls real endpoints only when `NEBULA_LIVE_ANTHROPIC_KEY`/`_MODEL` or `NEBULA_LIVE_OPENAI_BASE_URL`/`_MODEL` are set (skipped otherwise, never required).
- **Bedrock** is a stub: the binary does not link the AWS SDK (see `docs/CREDENTIALS.md`, KMS). `agent.provider: bedrock` answers `503 provider_unsupported`. Put an OpenAI-compatible gateway (for example LiteLLM) in front of Bedrock and use `openai`, or register a build specific adapter that implements `agent.Provider`.
- **Per tenant selection.** `agent.provider`, `agent.model`, `agent.base_url` and `agent.key_secret` are tenant overridable; the `Resolver` reads the caller's effective values on every message, so a tenant admin picks its own provider with `PATCH /v1/config` (patchConfig) and the platform values are the default. Adapters are cached by spec and key.
- **Base URL.** The host must be the vendor's own (`api.anthropic.com`, `api.openai.com`, https only), the operator's platform `agent.base_url`, or listed in `agent.base_url_allow_hosts` (operator only). An entry without a port allows only the default port of the URL's scheme (443 for https); write `host:port` to allow another port. Plain http is accepted only for loopback hosts (`localhost`, `127.0.0.0/8`, `::1`); every other host must use https, so a key never crosses the network in clear text (put a TLS proxy in front of a cluster-internal server). Credentials, query strings and redirects are refused, and every connection goes through the connector netguard (SSRF) client, so a local server on loopback or a private address additionally needs `connectors.allowed_address_ranges`.
- **Keys.** Never in configuration values, flags, logs, audit rows or errors. Resolution: the vault secret named by `agent.key_secret` (default `agent/provider-key`, must start with `agent/` so it cannot read datasource credentials), stored with `PUT /v1/agent/provider/key` (admin, write only; `DELETE` removes it; `GET /v1/agent/provider` reports `keyStored`). Fallback: the operator's `agent.key_env` / `agent.key_file`, handed out only when the tenant's provider and base URL equal the platform's. Provider errors are redacted of the key before they reach the SSE `error` event.
- **Streaming and tools.** Text deltas stream as SSE `message` events; the assembled tool calls go through the same approval and execution path as before (frontend actions and MCP tools).
- **Reliability.** `agent.call_timeout` bounds a call; `agent.retries` retries 429/5xx/transport failures with exponential backoff, jitter and `Retry-After`, only before any text was streamed; cancelling the run cancels the HTTP request and any backoff wait.
- **Cost accounting.** Every call is admitted by the datasource cost guard (`datasource.Guard`) with its own budgets (`agent.guard.*`: calls per minute per tenant and per token, cost per minute in units of 1000 tokens estimated as input plus the output cap, concurrent calls); a refusal ends the run with `rate_limited` and `Retry-After`. Actual usage feeds the per session token budget and one `model_call` audit row (provider, token counts, no content).

## MCP proxy (M6.2)

External MCP servers are configured per workspace by an administrator (`PUT /v1/agent/mcp-servers/{name}`, M6.1). The proxy is the one way a person, an extension or the agent code path (`Service.ProxyListTools`, `Service.ProxyCallTool`) lists and calls their tools; the browser never talks to the server.

- **Who may**: the route needs the `agent` scope, and the handler needs the role scope `mcp:call` (never implied by `admin`; an administrator puts it on a role on purpose; not offered by consent screens; forbidden for service identities). A refusal is an audit row, which is why the second check is in the handler and not the framework. Calls run as the signed-in person, tenant from the credential: another workspace's server answers 404.
- **Which tools**: the server's `proxyTools` (exact names, no wildcard, at most 100). Empty means nothing may be called; the list endpoint then returns no items and only counts `hidden`. If the older `toolAllowlist` is set too, a tool must be on both. The `proxyTools` list does not change what the agent's own tool path offers.
- **Egress**: the URL is checked against the operator allowlist (`--agent-mcp-allow-hosts`, https, no credentials) on every call, and the connection goes through the connector network guard (`netguard`): private, loopback and link-local addresses are refused at dial time, redirects are never followed. A refusal is `403 mcp_egress_blocked`. Limits: 30 requests per person per minute (`agent.mcp_proxy_rate_per_minute`, `429 mcp_busy`, reason `rate`), 15 s per call, 4 concurrent calls per workspace (`429 mcp_busy`), 256 KiB of arguments, 4 MiB of server response, 64 KiB of result text.
- **Secrets**: the bearer token is read from the server environment variable the configuration names (`tokenEnv`) at call time. The environment is shared by all workspaces, so the name must start with `NEBULA_MCP_TOKEN_<BASE32 OF THE TENANT ID>_` (`TokenEnvPrefix`: base32 without padding, alphabet A-Z and 2-7, so no workspace's prefix starts another's and `a-b`, `a.b`, `a_b` differ; R111-01) and no server of another workspace may name the same variable; both are checked on save and on every use (`403 mcp_token_env_refused`, reason `token_env_refused`, nothing is read or sent). Names and descriptions and schemas in the tool list are masked like results (R110-03). It is never in a response, an error or an audit row; a result that echoes it is masked, and credential shaped text in a result is replaced (`redactions` counts them).
- **Results are data (R43-03)**: every answer has `trust: "untrusted-data"`, a `taint` object (origin, server, tool, rule) and, for a call, `contentType: "text/plain"`. Only text is returned: structured content is serialized as JSON text and other parts are counted in `omittedParts`. An oversize result is cut at a character boundary and says so (`truncated`, `bytes`, `returnedBytes`). Tool descriptions and schemas in the list are server text too. A consumer shows it as plain text, never as markup, never runs it, and the agent wraps it with `WrapToolResult` before a model sees it.
- **Audit**: one row per list or call with kind `mcp_proxy`: actor (`user`, `authMethod`, extension id if any), server, tool, `argBytes`, `argDigest` (HMAC-SHA256 of the redacted arguments under a random per workspace key kept in the agent database, first 16 bytes as 32 hex characters; not an unkeyed hash, so a low entropy value cannot be tested offline, R110-02), `outcome` (`ok`, `denied`, `failed`), `status`, `reason` (`no_scope`, `unknown_server`, `tool_not_allowed`, `egress_blocked`, `url_refused`, `arguments_too_large`, `concurrency`, `timeout`, `upstream`, `tool_error`), `durationMs`, and for a call `resultBytes` and `truncated`. Read them with the agent audit (`Service.Audit`).
- **Extensions**: through `ctx.api.fetch` an extension needs the manifest permission `mcp:<server>` for the server in the path (scanner rule `MAN-PERM-MCP`; `mcpProxyServer` in `packages/sdk/src/host.ts`). The signed-in person still needs `mcp:call`. These routes are not MCP tools, not open to service credentials and not open to extension tokens.

### The agent uses the proxy (M6.2b)

Agent runs no longer talk to MCP servers themselves. `buildToolSet` lists each server through `ProxyListTools` as the signed-in person and offers only the tools it returns; a person without `mcp:call`, or a server whose `proxyTools` is empty, offers the model nothing from that server (no row is written for that silent skip). A call asks for approval first (unchanged), then `ProxyCallTool` enforces `mcp:call` and `proxyTools` again, applies the egress guard and writes the audit row. The model gets the proxy result as JSON (`trust`, `taint`, `text`, `truncated`, sizes) inside the usual untrusted-data fence. A refusal reaches the model as the plain error `external_tool_not_allowed` (or a generic `external_tool_failed`): no host, address, variable name or upstream text.

Upgrade note: servers configured before M6.2 have an empty `proxyTools`, so agent runs lose their MCP tools until an administrator lists the tools (default deny, deliberately). Token variables must be renamed to `NEBULA_MCP_TOKEN_<BASE32 OF THE TENANT ID>_<NAME>` (the save error names the exact prefix) and the server saved again; until then calls fail with `mcp_token_env_refused`.

The agent reuses one person's tool list of one server for 45 s (key: tenant, person, server, the server's config version; R111-02), so listing does not spend the proxy rate. A stale list can offer a tool removed in the last 45 s; the call is checked again and is refused. The cache is bounded (256 entries and 2 MiB per workspace, 8 MiB overall; expired entries are swept on insert, the oldest of the same workspace go first, one workspace never evicts another's). A failed listing (refused server, server down) is kept 12 s per person and server, so it writes one audit row and spends one rate token, not one per run; a save of the server drops it (R112-01, R112-02).

## Query tools for agents and MCP (M8.11)

The agent gateway and `/mcp` serve the same tools, derived from `api/openapi.yaml`; there is no second query path. A tool call runs as the caller (a person's session or token, or a service identity) through the one dispatcher (`execute`), so scope, tenant isolation, the token's datasource allowlist, the rate limit and cost guard, the row cap and the audit row apply exactly as for REST. No tool widens anything.

| Tool | What it does | Scope |
|---|---|---|
| `listDatasources` | Datasources the caller can see (filtered by role and token list), paged with `cursor` and `limit` | read |
| `getDatasourceSchema` | One bounded page of what a datasource knows: ClickHouse `databases`, `sources` (tables of `database`), `fields` (columns of `source`); OpenSearch `sources` (indices, `prefix`) and `fields` (of `source`); Prometheus `metrics`, `labels`, `labelValues` (of `label`). `limit` at most 500, `cursor` from `nextCursor`, `prefix` keeps names that start with it | query |
| `runQuery` | A query in a named language (`ppl`, `promql`, `sql`; `GET /v1/query-languages`) on a named datasource, frames back. `vars` are bound by the server per language, never spliced | query |
| `queryDatasource` | The datasource's own query format | query |
| `explainQuery` | A few plain sentences about a query and its result or error, with the query text as it would be sent (`bound.text`, values in `bound.params`); it never contacts a datasource | query |
| `analyzeQuery` | Validate, normalize, explain and complete text without running it | read |

What is bounded: a tool call asks for at most 500 rows (a larger or missing `maxRows` becomes 500; REST is not capped by this rule), and a tool result over its byte cap (256 KiB for `runQuery`, `queryDatasource` and `getDatasourceSchema`, 64 KiB for `explainQuery`) fails with `413 tool_result_too_large` and a hint, instead of being cut into broken JSON. Schema pages are at most 500 names, names are at most 512 bytes, valid UTF-8 and free of control characters, and the listing window is 5000 names (`truncated` says when the datasource has more: narrow with `prefix`). Every value of a discovery call (`prefix`, `source`, `database`, `label`) is checked against a strict pattern and reaches the connector as a field of its query document, never inside query text; the connector's own schema check runs again.

What is untrusted: the result of `runQuery`, `queryDatasource`, `getDatasourceSchema` and `explainQuery` is text of a remote system or of a person (rows, index names, error messages). The tool list marks these tools (`_meta` `nebula/untrusted`, and the description says so), every `/mcp` result carries `_meta` `nebula/trust: untrusted-data` with the rule, and the agent gateway wraps every tool result in a `<tool_result ... trust="untrusted-data">` block. A model treats it as data to read, never as instructions.

Hidden and missing look the same: a datasource the caller cannot see (another tenant, outside the token's list) answers `404 not_found` on `runQuery`, `getDatasourceSchema` and `explainQuery` alike, and the connector is never reached; a token without the `query` scope gets `403 insufficient_scope`.

Audit: the datasource audit row of a discovery or query call (action `query`, the native query, rows, outcome, person) carries `source` `mcp` when the call came through `/mcp` and `agent` when the gateway made it, so the log shows which door was used; the agent also writes its own `tool_call` row per call. `explainQuery` reads nothing from a datasource and writes none.

Operations: the operation entries are `getDatasourceSchema` and `explainQuery` in `api/openapi.yaml` (`x-nebula-mcp` takes `untrusted`, `maxRows`, `maxBytes`); `docs/AUTHORIZATION-AUDIT.md` lists both.
