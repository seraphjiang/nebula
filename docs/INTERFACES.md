# Public interfaces

Nebula has two public surfaces from day 1. Both are versioned contracts. Changing them follows the policy at the bottom.

## 1. Build time (extension authors)
| Interface | Location | What it is |
|---|---|---|
| Manifest | `schema/extension.manifest.schema.json` | `nebula.json`. JSON Schema, validated at pack time and again at install time. |
| SDK types | `packages/sdk` (`@nebula/sdk`) | TypeScript types and `defineExtension`. Zero runtime dependencies. At runtime the core supplies the implementation through the import map. |
| UI kit | `packages/ui` (`@nebula/ui`) | Optional shadcn-based components and design tokens. Also supplied by core at runtime, so it is not bundled into extensions. |
| CLI | `nebula ext ...` | See below. |
| Templates | `nebula ext new <name> --template react\|vanilla\|svelte\|wasm-go` | Working starting points. |

### CLI contract
| Command | Behavior |
|---|---|
| `nebula ext new` | Scaffold from a template. |
| `nebula ext dev [--core URL]` | Build with esbuild in watch mode and hot-load into a running core as a dev-only extension for the signed-in developer. |
| `nebula ext build` | Produce `dist/` with `web/index.js`, CSS and optional `server/ext.wasm`. Externalizes `react`, `react-dom`, `@nebula/sdk` and `@nebula/ui`. |
| `nebula ext validate` | Check the manifest, the permissions against what the code uses, size budgets, and the SDK version range. |
| `nebula ext pack` | Create a `.nebulaext` archive with manifest, files, hashes and SBOM. |
| `nebula ext sign` / `verify` / `publish` | Sign, verify and push to a registry. |
| `nebula ext search\|install\|update\|remove` | Store operations (admin). |

Every command supports `--json` for machine-readable output, so agents and CI can use them. Exit codes are stable.

### Rules for extension code
- Extensions may use any framework and any dependency. They bundle their own, and only the four shared packages above come from core.
- Extensions render only into the shadow root they are given. They do not touch the host document.
- Extensions use the SDK to reach data, storage and the agent. Direct cross-origin calls need an `http:<host>` permission.

## 2. Run time (web API)
| Interface | Location | Notes |
|---|---|---|
| REST | `api/openapi.yaml` (OpenAPI 3.1) | Path prefix `/v1`. Served live at `/openapi.json`. |
| MCP | `/mcp` (streamable HTTP) and `nebula mcp` (stdio) | Generated from the operations marked `x-nebula-mcp`. Same schemas as REST. |
| Agent event stream | SSE from `POST /v1/agent/sessions/{id}/messages` | Typed events, see `AgentEvent`. |
| Extension routes | `/x/<extension-id>/...` | Routes a server-side extension (WASM) adds. Authenticated and permission-checked by core. |
| Discovery | `/llms.txt`, `/openapi.json`, `/.well-known/oauth-authorization-server` | For agents and tools. |

### API conventions
- JSON everywhere. Cursor pagination (`cursor`, `limit`, response `nextCursor`).
- One error shape (`Error`) with stable `code`, a `hint`, and `requestId`.
- Writes accept `Idempotency-Key` and `?dryRun=true`.
- Auth: OAuth 2.1 (authorization code with PKCE) or scoped bearer tokens. Scopes: `read`, `write`, `admin`, `query`, `agent`.
- Secrets are write-only. They never appear in any response.
- Tenant is derived from the credential, never from a client-supplied header.

## 3. How we keep the contracts honest
- **Single source of truth.** `openapi.yaml` and the manifest schema are hand-written first. The Go server, the TypeScript client, MCP tools and docs are generated from them. A CI check fails if generated code is stale.
- **Contract tests.** Each operation has a fixture. The same fixtures run against REST and MCP.
- **Compatibility tests.** A set of reference extensions built against older SDK versions must keep loading in CI.
- **Type checks.** `packages/sdk` must compile with `tsc --strict` on every change.

## 4. Versioning and stability policy
- REST is versioned in the path (`/v1`). Within a major version we only add: new optional fields, endpoints and enum values (clients must ignore unknown ones). Removing or changing meaning requires `/v2`, with both served for at least 12 months.
- The SDK uses semver. Extensions declare `engines.sdk` in the manifest, and core refuses to load an extension whose range it cannot satisfy. Core supports the current and previous SDK major at the same time.
- Deprecations are announced in the type docs and in a `Deprecation` response header, and they are listed in `docs/CHANGELOG.md`.
- Stability tiers appear in the docs: `stable`, `beta`, `experimental`. During 0.x everything is `experimental`, and from 1.0 only `stable` and `beta` can be depended on.
