# AGENTS.md: start here

Guide for any coding agent (or person) working on Nebula. Read it fully (5 minutes), then your task area in `docs/BACKLOG.md`. If you change architecture, commands or conventions, update this file in the same commit (`tests/unit/agents-doc.test.mjs` fails when a path or npm script named here no longer exists).

## 1. What Nebula is

A lightweight, extension-first rebuild of OpenSearch Dashboards for agentic systems: visualization, analytics, observability and search. The core only runs and manages extensions; features ship as extensions loaded at runtime with no core rebuild. Go backend, TypeScript/Preact frontend, Apache-2.0. Background: `README.md`, `docs/PLAN.md`, `docs/REQUIREMENTS.md`, `docs/DESIGN.md`.

## 2. Architecture in one page

- **Core (Go, `core/server/*`, one binary `cmd/nebula`)**: HTTP API, auth and tenants, extension registry and store, vault, datasources and connectors, query languages, agent gateway, config and flags, WASM host for server-side extension code. Pure Go, no cgo, SQLite per module.
- **Spec-driven API**: `api/openapi.yaml` (OpenAPI 3.1, `/v1`) is the single source of truth. REST routes, scopes (`x-nebula-scope`), MCP tools (`x-nebula-mcp`, served at `/mcp`) and request validation derive from it (`core/server/spec`, `core/server/httpapi`). Contract: `docs/INTERFACES.md`.
- **Modules, not edits to the server**: a feature area plugs in with `httpapi.Module` (`core/server/httpapi/module.go`: handlers by operationId, extra routes, authenticators), registered from an `init()` in its own `cmd/nebula/wire_<area>.go` (`cmd/nebula/modules.go`). Each module gets its own SQLite file via `store.OpenModuleDB`.
- **Shell (`shell/`, TypeScript)**: the small browser host. It boots from `/v1/boot`, builds the chrome (nav, top bar, theme, command palette, agent panel), loads extensions and exposes `window.nebula` (commands and page context, `docs/AUTOMATION.md`). Embedded into the binary through `core/server/shellassets` and served (brotli/gzip negotiation, ETag, cache headers) by `core/server/httpapi/assets.go`; `core/web/shell` holds served shell parts.
- **Extensions (`extensions/<name>/`)**: a manifest `nebula.json` (schema: `schema/extension.manifest.schema.json`), a web bundle rendered into a closed Shadow DOM root, optionally a WASM server part (`server/`, host in `core/server/wasmhost`). They use only `@nebula/sdk` for data, storage and the agent. Install flow: signed pack, admin approval of permissions, revocation (`core/server/extstore`, `core/server/sign`).
- **SDK and UI kit (`packages/sdk`, `packages/ui`)**: `@nebula/sdk` (types plus host implementation; zero runtime deps) and `@nebula/ui` (components and design tokens). Core supplies both to extensions through an import map, so extensions do not bundle the SDK.
- **Seams that make extensions powerful**: datasource types (`connector.Descriptor`, `core/server/connector`; extensions add types via `contributes.datasourceTypes`), query languages (`core/server/query`; `contributes.queryLanguages`), frames (`connector.Frame`, shapes table/timeseries/trace), agent extension points (tools, context providers, renderers, slash commands, side panels), UI commands (`registerCommand`, `agent.registerAction`). Details: `docs/INTERFACES.md` section 2a, `docs/AGENT-EXPERIENCE.md`.
- **Config and flags**: every setting is declared once in code (`config.Key`, `core/server/config`); resolution is default, file, env, flag, tenant override. Reference is generated: `docs/CONFIG.md`. Feature flags: `core/server/flags`, `docs/FLAGS.md`.
- **Credentials**: datasource secrets are envelope encrypted in the vault (`core/server/vault`, `docs/CREDENTIALS.md`), write-only through the API, never in logs, audit or command input.
- **Isolation**: tenant comes from the credential (`tenant.PrincipalFrom(ctx)`), never from the request. Browser isolation is Shadow DOM plus frozen built-ins plus CSP, deliberately not a hostile-code boundary (`docs/ISOLATION.md`).
- **Look and feel**: tokens in `packages/ui/src/styles.css`, swappable themes in `shell/theme/` (`docs/THEMING.md`), the design language (type, spacing, colour roles, motion, density, iconography, principles) in `docs/DESIGN.md`; the critique that drove it in `docs/UX-AUDIT.md` and `docs/UX-COMPARISON.md`. The UX bar is production quality: no proof-of-concept looks. UI work must keep both themes and density modes designed, use the kit classes (never raw `a {}` or unlayered element rules in `shell/shell.css`), and come with a screenshot review (`node scripts/ux-shots.mjs <dir>`) and `tests/ui/ux.spec.mjs` guards. Shell chrome rules (docs/UX-CRITIQUE.md): no bare `<button>` or `<a>` in `shell/views` or `shell/agent` (give it a kit class: `<Button>`, `nb-link-quiet`, `nb-link`, `nb-iconbtn`; `tests/unit/shell-kit-lint.test.mjs` fails otherwise); navigation has two groups, Apps and Workspace (anything with section Admin, Administration or Settings lands in Workspace, see `sectionOf` in `shell/app.ts`), Account (My extensions) sits with the user at the sidebar foot, one "Extensions" destination (`/admin/extensions`; Settings has no Extensions tab); palette rows use a short title, a human `hint` (a section, never a command id or a path) and put ids in `tip` (tooltip); the agent panel lists what the model receives as one entry per key of the object `buildContext` sends (`buildContextParts` in `shell/agent/context.ts`; the contract test in `tests/unit/agent.test.mjs` fails if they differ), each with its real JSON and size; extension snapshots (`ctx.agent.publishContext(key, snapshot, { sensitive })`) and context providers (`sensitive`) are page data: sensitive by default, withheld until the person turns on "Send page data" for the conversation (off by default, reset by New chat), `sensitive: false` is honoured only when the reviewed manifest declares the key in `contributes.agent.contexts` (or the provider in `contextProviders`) with `sensitive: false`, otherwise it is ignored (R30-01); use it only for ids, counts and flags; secret-like fields are always masked; give an extension nav item a distinct kit icon (`database`, `chart-line`, `layout-grid`, `flask`, `compass`, `search`, `clock`, `layers`).

