# Nebula — extension-first web platform for agentic-world observability

Source requirements: [REQUIREMENTS.md](REQUIREMENTS.md).

Replaces the heavy OpenSearch Dashboards (OSD) model. **Core = platform only. Every user-facing feature is an extension.**

## Decisions (confirmed)
| Area | Decision |
|---|---|
| Backend | Go, single static binary (also a Docker image). Server-side extensions run in WASM via wazero. |
| Frontend | TypeScript, React, Vite/esbuild, Tailwind + shadcn/ui |
| Extension loading | Prebuilt ESM bundles + import map + manifest. No core rebuild or rebundle. |
| Server-side ext | Yes, sandboxed (WASM), with capabilities declared in the manifest |
| Deployment | Self-hosted: one binary or one Docker image |
| Tenancy | Multi-tenant with RBAC (orgs, roles, per-datasource grants) |
| Auth | Local login out of the box, OIDC/OAuth, SAML later |
| v1 sample extensions | Explore, Dashboards, Search (public SDK only) |

## Public interfaces (day 1)
Build-time (manifest, SDK, UI kit, CLI) and run-time (REST/OpenAPI, MCP, agent event stream) contracts are defined before any implementation. See [INTERFACES.md](INTERFACES.md), `api/openapi.yaml`, `packages/sdk/src/index.ts` and `schema/`. Server, clients and MCP tools are generated from these files.

## Core responsibilities (and nothing more)
1. Extension runtime: discover, install, enable, disable, version, load.
2. Navigation shell: nav registry, routes, command palette, layout slots.
3. Web sandbox: per-extension style and DOM isolation (Shadow DOM), CSP, optional iframe mode.
4. Data source connectors: OpenSearch, Prometheus, S3, CloudWatch, ClickHouse, Datadog. Each ships as a bundled first-party **connector extension** that uses the same server-side API as third parties.
5. Credential vault: encrypted at rest (envelope encryption), never exposed to the browser.
6. Integrations: outbound OAuth and webhooks for other web services.
7. Agent and MCP configuration: register agents, MCP servers and tools. Provide a permissioned proxy.
8. Identity: login, sessions, OIDC/OAuth, orgs, RBAC.
9. Design system: tokens and shadcn components in `@nebula/ui`, which extensions may use.

## Extension model
- Directory or archive containing `nebula.json` (see `schema/extension.manifest.schema.json`), `web/index.js` (ESM), optional `web/style.css`, optional `server/ext.wasm`.
- Install by dropping into `$NEBULA_HOME/extensions/<id>@<ver>/` or via the API/UI. The server reads manifests and serves the import map. The browser `import()`s the entry. **No rebuild.**
- Shared singletons through the import map: `react`, `react-dom`, `@nebula/sdk`, `@nebula/ui`. Everything else is bundled by the extension, so it can have its own dependencies and CSS without affecting core.
- Mount contract: `export default { activate(ctx) }`, where ctx gives `registerRoute`, `registerNav`, `registerPanel`, `datasources`, `storage`, `events`.
- Isolation: each extension mounts into a Shadow DOM root. Its CSS is injected into that root only. Tailwind preflight in the extension cannot leak.
- Server side: WASM module exports handlers. Host functions are gated by manifest `permissions` (`datasource:<type>`, `http:<host>`, `kv`, `secret:<name>`). Memory and CPU are limited.
- Compatibility: `engines.nebula` semver range and `sdk` API version, checked at load.

## Repo layout
```
core/server/        Go: HTTP API, ext runtime, vault, auth, connectors host
core/web/shell/     TS: shell, router, nav, sandbox, import-map loader
packages/sdk/       @nebula/sdk  — public extension API (types + runtime)
packages/ui/        @nebula/ui   — shadcn-based components + tokens
extensions/         first-party extensions (hello-ext now; explore, dashboards, search, connectors)
schema/             manifest JSON schema
docs/
```

## Build speed and bundling goals
- Shell: Vite, target cold build < 5s and HMR < 200ms. Extensions build independently with esbuild in < 2s each.
- `make build` emits one binary with the shell embedded (`go:embed`). Extensions are external, so the binary never changes when they do.
- `nebula ext pack` produces a `.nebulaext` tarball. `nebula ext dev` hot-loads a local extension into a running core.

