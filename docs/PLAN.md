# Nebula — extension-first web platform for agentic-world observability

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

## Multi-tenancy and AWS
- Tenant ID flows in `context.Context` from authentication to the store. A store call without a tenant fails.
- **Pooled mode:** shared process and database, with Postgres RLS. For small customers.
- **Silo mode:** a full stack per customer, each in its own AWS account or EKS namespace, with its own database, S3 bucket and KMS key. For customers that need strong isolation.
- Same binary and image for both. A control plane (later) provisions tenants and routes them to a pool or a silo.
- Per-tenant: KMS key, extension set and versions, quotas, rate limits, audit log.
- Extension code (WASM) is instantiated per tenant with its own memory and time limits. Web extensions are per-tenant config, so each customer can run a different set.

## Milestones
- **M0** Scaffold, manifest schema, SDK types, ADRs (this commit).
- **M1** Go server: config, SQLite/Postgres store with tenant-scoped API, extension registry, import-map endpoint, serves embedded shell, operation registry that generates REST, OpenAPI and an MCP server.
- **M2** Shell: nav and routes, Shadow DOM sandbox, hello-ext loaded without rebuild (the proof).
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
