# Public interfaces

Nebula has two public surfaces from day 1. Both are versioned contracts. Changing them follows the policy at the bottom.

## 1. Build time (extension authors)
| Interface | Location | What it is |
|---|---|---|
| Manifest | `schema/extension.manifest.schema.json` | `nebula.json`. JSON Schema, validated at pack time and again at install time. |
| SDK types | `packages/sdk` (`@nebula/sdk`) | TypeScript types and `defineExtension`. Zero runtime dependencies. At runtime the core supplies the implementation through the import map. |
| UI kit | `packages/ui` (`@nebula/ui`) | Optional shadcn-based components and design tokens. Also supplied by core at runtime (one hashed copy for all extensions, X23), so it is not bundled into extensions unless they build with `--bundle-kit`. `engines.ui` in the manifest is the semver range of the kit version an extension was built against; `web.bundledEntry` names a self contained fallback build. |
| CLI | `nebula ext ...` | See below. |
| Templates | `nebula ext new <name> --template react\|vanilla\|svelte\|wasm-go` | Working starting points. |

### Required core extensions
A manifest may set `coreExtension: true` (first-party extensions only). Such an extension ships separately from the binary but belongs to every deployment: the store listing flags it (`core: true`) and `nebula provision`, `nebula dev` and the test harness install it default-on (`docs/PROVISIONING.md`). The shell never names it; it only reads what it contributes (routes, navigation under the section "Settings") and shows a plain "install it" notice where a missing one would be expected.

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
- Extensions may use any framework and any dependency. They bundle their own dependencies; only the shared packages above (SDK, `preact`, the UI kit) come from core through the import map.
- Extensions render only into the shadow root they are given. They do not touch the host document.
- Extensions use the SDK to reach data, storage and the agent. Direct cross-origin calls need an `http:<host>` permission.

## 2. Run time (web API)
| Interface | Location | Notes |
|---|---|---|
| REST | `api/openapi.yaml` (OpenAPI 3.1) | Path prefix `/v1`. Served live at `/openapi.json`. |
| MCP | `/mcp` (streamable HTTP) and `nebula mcp` (stdio) | Generated from the operations marked `x-nebula-mcp`. Same schemas as REST. |
| Agent event stream | SSE from `POST /v1/agent/sessions/{id}/messages` | Typed events, see `AgentEvent`. |
| Extension routes | `/x/<extension-id>/...` | Routes a server-side extension (WASM) adds. Authenticated and permission-checked by core. |
| Extension assets | `/ext/<id>/<rev>/web/<file>` | **Authenticated** (session cookie, bearer, or in token mode the HttpOnly `nebula_ext_token` cookie the server sets through `POST /ext/_session` (bearer in the Authorization header required, SameSite=Strict, scoped to `/ext/`, 8 hours at most, `DELETE /ext/_session` clears it; one cookie per browser, so one token per profile, and a second tab with another token replaces it and the first tab shows a notice)), served only to a tenant that has that exact revision installed and not blocked; otherwise 404. Only `.js .mjs .css .json .map .png .jpg .webp .gif .woff2 .wasm .txt` from `web/`; the Content-Type comes from that table. Every response: `Content-Security-Policy: sandbox; default-src 'none'; frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`, `Cross-Origin-Resource-Policy: same-origin`, `Cache-Control: private, no-cache`; worker and service worker requests get 404. A package with `.html .htm .xhtml .svg .xml .pdf` or an unknown type under `web/` is refused at pack, upload and install (`pkg.Read`). Load them with `import()`, `<link>`, `<img>` or `fetch`, never navigate. |
| Extension storage | `/v1/ext-storage/{extId}/{scope}[/{key}]` | The SDK sends `X-Nebula-Ext: <caller id>`. The caller must be installed and approved; it writes only its own namespace; reading another extension needs `kv:read:<id>` and reads only keys the owner stored with `shared: true`; cross reads are audited (`extstorage.cross_read`). In-realm code names itself in the header (a claim: a guard rail, not a barrier against hostile in-realm code). A sandboxed extension (X32.2) calls it only through the shell with an **extension-bound token** (`mintExtensionToken`, `POST /v1/extensions/{id}/sandbox-token`; operations marked `x-nebula-ext-token` accept it and nothing else does): the server takes the extension id from the token and refuses a different `X-Nebula-Ext` (`ext_claim_mismatch`). Every permitted read of another extension's data is audited as `extstorage.cross_read`: the first read of a person, caller, target and operation is written at once, the same reads within the hour are counted into the next row (`count`); every denial is its own row at once, and a different person, caller, target, key or workspace is never merged (X25.p14-8). The folding is bounded (R101-01, R101-02): at most 4,096 entries (a read of a new key past that is written at once and not remembered, so a full map means more rows, never fewer), `what` is cut to 128 bytes in a row (`whatLen` gives the full length), the quiet entries are dropped by a timer, not per row, and an entry dropped with reads pending (or at shutdown) writes one closing row with `count` and `closing: true`. |
| Discovery | `/llms.txt`, `/openapi.json`, `/.well-known/oauth-authorization-server` | For agents and tools. |