## AI-native design
- **One schema, many surfaces.** Every capability is defined once as a typed operation (JSON Schema in, JSON Schema out, with descriptions and examples). From that one definition we generate the REST API, the OpenAPI 3.1 document, and the MCP tools. They cannot drift apart.
- **MCP out of the box.** Core runs an MCP server (streamable HTTP, plus stdio through the CLI). It exposes datasources, queries, dashboards, search, extensions and settings as tools, resources and prompts. Extensions contribute their own tools in the manifest (`contributes.mcpTools`) and they appear automatically.
- **Core is also an MCP client.** Users register external MCP servers and agents in the config. Calls go through a permissioned proxy that applies the same RBAC and audit as human users.
- **Agent-friendly API rules.** Stable IDs. Consistent errors with machine-readable codes and a "how to fix" hint. Cursor pagination. Idempotency keys. Dry-run on writes. Output limits with truncation markers. `/llms.txt` and `/openapi.json` are served.
- **Auth for agents.** Scoped, short-lived tokens (OAuth 2.1 with PKCE and dynamic client registration for MCP). Every token is bound to a tenant, a role and a datasource allowlist. Every call is audited with its caller (user or agent) and its tool.
- **Safety.** Read-only by default. Writes and destructive operations need an explicit scope. Query cost limits per token. Secrets are never returned to any caller, human or agent.

## Extension store (marketplace)
Managing extensions is a core capability, so the store UI and API live in core. The content comes from registries.
- **Registries.** Sources of extensions: the public Nebula registry, private registries (a static `index.json` plus `.nebulaext` files on S3 or HTTP, or OCI), and direct upload by an admin. Each tenant has an allowlist of registries. Air-gapped and silo deployments can mirror a registry.
- **Lifecycle per tenant:** `available` (in a registry) -> `installed` (an admin put it on the server) -> `approved` (an admin made it available to users, with a policy) -> `enabled` (a user turned it on for themselves).
- **Admin policies per extension:** `blocked`, `opt-in` (approved, off by default), `default-on` (users can turn it off), `required` (on for everyone). Admins can also scope an approval to roles or groups.
- **Admin flow:** browse the store, review the manifest and the permission list, install a version, grant the requested permissions, approve it for users. Pin a version or pick an update channel. An update that asks for new permissions needs re-approval and is held until then. Rollback is one click.
- **User flow:** the store shows only approved extensions. A user can enable or disable them and set personal settings. A user can never gain permissions that the admin did not grant.
- **Loading.** The import map and the boot payload include only the extensions that are enabled for that user, so unused extensions cost nothing. Install, enable and update need no restart and no rebuild. Updates apply on the next page load, or live if the extension supports it.
- **Trust and supply chain.** Packages are signed (Sigstore/cosign or minisign). The server verifies the signature and the content hash against trusted publisher keys before install. Unsigned extensions are allowed only if an admin turns that on. A revocation list is a kill switch: a revoked extension is disabled everywhere. Extensions ship an SBOM, and the registry can run scans. Server-side code stays inside the WASM sandbox, and web code stays inside its Shadow DOM or iframe.
- **Multi-tenant.** The catalog is global (control plane). Install, approval and enablement are per tenant. In silo mode each customer controls its own set.
- **AI.** The store is exposed through MCP and the agent gateway: search, describe, compare permissions, and request install. Install and approve need admin scope plus explicit approval, and the agent can only suggest them to a regular user.
- **CLI.** `nebula ext search|install|update|remove|pack|publish|verify`.
- **Audit.** Every install, approval, enablement, update and revocation is logged with who and when.