## 3. Repo map

| Path | Purpose |
|---|---|
| `cmd/nebula` | The binary: `serve`, `dev`, `ext`, `config`, `keys`, `provision`, `migrate`, `healthcheck`; `wire_*.go` register modules |
| `core/server/semver`, `core/server/extdeps` | npm-style range matcher (twin: `packages/sdk/src/semver.ts`, shared cases `tests/unit/fixtures/semver-cases.json`); the dependency resolver (`resolver.go`, pure), its tenant-aware service (`service.go`, `sources.go`) and the HTTP module (`depsapi/`). `docs/EXTENSION-POINTS.md` |
| `core/provision` | Client side of `nebula provision` (declarative extensions and data sources over the public API, `docs/PROVISIONING.md`) |
| `cmd/nebula-bench`, `cmd/nebula-devdata` | Load driver; dev data seeder (uses `core/sampledata`) |
| `core/server/<pkg>` | Backend packages (httpapi, auth, tenant, vault, datasource, connector, query, agent, extensions, extstore, config, flags, wasmhost, hygiene, testmode, ...) |
| `core/migrate` | Migration engine and extension points (`docs/MIGRATION.md`): record model, `Source`/`Sink`/`Translator`/`DashboardImporter`, registry, engine, checkpoints, verify; `sources/<name>`, `sinks/<name>` (one package each, import only `core/migrate`), `builtin` registers them; `translate` (query translators: spl, dsl, promql, clickhouse; `all` registers them) and `dashboards` (Grafana, OpenSearch Dashboards, Splunk importers) are M9.3/M9.4, see `docs/MIGRATION-QUERIES.md` |
| `core/server/migratesvc` | Server side of the `nebula.migrate` extension (M9.6, `docs/MIGRATION.md` section 9): per tenant job records, plan, run, pause, cancel, verify, report, query and dashboard import; credentials only from datasources or the vault (R21-01), netguard, audit, redaction; `wire_xmigrate.go` |
| `core/sampledata` | Deterministic OTel demo data generator, `Sink` interface and sinks (OpenSearch, ClickHouse, Prometheus), shared by `cmd/nebula-devdata` and `core/server/sampledata` (`docs/SAMPLE-DATA.md`) |
| `cmd/nebula-bench`, `cmd/nebula-devdata` | Load driver; dev data seeder |
| `core/server/<pkg>` | Backend packages (httpapi, auth, tenant, vault, datasource, connector, query, agent, extensions, extstore, extsrc, config, flags, wasmhost, hygiene, testmode, ...) |
| `core/migrate` | Migration engine and extension points (`docs/MIGRATION.md`): record model, `Source`/`Sink`/`Translator`/`DashboardImporter`, registry, engine, checkpoints, verify; `sources/<name>`, `sinks/<name>` (one package each, import only `core/migrate`), `builtin` registers them; `translate` and `dashboards` belong to M9.3/M9.4 |
| `core/dev` | `nebula dev` supervisor, build graph, hot swap client |
| `api/openapi.yaml` | The API contract (areas marked `# >>> paths:<area>`, `# >>> schemas:<area>`) |
| `schema/` | Extension manifest JSON Schema |
| `shell/` | Browser shell: `app.ts`, `boot.js` (freezes built-ins), `agent/`, `automation/`, `theme/`, `fonts/` (bundled Inter, OFL), `views/` (admin, mine, `home.tsx` Home, `settings.tsx` for `/settings`; data source management is not here, it is the required core extension `extensions/datasources`) |
| `packages/sdk`, `packages/ui`, `packages/testkit` | `@nebula/sdk`, `@nebula/ui` (kit; `@nebula/ui/palette` is the separate entry of the command palette v2 (fuzzy search, sections, recents, input forms from command schemas), loaded by the shell's lazy agent chunk; `@nebula/ui/data` is the data-page entry (DataToolbar, RangePicker, Segmented, ChartPanel, Workbench with a resizable sidebar, ErrorState with retry, Chips, KeyHint, RowMenu (quiet row actions, danger items last) and StatusDot (dot plus words); the main entry also has `Checkbox` and `Radio` drawn by the kit, never native controls; used by Explorer, Metrics and Trace; `tests/ui/data-ux.spec.mjs` guards it; in-app pivots between logs, metrics and traces use `markPivot`/`takePivot` in `extensions/_shared/src/links.ts`, so a pasted link never runs a query); `@nebula/ui/charts` is a separate lazy entry with TimeSeries, BarChart, StatPanel, FrameTable, Heatmap, FrameViz, `docs/CHARTS.md`), `@nebula/testkit` (extension test kit: start a server, install, log in per role, open the extension, scripted model, conformance checks; `nebula ext test`) |
| `shell/` | Browser shell: `app.ts` (nav grouping in `sectionOf`), `boot.js` (freezes built-ins), `agent/`, `automation/`, `theme/`, `fonts/` (bundled Inter, OFL), `views/` (admin, mine, `home.tsx` Home, `settings.tsx` for `/settings`; data source management is not here, it is the required core extension `extensions/datasources`) |
| `packages/sdk`, `packages/ui`, `packages/testkit` | `@nebula/sdk`, `@nebula/ui` (kit; `@nebula/ui/palette` is the separate entry of the command palette v2 (fuzzy search, sections, recents, input forms from command schemas), loaded by the shell's lazy agent chunk; `@nebula/ui/data` is the data-page entry (DataToolbar, RangePicker, Segmented, ChartPanel, Workbench with a resizable sidebar, ErrorState with retry, Chips, KeyHint; used by Explorer, Metrics and Trace; `tests/ui/data-ux.spec.mjs` guards it; in-app pivots between logs, metrics and traces use `markPivot`/`takePivot` in `extensions/_shared/src/links.ts`, so a pasted link never runs a query); `@nebula/ui/charts` is a separate lazy entry with TimeSeries, BarChart, StatPanel, FrameTable, Heatmap, FrameViz, `docs/CHARTS.md`), `@nebula/testkit` (extension test kit: start a server, install, log in per role, open the extension, scripted model, conformance checks; `nebula ext test`) |
| `packages/sdk`, `packages/ui`, `packages/testkit` | `@nebula/sdk`, `@nebula/ui` (kit; `@nebula/ui/palette` is the separate entry of the command palette v2 (fuzzy search, sections, recents, input forms from command schemas), loaded by the shell's lazy agent chunk; `@nebula/ui/data` is the data-page entry (DataToolbar, RangePicker, Segmented, ChartPanel, Workbench with a resizable sidebar, ErrorState with retry, Chips, KeyHint; used by Explorer, Metrics and Trace; `tests/ui/data-ux.spec.mjs` guards it; in-app pivots between logs, metrics and traces use `markPivot`/`takePivot` in `extensions/_shared/src/links.ts`, so a pasted link never runs a query; `markPivot(link)` binds the mark to the exact destination and every arrival consumes it; a `DataToolbar` with a `summary` folds its options behind a Filters button under 640 px, mark the one group that stays with `primary`; `SidePanel` can fold; user-facing text goes through `extensions/_shared/src/plain.ts`); `@nebula/ui/charts` is a separate lazy entry with TimeSeries, BarChart, StatPanel, FrameTable, Heatmap, FrameViz, `docs/CHARTS.md`), `@nebula/testkit` (extension test kit: start a server, install, log in per role, open the extension, scripted model, conformance checks; `nebula ext test`) |
| `extensions/` | `hello-ext` (sample plus WASM), `explore` (developer sample at `/examples/explore`, not in the default set; `explorer` is the one Explore experience and redirects `/explore`), `dashboards`, `search`, `agent-sample`, `explorer` (log search), `trace` (trace search and waterfall), `metrics` (PromQL, `docs/METRICS.md`), `points-owner` + `points-contributor` (sample extension-point pair with a dependency), `migrate` (`nebula.migrate`: the migration wizard UI, owner of the four `migration.*` points, `docs/MIGRATION.md`), `migrate-adapters` (manifest only: contributes the reference sources, targets, translators and importers to those points; `core/server/migratesvc/manifest_test.go` keeps it equal to the Go registry), `sample-data` (admin: install OTel example data into a datasource, `docs/SAMPLE-DATA.md`), `_shared` (shared viz code and the PPL scanner `ppl.ts`) |
| `extensions/` | `hello-ext` (sample plus WASM), `explore` (developer sample at `/examples/explore`, not in the default set; `explorer` is the one Explore experience and redirects `/explore`), `dashboards`, `search`, `agent-sample`, `explorer` (log search), `trace` (trace search and waterfall), `metrics` (PromQL, `docs/METRICS.md`), `datasources` (`nebula.datasources`, data source management: a required core extension, manifest `coreExtension: true`, see `docs/PROVISIONING.md`), `_shared` (shared viz code and the PPL scanner `ppl.ts`) |
| `scripts/` | `build.mjs` (shell and extension builds), `ci/` (report tooling), `devdata.sh`, `record-size.sh`, `ux-shots.mjs` (screenshots of every screen in both themes and three widths against the real binary and fake data), `ux-compare-grafana.mjs` (comparison screenshots of a local Grafana, `docs/UX-COMPARISON.md`) |
| `tests/` | `contract`, `unit`, `ext`, `views`, `e2e` (node:test with the real binary), `ui` (Playwright specs), `vanilla` (core with no extensions), `harness` (Playwright fixtures), `perf` |
| `deploy/`, `Dockerfile`, `docker-compose.yml`, `Makefile` | Packaging and hosting |
| `docs/` | Design and operating docs; `docs/BACKLOG.md` is the work queue |

## 4. Commands (all run from the repo root)

Setup: `npm install` (Go 1.27 and Node needed). In a fresh worktree you may symlink `node_modules` from the main checkout.

| Goal | Command |
|---|---|
| Everything CI runs | `npm test` |
| Contract (OpenAPI, manifests, SDK types) | `npm run test:contract` |
| Type check all TS | `npm run typecheck` |
| Node unit tests | `npm run test:unit` (one file: `node --test tests/unit/theme.test.mjs`) |
| UI kit tests | `npm run test:ui` |
| Views (shell screens) | `npm run test:views` |
| Go (gofmt, vet, race) | `npm run test:go`; one package: `go test ./core/server/vault` |
| Shell e2e (node:test, real binary) | `npm run test:e2e` |
| Vanilla Nebula, no extensions (Playwright, guard) | `npm run test:vanilla` |
| Test one extension (conformance set) | `npm run ext:test -- extensions/<dir>` or `nebula ext test <dir>` (`packages/testkit`, `docs/TESTING.md`) |
| Test counts per layer | `npm run test:inventory` |
| UX screenshots for review (`docs/UX-AUDIT.md`) | `node scripts/ux-shots.mjs /tmp/shots [scene,...] [--widths=1440,390] [--themes=light]` (needs `bin/nebula`; `npm run build` first) |
| Browser UI tests (Playwright) | `npm run test:ui:e2e`; one file `npm run test:ui:e2e -- tests/ui/auth.spec.mjs`; update snapshots `npm run test:ui:e2e:update` |
| Build shell | `npm run build:shell` |
| Build extensions | `npm run build:ext` |
| Build everything and the binary | `npm run build` (writes `bin/nebula`) |
| Dev server with hot reload | `go run ./cmd/nebula dev` (defaults to loopback 127.0.0.1:8300, well-known dev tokens) |
| Run the server | `bin/nebula serve --help` for flags; `bin/nebula config keys` lists settings |
| Install and approve extensions after a deploy | `bin/nebula provision --url <base> --token-file <file> --file provision.yaml [--dry-run]` (`docs/PROVISIONING.md`) |
| Regenerate `docs/CONFIG.md` | `go test ./cmd/nebula -run TestConfigDocsUpToDate -update-docs` |
| Dev data stack (OpenSearch, Prometheus, ClickHouse in containers, loopback) | `npm run devdata:up`, `devdata:seed`, `devdata:status`, `devdata:down`; integration tests `npm run test:devdata` (`docs/DEVDATA.md`) |
| Migrate telemetry into OTel (ClickHouse, OpenSearch, Prometheus, Splunk sources) | `nebula migrate plan\|run\|resume\|verify -f job.yaml`, `nebula migrate types`; live tests `NEBULA_DEVDATA=1 go test ./core/migrate/builtin` (`docs/MIGRATION.md`) |
| Migrate from the UI or API (admin): `/migrate` page, `/v1/migrate/*`, commands `ext.nebula.migrate.*`; a job from a tenant or the API never has env or file secret references or a checkpoint path (`migrate.Job.Origin`, `CheckOrigin`; tests `TestR2101*`); UI e2e `npx playwright test -c tests/harness/playwright.config.mjs tests/ui/migrate.spec.mjs` (fake OpenSearch `tests/harness/fakemigrate.mjs`), views `NEBULA_VIEWS_ONLY=migrate node tests/views/run.mjs` |
| Translate queries or import dashboards (Splunk, Grafana, OpenSearch Dashboards) | `nebula migrate queries translate --from spl --to ppl --file q`, `nebula migrate dashboards import --from grafana --file d.json --out out.json`; live tests `NEBULA_DEVDATA=1 go test ./core/migrate/translate/all ./core/migrate/dashboards/all -run Live` (`docs/MIGRATION-QUERIES.md`) |
| Size report (homepage critical path, bundles, binary) | `npm run size`; record to history `npm run size:record` (`docs/PERF.md`) |
| Perf and load smoke | `npm run perf:smoke`; Go benchmarks `npm run bench` |
| Status overview | `npm run status` |

Playwright UI tests start their own `nebula` on an ephemeral loopback port with `NEBULA_TEST_MODE=1`. See `docs/TESTING.md` (roles, `asRole`, `a11y`, error gate, remote targets via `BASE_URL`).

## 5. Workflow

1. Pick the first matching unchecked item in `docs/BACKLOG.md`. Do not edit the backlog unless you are the coordinator; report what you did instead.
2. Work in your own git worktree and branch. Never touch another checkout, and never kill or restart a process you did not start.
3. Put new code in new files and packages; use the seams above rather than editing shared files.
4. Small, green commits. Never commit when `npm test` is red. Merge `main` into your branch before the final run and fix what breaks. Commit message: `<TASK-ID> short summary`, then the co-author trailer your tooling requires.
5. Merge early and often; a change is not done until its contract, tests and docs are in the same commit.
6. Final report: what was built, files, how it is tested, what is left, contract changes others must know, branch and commit hash.
7. Publish rules: the public repository gets code and generic docs only. Environment specific detail (hosts, accounts, paths, deploy steps for a particular machine) stays in private notes outside the repo; `docs/HOSTING.md` uses placeholders. Do not push or release unless asked.
8. Decisions: record them where the reader will look (the design doc of the area, a comment with the reason next to a budget or a disabled rule). Open questions for the maintainer go in your final report, with the default you chose.

## 6. Conventions and the "must not" list

- Go: `gofmt` clean, `go vet` clean, no new dependencies without need (pure Go, run `go mod tidy`). Errors use `core/server/apierr` with a stable code and a hint.
- TypeScript: strict, no `any` escape hatches in public SDK types. Extensions render only into their shadow root.
- Every new operation needs `x-nebula-scope`, `x-nebula-mcp` where an agent should call it, `Idempotency-Key` and `dryRun` on writes.
- **No internal hostnames, account ids, home paths, personal names or secrets in tracked files.** `core/server/hygiene` scans the repo in `go test`; keep it green. Use placeholders (`<public-host>`, `/path/to/...`) and `123456789012` style example ids.
- **Never bypass scope checks** or take the tenant from request input. Add a cross-tenant negative test for anything stored.
- **Secrets never appear** in command input, the page context, logs, audit records, API responses or test output. Automation cannot set credentials (`secrets_not_allowed`).
- **Keep shadow roots closed and the CSP strict** (`core/server/httpapi/shell.go`, `shell/boot.js`). Do not add inline script, remote origins or global patching of built-ins.
- **Public API changes go through `api/openapi.yaml` first**, then code. Config changes regenerate `docs/CONFIG.md`. Within `/v1` only add (optional fields, endpoints, enum values).
- Connectors must go through the operator-controlled network guard (SSRF); loopback is refused by default.
- Tests bind only `127.0.0.1` on ephemeral ports, use `httptest` fakes, never call real third-party services.
- Do not copy or paste OpenSearch Dashboards code; learn from behaviour (`docs/REFERENCES.md`).

## 7. How to add things

- **An extension**: copy `extensions/hello-ext` (or `extensions/explorer` for a larger one). Write `nebula.json` (valid against the schema; `npm run test:contract` validates every `extensions/*/nebula.json`), `web/src/index.ts` with `defineExtension`, a `tsconfig.json` extending `tsconfig.ext.json`. Add it to the `typecheck` and `build:ext` scripts in `package.json`, and a size budget in `tests/ext/size.test.mjs`. The dev graph discovers extensions on its own. Pack with `nebula ext pack <dir>` (`nebula ext keygen`, `verify`). Request the fewest permissions. Add it to `EXTENSIONS` in `tests/ext/conformance.test.mjs` (the kit's conformance set: manifest, isolation, a11y, commands, no secrets, uninstall cleanup) and run `npm run ext:test -- extensions/<dir>` while you work. Core and the shell must never name an extension id (`tests/vanilla/guard.test.mjs`).
- **A dependency or an extension point** (`docs/EXTENSION-POINTS.md`): declare `dependencies[]` in `nebula.json` (`id`, `range`, `api`, `points`, `optional`); an owner declares `provides.points[]` with a JSON Schema and a version, a contributor lists objects under `contributes.points.<pointId>` and may call `ctx.points.contribute`. Install, enable, disable, uninstall and update go through `extdeps` (plan with `POST /v1/extensions/plan`, confirm token for installs with dependencies and for cascades). Never resolve a dependency by id alone: sources carry trust and digest (R17). Limits are the `extensions.deps.*` config keys.
- **An extension**: copy `extensions/hello-ext` (or `extensions/explorer` for a larger one). Write `nebula.json` (valid against the schema; `npm run test:contract` validates every `extensions/*/nebula.json`), `web/src/index.ts` with `defineExtension`, a `tsconfig.json` extending `tsconfig.ext.json`. Add it to the `typecheck` and `build:ext` scripts in `package.json`, and a size budget in `tests/ext/size.test.mjs`. The dev graph discovers extensions on its own. Pack with `nebula ext pack <dir>` (`nebula ext keygen`, `verify`). Request the fewest permissions. Add it to `EXTENSIONS` in `tests/ext/conformance.test.mjs` (the kit's conformance set: manifest, isolation, a11y, commands, no secrets, uninstall cleanup) and run `npm run ext:test -- extensions/<dir>` while you work. Core and the shell must never name an extension id (`tests/vanilla/guard.test.mjs`). A first-party extension that every deployment needs sets `"coreExtension": true` in its manifest: `nebula provision`, `nebula dev` and the Playwright harness (`installCoreExtensions` in `tests/harness/server.mjs`) install it default-on, the vanilla suite does not. Extension commands (`ext.<id>.<name>`) never take credentials; a credential is typed by a person into a redacted form (`extensions/datasources` is the model).
- **Datasource connection health**: `core/server/datasource/health.go` keeps a per datasource record (in memory) refreshed by a rate limited background probe (`datasource.health_*` config keys: interval 5m, 0 = off; failures back off from a 15 minute floor; global and per-tenant concurrency caps; metered types, `connector.Metered`, are skipped unless listed in `datasource.health_metered_types`). Pages read `GET /v1/datasources/health` (no backend call, no audit); an admin's explicit refresh is `POST /v1/datasources/health/refresh` (one per tenant per `datasource.health_refresh_min_interval`). Never make a page call `POST /v1/datasources/{id}/test` on load. A connector that bills per call should implement `MeteredBackend() bool`.
- **A page in an extension (X22)**: build it from the kit, not from bare forms: `PageHeader` (title, one sentence, primary action), `DataToolbar`/`Card` for controls, `EmptyState` with a starter action for the empty case (never just a grey sentence), `Skeleton` while loading, `ErrorState` with Try again when a load fails, `Checkbox`/`Radio`/`Switch` for choices, `RowMenu` for per row actions (Delete is a danger item that opens a confirm dialog), `StatusDot` for health (never a pill on every row), `RangePicker` for time (the old `TimeRangePicker` in `extensions/_shared/src/timerange.tsx` stays only for the developer sample `explore`). No `max-width` of its own: the shell sets the content width. Test it with a views spec (`tests/views/lagging.spec.tsx` is the pattern: a fake `ExtensionContext`, states and starter actions) and check 390 px; screenshots: `NEBULA_BIN=<bin> node scripts/ux-shots.mjs /tmp/shots dashboards,search,datasources,sample-data`. Data sources shows health from `GET /v1/datasources/health` (`extensions/datasources/web/src/health.ts`; the page never probes, its Test button does); Sample data is a four step page (where, datasets, preview, install) with a sticky action bar and a success state linking to Explorer, Metrics and Traces.
- **A palette (command bar) feature**: extension actions that are not `safe` ask through the shell confirm dialog before running (`shell/agent/palette-actions.ts`); string form fields that look secret (`format: password`, `writeOnly`, credential-like names) are masked and cleared after the run (`fieldsFromSchema` in `packages/ui/src/palette.tsx`); the recents list is `shell/recent.ts` (scoped by tenant and user, cleared on sign out). The allowlist rule for provider base URLs and MCP servers (`hostAllowed` in `core/server/agent/resolver.go`): a bare host allows the default port of the scheme only, `host:port` exactly that port.
- **A datasource type**: built in, implement `connector.Connector` and register it from `init()` in `core/server/connector` (see an existing one and `docs/INTERFACES.md` 2a). From an extension, declare `contributes.datasourceTypes[]` with config and credential JSON Schemas (`core/server/datasource/exttypes.go`). Credentials always live in the vault.
- **An extension source or package store type**: implement `extsrc.Source` / `extsrc.PackageStore` in `core/server/extsrc`, register from `init()` with `RegisterSourceType` / `RegisterStoreType` (JSON Schema settings, credentials only as `credentialsRef`), and run `conformance.RunSource` / `RunStore` in its test (`docs/EXTENSION-SOURCES.md`). Install, update, rollback and Settings code must only use the interfaces.
- **A migration source or sink**: new package `core/migrate/sources/<name>` or `sinks/<name>` importing only `core/migrate` (HTTP only through `Params.HTTP`, secrets only through `Params.Secret`, deterministic record IDs, scrub secrets from errors with `migrate.Scrub`), a `Type(owner)` function with its `Descriptor`, register it in `core/migrate/builtin`, add fake server tests and update the mapping tables in `docs/MIGRATION.md`. Interfaces are extension points owned by the `nebula.migrate` extension (ADR 0001).
- **A query language**: implement `query.Language` (Validate, Normalize, Complete, Explain) in `core/server/query` and register in `init()` as `ppl.go` does; or declare `contributes.queryLanguages[]` in a manifest for keyword-level support. Name it in the datasource type's `queryLanguages`.
- **An API operation**: add the path and schemas at your area marker in `api/openapi.yaml`; add the handler to your `httpapi.Module.Handlers` by operationId; remove it from `httpapi.Planned` if listed. Run `npm run test:contract` and the Go tests (the server refuses to start with an operation that has no handler).
- **Agent model providers**: adapters, per tenant resolver (vault key, base URL allowlist, retries, cost guard) are in `core/server/agent`; operator view in `docs/AGENT-EXPERIENCE.md` (Model providers). Provider keys are only ever vault secrets named `agent/...` or the operator's key file, never config values.
- **API tokens**: `core/server/auth/service.go` (mint, rotate, revoke, last used, audit, limits), spec `/v1/tokens`, Settings tab `shell/views/tokens.tsx` (lazy chunk); rules and CLI use in `docs/PROVISIONING.md`.
- **A config key or flag**: declare a `config.Key` (type, default, description, `Env`, `Secret`, `Tenant`, `Hot`) in your `wire_<area>.go` (example `cmd/nebula/wire_ui.go`), then regenerate `docs/CONFIG.md` (command in section 4). Feature flags: `Service.Declare(flags.Def{...})` (`docs/FLAGS.md`).
- **A UI command**: register through the SDK (`registerCommand`, or `agent.registerAction` with a JSON schema; mark `safe` only when read-only). It then appears as `ext.<extension-id>.<name>` in `window.nebula.commands`. Core commands live in `shell/automation/`. Keep DOM semantic (roles, labels, `data-testid`). See `docs/AUTOMATION.md`.
- **A theme**: copy `shell/theme/paper.css` to `shell/theme/<id>.css`, keep the structure, define every token, run `node --test tests/unit/theme.test.mjs` (contrast is checked), then `npm run build:shell` (`docs/THEMING.md`).

## 8. Testing expectations

- Tests are real: no assert-true tests. Every guard has a negative test (the forbidden thing is refused, the other tenant sees nothing).
- Mutation check: for each important guard, break it, watch the test fail, restore. Mention it in the commit or report.
- Accessibility: UI changes get `a11y(page)` (axe, serious and critical fail) in a Playwright spec, light and dark. Keep contrast tokens passing (`packages/ui/scripts/contrast.mjs`).
- Size budgets (`tests/ext/size.test.mjs`, `tests/views/size.test.mjs`, `tests/perf/budgets.json`): when you must raise one, raise it in the same commit and put the measured numbers and the reason in a comment next to it. Record sizes with `npm run size:record`.
- No flaky tests: fix or delete. Visual baselines change only on purpose, with the PNG diff reviewed.
- Parity: dev and release builds must produce the same artifacts (`core/dev/parity_test.go`).

## 9. Security review checklist (before you hand over)

1. Does any new input reach a query, path, URL or command unvalidated? Validate against the schema.
2. Is the tenant taken from `tenant.PrincipalFrom(ctx)`? Is there a cross-tenant test?
3. Does the operation declare the right scope, and does the handler (not only the client) enforce it?
4. Can a secret end up in a log line, audit event, error message, response, test snapshot or the page context?
5. Does outbound network access go through the connector guard? Any new origin is a CSP and policy change: justify it.
6. Does new browser code keep the shadow root closed, avoid `innerHTML` with data, and avoid reading global state it should not?
7. Do extension permissions stay minimal and enforced in the WASM host or API?
8. Is destructive behaviour behind confirmation and audited?
9. Run the hygiene scan (`go test ./core/server/hygiene`).

## 10. Where to look and where to record

| Need | Doc |
|---|---|
| Agent task brief and rules | `docs/AGENT-BRIEF.md` |
| Plan, requirements, backlog | `docs/PLAN.md`, `docs/REQUIREMENTS.md`, `docs/BACKLOG.md` |
| Public contracts | `docs/INTERFACES.md`, `api/openapi.yaml`, `schema/extension.manifest.schema.json` |
| Config and flags | `docs/CONFIG.md` (generated), `docs/FLAGS.md` |
| Tests, CI, perf | `docs/TESTING.md`, `docs/DEV-AND-TEST.md`, `docs/CI.md`, `docs/PERF.md` |
| UI and automation | `docs/DESIGN.md`, `docs/THEMING.md`, `docs/CHARTS.md`, `docs/AUTOMATION.md`, `docs/AGENT-EXPERIENCE.md`, `docs/EXPLORER.md`, `docs/TRACE.md` |
| Security | `docs/ISOLATION.md`, `docs/CREDENTIALS.md` |
| Migration to OpenTelemetry | `docs/MIGRATION.md` |
| Query translation and dashboard import | `docs/MIGRATION-QUERIES.md` |
| Provisioning after deploy | `docs/PROVISIONING.md`, `deploy/provision.example.yaml` |
| Hosting and data stack | `docs/HOSTING.md`, `docs/AWS.md`, `docs/DEVDATA.md`, `docs/SAMPLE-DATA.md` |
| Provisioning after deploy (and required core extensions) | `docs/PROVISIONING.md`, `deploy/provision.example.yaml` |
| Hosting and data stack | `docs/HOSTING.md`, `docs/AWS.md`, `docs/DEVDATA.md` |
| OpenSearch Dashboards study | `docs/REFERENCES.md`, `docs/DESIGN-OPTIONS.md` |