### API conventions
- JSON everywhere. Cursor pagination (`cursor`, `limit`, response `nextCursor`).
- One error shape (`Error`) with stable `code`, a `hint`, and `requestId`.
- Writes accept `Idempotency-Key` and `?dryRun=true`.
- Auth: OAuth 2.1 (authorization code with PKCE) or scoped bearer tokens. Scopes: `read`, `write`, `admin`, `query`, `agent`.
- Secrets are write-only. They never appear in any response.
- Tenant is derived from the credential, never from a client-supplied header.
- Release version: `GET /v1/version` (scope read) returns `{version, apiVersion}`; `version` is the x.y.z stamped from the `VERSION` file at build time (`0.1.0-dev` unstamped), `apiVersion` is the OpenAPI `info.version`.

## 2a. Datasource types and query languages (M8.3, M8.4)

**A datasource type** is anything a datasource can be: OpenSearch, Prometheus, ClickHouse, S3 and so on. Built-in connectors (`core/server/connector`) and extensions describe a type the same way, `connector.Descriptor`:

```
id, label, source ("builtin" or the providing extension id),
configSchema (JSON Schema), credentialSchema (JSON Schema; the fields are stored encrypted, never returned), querySchema,
capabilities  (query, test, logs, metrics, traces, ...), queryLanguages (ppl, promql, sql), testConnection (bool)
```