## AI-native frontend experience
The agent is a first-class user of the UI, not a chat widget bolted on the side.
- **Agent surface in the shell (core slot).** A docked copilot panel, a natural-language command palette (`Cmd+K`), and "Ask about this" on any selection or panel. The shell owns the session, streaming and approvals. Extensions never build their own chat.
- **View context protocol.** Each view publishes a small semantic snapshot of what the user sees: route, selected datasource, time range, query, selected rows, and visible panels. The agent receives it automatically, so "why did this spike?" needs no copy and paste. `ctx.agent.publishContext(snapshot)`.
- **Frontend actions (tools the agent can call in the browser).** Extensions register typed actions such as `navigate`, `setTimeRange`, `runQuery`, `addPanel` and `openTrace`. They use the same JSON Schema definitions as the backend operations, so the agent drives the UI and the API with one vocabulary. `ctx.agent.registerAction(def, handler)`.
- **Generative UI from a safe catalog.** The agent answers with structured blocks (chart, table, trace, log list, diff, form) that the shell renders from the registered component catalog. It never runs agent-written code in the page. Extensions add components to the catalog through `contributes.agentComponents`. Every block can be pinned to a dashboard or saved as a query.
- **Human in the loop.** Reads run freely. Writes and destructive actions show a diff and need approval, with an optional "allow for this session". Every approval is audited.
- **Transparent runs.** Streaming tokens and tool calls, with each step expandable. Citations link back to the source query, document or trace. The agent's own runs are stored as traces, so Nebula can observe the agents running inside it.
- **Model-agnostic, bring your own key.** The model provider is configured per tenant (keys in the vault). The browser never sees keys: the shell talks to the Nebula agent gateway, which enforces quotas, redaction and audit.
- **Wire protocol.** Server-sent events with a typed event stream (message, tool_call, tool_result, ui_block, approval_request, state). It is compatible in spirit with AG-UI, and we may adopt it directly.
- **Agent-readable DOM.** Stable `data-nebula-*` roles and labels and accessible names throughout `@nebula/ui`, so external browser agents can operate the app reliably.
- **Progressive AI.** Every feature works without a model configured. AI features appear when a model is set up.

## Multi-tenancy and AWS
- Tenant ID flows in `context.Context` from authentication to the store. A store call without a tenant fails.
- **Pooled mode:** shared process and database, with Postgres RLS. For small customers.
- **Silo mode:** a full stack per customer, each in its own AWS account or EKS namespace, with its own database, S3 bucket and KMS key. For customers that need strong isolation.
- Same binary and image for both. A control plane (later) provisions tenants and routes them to a pool or a silo.
- Per-tenant: KMS key, extension set and versions, quotas, rate limits, audit log.
- Extension code (WASM) is instantiated per tenant with its own memory and time limits. Web extensions are per-tenant config, so each customer can run a different set.

## Milestones
- **M0** Scaffold, manifest schema, SDK types, OpenAPI v1 draft, interface and versioning policy. Done.
- **M0b** Contract tests (`npm test`) running. Done.
- **M1a** `nebula dev` supervisor and build graph, see [DEV-AND-TEST.md](DEV-AND-TEST.md).
- **M1** Go server: config, SQLite/Postgres store with tenant-scoped API, extension registry, import-map endpoint, serves embedded shell, operation registry that generates REST, OpenAPI and an MCP server.
- **M1b** Extension store backend: registry client, install, signature verification, per-tenant lifecycle (installed, approved, enabled), policy model, revocation, audit.
- **M2d** Playwright e2e harness (headless, local or remote, auth fixtures, mock IdP), OTel and devtools extension.
- **M2** Shell: nav and routes, Shadow DOM sandbox, hello-ext loaded without rebuild (the proof).
- **M2c** Store UI: admin install and approval screens, user store (enable or disable), permission review.
- **M2b** Shell agent panel and command palette, view-context protocol, frontend actions, generative-UI catalog, approval flow, SSE event stream. Backend agent gateway.
- **M3** Auth (local + OIDC), orgs, RBAC, session.
- **M4** Vault and datasource API. Connectors: Prometheus, OpenSearch first, then ClickHouse, S3, CloudWatch, Datadog.
- **M5** WASM server-side extension host and permission model.
- **M6** Agent/MCP config and OAuth integrations.
- **M7** Sample extensions: Search, Explore, Dashboards.

## Open items
- Go is not installed on this box. Install it before M1 (e.g. `sudo snap install go --classic`).
- Final product name (Nebula is a working title; check trademark or collisions).
- WASM guest language for extension authors (TinyGo, Rust, AssemblyScript) and a Go SDK template.
- Dashboard saved-object format: reuse the OSD import format for migration, or define a new one.