An extension contributes types in its manifest, `contributes.datasourceTypes[]` with exactly those fields (the manifest schema validates them; ids are lowercase `a-z0-9-` and cannot collide with a built-in type or another extension's type). Core then (1) lists them in `GET /v1/datasource-types` for tenants that have the extension enabled, (2) validates every datasource of the type against its `configSchema` and `credentialSchema` on create and update, (3) stores the credentials in the vault, (4) routes `test` and `query` to the type's `connector.Backend` (`Test`, `Query` with the stored config and decrypted credentials), with the same scope, token allowlist, row cap, timeout, cost guard, redaction and audit as built-in types. A declared type without a loaded backend answers `501 datasource_type_backend_unavailable`. Backends are in-process Go today (`datasource.RegisterManifestTypes` takes a resolver); a resolver that calls the extension's WASM component through the wasm host plugs in at the same place. Extension types are registered when the server starts.

Datasources: many per type, one **default per type and tenant** (`default: true`; the first of a type is the default, deleting the default promotes the oldest). `PATCH /v1/datasources/{id}` changes name, config, secrets (merge, `null` removes) and the default flag, validated like a create.

**A query language** (`core/server/query`) is registered once and offers `Validate` (diagnostics with line and column), `Normalize`, `Complete` (hooks; the caller may pass known fields, metrics, labels, tables) and `Explain`. Built in: `ppl`, `promql`, `sql`. `POST /v1/query` takes `{datasource?, language, text, timeRange?, step?, mode?, params?, maxRows?, timeField?, shape?, traceColumns?}`, validates the text, routes it to the datasource type's native query (opensearch: ppl via `/_plugins/_ppl`, sql; prometheus: promql range or instant; clickhouse: sql with `{from}`/`{to}` bound; extension types with a declared language get the generic document `{language, text, mode, step, params, timeField}`), runs it through the datasource service and returns `{frames, warnings, language, datasource, datasourceType, text}`. `POST /v1/query/analyze` runs only the language hooks, `GET /v1/query-languages` lists the languages.

An extension may also contribute **query languages**, `contributes.queryLanguages[]` (`id`, `label`, `keywords`, `functions`, `startsWith`, `forbidden`, `lineComments`). They go through the same `Language` interface and router as the built-in ones (validation, completion hints, explain), are registered per server, cannot replace a built-in language or another extension's, and a datasource type names them in its `queryLanguages`. A language that needs real parsing is Go code registered with `query.Registry.Replace(lang, extensionID)`. Outbound network access of connectors is operator policy (`connectors.allowed_address_ranges`, `connectors.block_private_ranges`, `connectors.extra_blocked_ranges`, `connectors.allow_insecure_tls`); a datasource can only narrow it with `allowedAddressRanges`, and cloud metadata addresses (including IPv6 forms that embed them: NAT64, 6to4, Teredo) are never reachable.

**Frames** (`connector.Frame`) always carry `meta.shape`:
- `table`: columns of any type, rows are records.
- `timeseries`: first field `time`, then number fields; each number field is one series and its `labels` identify it.
- `trace`: one row per span with `traceId, spanId, parentSpanId, serviceName, operation, startTime, durationMs, status, kind, attributes`; spans of a trace form a tree through `parentSpanId` (a missing parent makes a root). Ask for it with `shape: "trace"` (columns are matched by common names, or mapped with `traceColumns`).

## 2b. Dependencies and extension points (X15)

See `docs/EXTENSION-POINTS.md` for the full guide. Manifest: `dependencies[]` (`id`, `range`, `api`, `points`, `optional`), `provides` (`apiVersion`, `points[]`), `contributes.points`. API (additive): `POST /v1/extensions/plan` (dry run), `GET /v1/extensions/{id}/dependencies`, `GET /v1/extension-points`; installs take `withDependencies`, `confirm`, `sources`; policy patches and deletes take `cascade` and `confirm`. Refusals are 409 with a problem code (`dependencies_required`, `has_dependents`, `confirmation_required`, `plan_changed`, ...).

**Extension sources and package storage** (`core/server/extsrc`) are two small interfaces; installing, updating, rolling back and the Settings screens only talk to them (ADR 0001: later contributable by extensions as extension points).
- `Source` (read only): `Name`, `Type`, `List(Query)` (extensions with versions, permissions, sha256, size), `Get(id, version)` (version "" is the newest stable), `Fetch(id, version)` (bytes that match the listed digest), `Verify(package, trustedKeys)` (returns `Trust{signed|builtin|unsigned}` or a `TrustError` with code `bad_signature` or `untrusted_publisher`). Optional: `Revoker` (registries publish revocations), `Writer` (the upload source). Built in types: `registry` (http, https or a directory), `s3` (index and packages under a bucket prefix), `localdir` (operator listed directory), `builtin` (the shipped catalog), `uploads` (admin uploads, per tenant).
- `PackageStore`: `Put(id, version, archive, signature)` (computes the sha256; content addressed, so two different archives of one version coexist), `Get(id, version, digest)` (re-hashes, `ErrIntegrity`), `List(id)`, `Delete`. Optional `Namespacer` (per tenant isolation). Types: `local` (versioned directory) and `s3`.
- Both are registered by a type id with a JSON Schema for their settings (`extsrc.RegisterSourceType`, `RegisterStoreType`), selected by configuration (`extensions.sources`, `extensions.storage.type` and `.settings`), validated before use and never given a credential value, only a `credentialsRef`. A new kind of source (an HTTP API, OCI, git) is one new file that registers itself.
- Every implementation must pass `core/server/extsrc/conformance` (`RunSource`, `RunStore`); the fakes used in tests run the same suites. Details, formats and trust rules: `docs/EXTENSION-SOURCES.md`.

## 2c. Shared time range: `ctx.time` (X24.0)

A core host service of `@nebula/sdk` (`packages/sdk/src/time.ts`), a platform primitive like the theme. Not every page has a time range, so the shell shows no time control: a page opts in by using `ctx.time` with the kit picker `RangePicker` from `@nebula/ui/data` (the component only draws and validates; the value lives in the host).
- `ctx.time.range` (`{from, to}`: RFC 3339 or `now`, `now-15m`; units s m h d w), `ctx.time.linked`, `ctx.time.set(range)` (throws on an invalid range; linked: becomes the shared range for every linked page, remembered per tenant and user in the browser), `ctx.time.unlink()` (keep the current range as the page's own; later shared changes do not reach it, `set` stays local), `ctx.time.link()`, `ctx.time.setDefault(range)` (a page's natural starting range, used only while nobody has chosen one; never marks the range as chosen), `ctx.time.resolve(range?)` (epoch ms or null), `ctx.time.subscribe(fn)`.
- Shared default is the last hour. Persisted as `nebula.time:<tenant>:<user>` in localStorage (a failing storage just means "not remembered"). The value is not a secret and travels in no command.
- `resolveTimeRange`, `DEFAULT_TIME_RANGE` and the types are exported from `@nebula/sdk`. Tests: `packages/sdk/test/time.test.mjs`.
- Manifest: no declaration is needed (nothing to review: the range is not data). Extensions that take a range from other sources keep working.

- **Adopted by (X24.3):** Explorer, Metrics and Traces. Each calls `ctx.time.setDefault` only when its page is shown (a command or another route that starts the extension does not), shows `Shared range / Own range` (`unlink()` / `link()`), runs again when the shared range changes, and treats a range in a link or saved query as its own for that page. No change to the `ctx.time` interface itself.

## 2d. Dialog and page services: `ctx.ui.openDialog`, `ctx.page` (X26)

Host services of `@nebula/sdk` that only the shell can provide (it holds the closed shadow roots), used by `nebula.feedback` (`docs/FEEDBACK.md`).
- `ctx.ui.openDialog({ title, mount, size?, onClose? })` returns `{ close(), dispose() }`. The shell draws the modal (title, close button, Escape, focus trap, focus return, the page behind is inert) and mounts `mount` into its own closed shadow root with the extension's manifest styles. One dialog per extension, at most one opened a second and none within 500 ms after a close (an `onClose` that opens the next dialog throws). No permission, but the shell draws "From <extension name>" in the header, which the definition cannot change, and shows it in the browser top layer. R36-02.
- `ctx.page.capture()` (permission `page:capture`) resolves `{ dataUrl (PNG), width, height, method: "dom" | "display-media", blanked }`: the visible page rendered by the shell, with `data-nebula-redact` elements and secret inputs blanked and `data-nebula-capture-ignore` elements (shell dialogs) left out. Only if rendering fails does it ask the browser (`display-media`). Needs user activation plus a trusted click or key press in the last 3 s, otherwise it rejects; the shell shows a notice naming the extension, limits to 10 calls a minute and logs (R36-01, `docs/ISOLATION.md`).
- `ctx.page.context({ includeSensitive? })` (permission `page:context`) returns a Promise of `{ entries, data }` (asynchronous since R36-01; same gesture, notice, rate limit and log rules as capture): route, extensions and versions, screen, browser, recent client errors and command names, and extension snapshots by the agent context rules (sensitive ones only when `includeSensitive` is true AND the person agrees in a dialog the shell draws; the call rejects if they decline). Secrets are masked at every depth.
- `ctx.help` (X30, `docs/HELP.md`): `topics()`, `topic(id)`, `forRoute(path?)`, `canOpen(topic?)`, `open(topic?, section?)` (false when no viewer or an unknown topic), `registerViewer(open)` (permission `help:viewer`, one viewer) and `onChange`. Topics come from `contributes.help` in manifests; files are same-origin, under the contributor's `web/`, rendered as safe markdown only.
- Both permissions are listed in the manifest schema and shown in the install review in plain words.

## 2e. Visualization types: `ctx.viz`, `contributes.visualizations` (X28.2a, ADR 0002)

Core owns the visualization contract (`packages/sdk/src/viz.ts`, `VIZ_API_VERSION` 1.0.0); every type is an extension contribution, none is built in. An extension declares types in `contributes.visualizations` (schema: `schema/extension.manifest.schema.json`; id, version, title, category, aliases, `engines.viz`, `accepts`, `optionsSchema`, `editorSchema`, capabilities, interactions, sizeHint) and attaches the implementation with `ctx.viz.register(id, impl)` (`VizType.mount(root, props)` returns a `VizInstance`). Registering an id the manifest did not declare throws and is audited.

- **SDK**: `VizRegistry` (`viz-registry.ts`: `list`, `get`, `resolve`, `onChange`, `setResolved` and `hostImpl`; the shell feeds it `GET /v1/visualizations`. `hostImpl(id)` returns the frozen implementation and exists only on the registry instance the shell owns: the per-extension `ctx.viz` facade is frozen and has `apiVersion`, `register`, `list`, `get`, `resolve`, `onChange`, no `impl`, so one extension cannot read the frames another type is given or alter its code, R41-01. `register` needs the `viz:render` permission, an id the manifest declares and the resolved list gives to this extension in state `enabled`, and refuses a second live registration of the same id), `resolveOptions` / `applyDefaults` / `checkEditorSchema` (`viz-schema.ts`). `resolve` answers `ok`, `upgrade`, `incompatible` (other major without `migrate`, or saved newer than installed), `disabled`, `blocked`, `missing`; an alias (`osd:pie`) resolves to its type.
- **Server** (`core/server/viz`): manifest validation (`validateVisualizations`: id format and length, title and description length, alias count and syntax, enums, `preview` and `web.entry` paths, unique ids, semver, schema size cap 64 KB, `optionsSchema` compiles with file, http(s) and other loaders denied, so a `$ref` outside the document is refused; a manifest with visualizations must request `viz:render`), one id and alias clash hook (`viz_id_clash`, per tenant) on local install, upload review, registry install, stage, approve and rollback (`extstore.Service.OnInstallCheck`); an update that clashes is refused, an alias may not equal another type's id or another pack's alias, `GET /v1/visualizations` (types and packs for the caller's tenant, filters `category`, `state`, `shape`), `GET /v1/visualizations/{id}`, `PATCH /v1/visualizations/{id}` (one type) and `PATCH /v1/visualization-packs/{id}` (a whole extension), both `{"enabled": bool}`, admin, `dryRun`, audited (`viz.type.enable|disable`, `viz.pack.enable|disable`). State: `enabled`, `disabled` (`disabledBy` pack or type), `blocked` (blocked or revoked extension, or an id clash). A type built for another contract major is listed with `incompatible` and is not mounted.
- **Persistence**: two tenant overridable config keys, `viz.disabled` (type ids) and `viz.disabled_packs` (extension ids); saved dashboards are never changed. MCP: `listVisualizations`, `getVisualization` (read only) and the two writes (approval required).
- The shell does not receive types in `/v1/boot`: it fetches the list after boot (ADR 0002 section 6), so first paint pays nothing.
- **Shell wiring (G2)**: the shell loader (`shell/viz/loader.ts`) creates the one registry and assigns it to `registry.viz`; `createHostContext` hands each extension its gated facade (`declaredViz` from the manifest). The shell then binds that facade to the host api (`bindVizHost` from `@nebula/ui/viz`) so `VizHost viz={ctx.viz}` can mount and lazily load types; the binding cannot be read back from an extension (R41-01). The three wave 1 packs are `coreExtension: true` with `permissions: ["viz:render"]`: provisioning, `nebula dev` and the harness install them default-on, an admin can switch the pack or any type off.
- **First-party and the in-realm gate (R44-01, S-008)**: until the frame runtime exists a pack's code runs in the shell realm with the person's full session, so every pack that is not first-party is listed `blocked` ("needs sandbox support") whatever it was granted. First-party means all of: manifest `coreExtension: true`, an id in the `nebula.` namespace, and a copy that comes from the operator's own extension directory, from an operator-configured (platform) source, or from a release signed by the compiled-in first-party key (empty in source builds, so there the first two paths apply). A manifest claim alone never counts; tenant uploads and tenant registries never count unless the first-party key signed the package. The operator key `viz.allow_in_realm_packs` (default false, `NEBULA_VIZ_ALLOW_IN_REALM_PACKS`) lets other packs mount for development and tests; the server refuses to start with it on unless `--dev` or test mode is on, and logs a warning when it is. The frame runtime (X32.9) removes the key.
- **Permission `viz:render`**: for a first-party pack the approval text is "Can see the data shown in panels of its types"; for a third-party pack whose extension contributes visualizations and nothing else (the server's `vizOnly` verdict on the extension, `sandboxed` on the pack) it says it runs in a sandboxed frame without the session; for any other third-party extension it says its pages and commands run with your full session. A third-party extension that mixes visualizations with any other contribution has its types blocked (split the pack); the browser never decides this (R49-01). First-party extensions are granted it by default (core provisioning), signed packs by the admin at approval, unsigned and third-party packs never without an explicit grant. A pack without it is listed `blocked`. The facade is advisory, not a hostile-code boundary; the iframe sandbox (X28.10, exact CSP and postMessage contract in ADR 0002 section 10.1) is the stronger one.
- Ownership of a clashing id (content installed before the hook): the first of verified, then earlier installed, then id; the rest are `blocked` with the reason. The enable/disable lists are written under an in-process mutex only; two nodes on one database can lose a concurrent write (audited, last writer wins). A failed audit write is logged as a warning.
- Open edge: the per type usage count needs the Dashboards save path (`Options.Usage`).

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
