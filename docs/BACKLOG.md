# Nebula backlog

Single source of truth for remaining work. The heartbeat (see bottom) reads this file, picks the first unchecked task in priority order and continues. Update it in the same commit as the work.

Legend: `[x]` done, `[~]` in progress, `[ ]` todo, `[!]` blocked (reason on the line).

## Working rules
1. Tests first or alongside. `npm test` (contract and Go) must be green before every commit.
2. One task per commit where possible. Commit message names the task id.
3. New work discovered while doing a task goes into this file at once, with an id.
4. Public contracts (`api/openapi.yaml`, `schema/`, `packages/sdk`) change first, then code is generated or written against them.
5. Questions for the user go to "Needs user" and do not block: pick a documented default and continue.

## M0 Scaffold and contracts
- [x] M0.1 Repo, plan, requirements, interfaces, dev/test design
- [x] M0.2 Manifest schema, OpenAPI v1 draft, SDK types, contract tests

## M1 Go server
- [x] M1.1 Go installed, module, openapi and schema embedded
- [x] M1.2 apierr, tenant context, tenant-scoped memory store, manifest loader and catalog
- [x] M1.3 spec package: parse OpenAPI into operations, inline `$ref`s, derive MCP input schemas
- [x] M1.4 extensions service: install, policy, per-user enable, store search, boot payload
- [x] M1.5 httpapi: routes generated from the spec, auth (bearer tokens), scope checks, request validation, error shape, dryRun, idempotency
- [x] M1.6 MCP server at `/mcp` generated from `x-nebula-mcp` ops (JSON-RPC: initialize, tools/list, tools/call), approval gate
- [x] M1.7 Discovery: `/openapi.json`, `/llms.txt`, extension asset serving (`/ext/...`), placeholder shell page
- [x] M1.8 `cmd/nebula` (serve, flags, token file, dev tokens), base path support
- [x] M1.9 Tests: spec/handler coverage, lifecycle, tenant isolation, MCP parity with REST, path traversal; add `go test` to `npm test`
- [x] M1.10 SQLite store (tenant-scoped, migrations, newer-schema guard) behind the same interface; shared conformance suite `store/storetest`; `--db` flag

## HOST Test site under host-app (user request)
Design (verified 2026-12-26): public URL is behind an AWS ALB with OIDC auth (unauthenticated requests get 302 to the IdP). The ALB adds `x-amzn-oidc-identity` / `x-amzn-oidc-data` to authenticated requests. host-app (port 8200, no MM_TOKEN, not in git) has no auth of its own. Plan: add a proxy route in host-app that only forwards requests carrying `x-amzn-oidc-identity`, adds a shared secret + `X-Forwarded-User`, and sends them to nebula on 127.0.0.1:8210. Nebula in proxy-auth mode trusts only requests with the right secret. Assumption to flag to the user: port 8200 is reachable only from the ALB (security group not verifiable from here), and the ALB listener rule must route `/host-app/nebula/*` to this host.
- [x] H1 Trusted-proxy auth mode in nebula (loopback only, shared secret header, identity from gateway header, `NEBULA_ADMINS` allowlist; everyone admin only if unset, with a loud warning)
- [x] H2 Base path `/host-app/nebula` (accept with or without prefix; generated URLs include it)
- [x] H3 Reverse-proxy route inside host-app (`app/nebula_proxy.py`), tested in-process. LIVE: host-app restarted on 2026-12-26 with the user's go-ahead; verified on localhost:8200
- [x] H4 Nebula runs as a systemd service `nebula` (user approved 2026-12-26): unit and env file are host-local (outside git), restart with `sudo systemctl restart nebula`; template stays in deploy/nebula.service.template
- [x] H6 GATE before M4/M5: restrict admin to an allowlist and switch the hosted site to real login (M3); no vault or WASM upload on the open test tenant Done: empty --admins now means nobody is admin (proxy mode). Todo: switch the hosted site to real login (--auth) and set admins Capability merged (M3.5: proxy identity mapped to stored users, admins allowlist). Todo: switch the running test site to --auth after the login screens land DONE 2026-12-26: test site now runs with --auth plus proxy identity, admins allowlist set
- [x] H5 docs/HOSTING.md
- [x] H7 Verify ALB `x-amzn-oidc-data` JWT in nebula (stdlib ecdsa, pinned signer ARN `--alb-signer`, forwarded user must match the signed subject); mutation-tested. User confirmed (2026-12-26) port 8200 is reachable only from the ALB, so header forgery is not exposed; the ARN is now optional defence in depth (low priority)

## M1c Configuration, values and feature flags (user request 2026-12-26: early milestone, no hard-coded internal details anywhere)
- [x] M1c.1 Config system: typed schema registry, layered sources (defaults < file < env < flags < per-tenant override), validation, redaction of secrets, hot reload where safe, `nebula config show|validate`
- [x] M1c.2 Feature flags: boolean/variant flags with tenant, role, user and percentage targeting, kill switch, defaults from config, evaluation API for core, extensions and the UI shell
- [x] M1c.3 API and agent surface: `/v1/config` and `/v1/flags` in the spec (admin scope, MCP tools, audit), change history
- [x] M1c.4 Hygiene: scan that fails the build on hard-coded hostnames, account ids, absolute home paths, internal URLs; move existing ones (deploy unit, docs, defaults) into config/examples
- [x] M1c.5 Docs: `docs/CONFIG.md` listing every key, env var, default and who may change it
- [x] M1c.6 Migrate vault, datasource, agent, auth, wasm serve flags into the config registry; expose the flags service to modules via ServeEnv

## M1a Dev server
- [x] M1a.1 Build graph (`core/dev/graph`): targets with globs and `!` exclusions, deps/cycle validation, change classification (direct / affected / ignored / unmatched), content hashing, early cutoff, `Run` with failure isolation; default graph for this repo discovers extensions; test that every file in the repo is claimed by a target or an ignore rule; mutation-tested
- [x] M1a.2 `nebula dev` supervisor (`core/dev`, `cmd/nebula/dev.go`): polling watcher with debounce, graph-driven minimal rebuild, blue/green server restart behind a proxy (old server keeps serving if the build or the new server fails), reactions (restart / hot-swap / reload / refresh-boot), real `go build` executor, real-process launcher; mutation-tested; frontend and WASM builders are reported as skipped until M2/M5
- [x] M1a.3 Dev events stream and browser overlay for build errors. Done: `/__dev/events` (SSE, replays current errors to late pages), `/__dev/status`, escaped 'building' error page with auto-retry. Todo: in-page overlay and hot-swap client (needs the shell, M2)
- [x] M1a.4 Parity test: same artifact layout as dist

## M1b Extension store backend
- [x] M1b.1 Registry client (static index.json over HTTP/S3/file), search (merged; catalog hot-load of registry installs is still todo, see M1b.6)
- [x] M1b.2 Package format `.nebulaext`, hashes, pack and verify commands
- [x] M1b.3 Signature verification (minisign), trusted publisher keys, allowUnsigned policy
- [x] M1b.4 Update flow with pending permissions, rollback, revocation list
- [x] M1b.5 Audit log
- [x] M1b.6 Hot-load registry-installed extensions into the runtime catalog (today only visible after restart), per-tenant enabled check on `/v1/x`, audit rows for revocations of non-registry installs

## M2 Shell
- [x] M2.1 Shell build (esbuild), embedded into the Go binary
- [x] M2.2 Boot, import map, extension loader, Shadow DOM sandbox, routes and nav
- [x] M2.3 Real `@nebula/sdk` runtime and `@nebula/ui` (shadcn components, tokens)
- [x] M2.4 hello-ext built and loaded without rebuilding core (the proof)
- [x] M2.5 Isolation tests (CSS leak, DOM access) in a real browser Done: CSS leak and shadow-DOM isolation e2e in headless Chromium (tests/e2e/shell.test.mjs). Todo: review for more attack cases, run against remote BASE_URL
- [x] M2.6 Shell screens for login/setup, extension store (M2c), agent chat (M2b.2/3) using @nebula/ui
- [ ] M2.7 Audit rows for local installExtension, setMyExtensionEnabled and policy changes; searchStore over registries

## M2c Store UI
- [x] M2c.1 Admin: browse, install, review permissions, approve, policy, uninstall Gaps: local installs are not in the audit log yet (only registry ops); searchStore lists only the local catalog
- [x] M2c.2 User: approved list, enable and disable

## M2d Test harness
- [x] M2d.1 Playwright config, headless, `BASE_URL` for local or remote, install browsers
- [x] M2d.2 Auth fixtures per role and tenant, test-login endpoint behind `NEBULA_TEST_MODE`
- [x] M2d.3 Mock OIDC provider
- [x] M2d.4 Accessibility and visual checks, console-error gate
- [x] M2d.5 OpenTelemetry in server and browser, devtools extension, trace links in test failures (harness merged; this one: OpenTelemetry in server and browser, devtools extension, trace links in test failures)

## M2b Agent experience
- [x] M2b.1 Agent gateway: sessions, SSE event stream, model provider interface, scripted fake provider
- [x] M2b.2 Shell agent panel, command palette, view context, frontend actions
- [x] M2b.3 Generative UI catalog, approvals with diff
- [~] M2b.4 Provider adapters (Anthropic, OpenAI-compatible), keys from the vault Done: adapters; Todo: keys from the vault (now env or key file)
- [x] M2b.5 Frontend actions, view context, generative UI catalog (render_ui tool; allowlisted actions always confirmed unless declared safe)
- [ ] M2b.6 Agent panel follow-ups: draft prefill for ctx.agent.ask, shell sets the selected datasource, real panel slot layout, SSE Last-Event-ID resume on the server

## M3 Identity
- [x] M3.1 Local login, sessions, password hashing
- [x] M3.2 OIDC / OAuth login, OAuth 2.1 authorization server for MCP clients Done: OIDC code+PKCE login. Todo: OAuth 2.1 authorization server for MCP clients
- [x] M3.3 Orgs, roles, RBAC, per-datasource grants
- [~] M3.4 Scoped tokens (`createToken`), Postgres RLS store, tenant isolation tests in pooled mode Done: scoped tokens. Todo: Postgres RLS store, pooled-mode isolation tests
- [x] M3.5 Hosted site on real login: `--auth` + `--admins`, plus using the identity module together with proxy auth

## M4 Vault and data sources
- [x] M4.1 Credential vault, envelope encryption, KMS interface
- [x] M4.2 Datasource CRUD, connector interface, connector JSON Schemas
- [x] M4.3 Connectors: Prometheus, OpenSearch
- [x] M4.4 Connectors: ClickHouse, S3, CloudWatch, Datadog
- [x] M4.5 Query limits, cost guard, result frames Done: row cap, timeout, allowlist, frames. Todo: cost guard
- [x] M4.6 Wire datasource and events services into the wasm host (`datasource:<id>`, `events:<topic>`), key-count quota for extension KV

## M5 WASM extension host
- [x] M5.1 wazero runtime, ABI, host functions behind permissions
- [x] M5.2 Memory and time limits, per-tenant instances
- [x] M5.3 Server-side route mounting at `/x/<id>/...`, sample wasm extension, sandbox escape tests

## M6 Agents, MCP and integrations
- [x] M6.1 Agent and MCP server configuration
- [ ] M6.2 Permissioned MCP client proxy with audit
- [ ] M6.3 Outbound OAuth integrations and webhooks

## M7 Sample extensions
- [x] M7.1 Search
- [x] M7.2 Explore
- [x] M7.3 Dashboards (+ OSD saved-object import decision) Open: OSD saved-object import decision (only the Nebula JSON format imports today)
- [ ] M7.4 ctx.agent.registerAction is still a stub in the sample path: wire Search action into the agent panel and e2e it; shell supplies @nebula/ui and preact through the import map so extension bundles shrink (explore 17.8 KB, dashboards 20.9 KB, search 12.2 KB gzip today)

## Cross-cutting
- [x] X1 CI config, Docker image, release build with embedded shell Done: Dockerfile (25 MB, nonroot, healthcheck, verified in Docker), compose, Makefile reproducible dist + checksums, CI workflow (never run on GitHub), binary smoke test
- [ ] X2 Performance budgets (build time, bundle size, boot time)
- [~] X3 Silo deployment recipe for AWS (Terraform/CDK sketch), control plane stub Done: docs/AWS.md and deploy/aws/silo.yaml (cfn-lint clean, never deployed). Todo: Postgres store, KMS adapter, control plane
- [ ] X4 Docs: getting started, extension author guide, API guide
- [ ] X5 `nebula ext` CLI (new, dev, build, validate, pack, sign, publish)
- [~] X6 Telemetry mode (OTLP traces, tenant attribute, no PII): groundwork merged (--telemetry); todo spans in handlers/store, metrics, profiling endpoints, shell-side tracing

## Needs user (non-blocking, defaults in use)
- ALB ARN for `--alb-signer` (EC2 console > Load Balancers > the one serving the public host; real values are in the maintainer's private hosting notes). Until set, the hosted site trusts the identity header as is.
- Optionally install `deploy/nebula.service.template` (Nebula currently runs as a background process of the Claude session and stops when it ends).
- Name "Nebula": trademark / collision check. Default: keep.
- WASM guest language: the host ABI is language-neutral. Default: document TinyGo and Rust templates.
- OSD saved-object import vs new dashboard format. Default: new format first, importer later.

## Heartbeat
Every heartbeat ends with a status update: `npm run status` counts, what is done, what is next, and what needs the user.
A recurring heartbeat re-reads this file, runs the tests, continues with the next unfinished task and updates the status here. It is session-scoped and expires after 30 days.

## Parallel wave 1 (started 2026-12-26; each agent works in its own git worktree, coordinator merges)
In flight, do NOT start these by hand: shell+runtime (M2.1, M2.2, M2.4, esbuild executor), `@nebula/ui` (M2.3), store backend (M1b.1-5), identity (M3.1-4, H6), vault+datasource API (M4.1, M4.5), connectors Prometheus+OpenSearch (M4.2), ClickHouse+S3 (M4.3), CloudWatch+Datadog (M4.4), WASM host (M5.1-3), agent gateway + MCP client (M2b.1-4, M6.1), deploy (X1, X3, X2 groundwork).
Base for the wave: seams commit (httpapi.Module, serve module hooks, per-module SQLite, connector interface, spec markers) + docs/AGENT-BRIEF.md.
Next wave (after merges): M2c store UI, M2d Playwright harness, M2b UI, M6.2-3, M7 sample extensions, X5 `nebula ext` CLI, M1a.3/M1a.4.
- [x] X7 Public CI results (user request 2026-12-26): GitHub Actions runs the same `npm test` suite plus browser e2e headless; publishes JUnit/JSON test reports, job summary tables, coverage, README badges, and a results page on GitHub Pages; failures are visible without logging in
- [x] X8 Public performance and load tests: reproducible benchmarks (Go benchmarks for hot paths, API load test with a small Go or k6-style driver against a synthetic static datasource, shell boot time and bundle-size budgets, dev-server rebuild latency), results stored per commit and published as a trend page; regressions beyond a budget fail CI; synthetic data only, nothing internal
- [~] X9 Publishing hygiene: `~/.config/nebula/publish.sh` scrubs and pushes main to the public repo; CI scan fails on internal details (see M1c.4); decide LICENSE (needs user) Done: scrub-and-push script, hygiene scan in tests. Todo: GitHub Pages setting, badge OWNER/REPO placeholders filled by the publish script

## Parallel wave 2 (started 2026-12-26; agents in worktrees, coordinator merges; do NOT start these by hand)
Shell screens + store UI (M2.6, M2c.1-2) | agent panel UI (M2b.2, M2b.3, new M2b.5 frontend actions) | UI test harness (M2d.1-5) | sample extensions Explore/Dashboards/Search (M7.1-3) | config migration + hosted real login + OAuth server for MCP (M1c.6, M3.5, M3.2) | runtime plumbing: hot catalog, wasm datasource/events, cost guard, dev overlay, parity, isolation attacks (M1b.6, M4.6, M4.5, M1a.3, M1a.4, M2.5).
Merge with `npm test && git commit`; tests that build a partial server need Config.AllowUnhandled.

## M2e UI decoupling, automation and AI context (user request 2026-12-26)
- [x] M2e.1 Theme layer decoupled from logic: themes are plain token files plus an optional component-skin stylesheet, loaded by name from config (`ui.theme`), swappable at runtime and per tenant, with a theme contract test (any theme must define every token; contrast checked) and a second sample theme proving the swap needs no code change
- [x] M2e.2 Command registry: every UI action (navigate, open dialog, install/approve/enable extension, run query, save dashboard, switch theme, toggle agent panel...) is a registered command with a stable id and JSON-schema input, executed through one dispatcher that the buttons themselves call (so UI and automation share the same code path); exposed as `window.nebula.commands.list()/run(id, input)` and over a local automation bridge for Playwright / browser MCP
- [x] M2e.3 Page context for AI: `window.nebula.page.describe()` returns route, title, user and tenant, visible state, selected objects, available commands now (with schemas), and on-screen data summaries; mirrored in the DOM as a `<script type="application/nebula-context+json">` block, stable `data-testid` and `data-nebula-*` attributes, ARIA names/roles on every control, and `/llms.txt` style page hints; extensions contribute their own context and commands through the SDK
- [x] M2e.4 Automation safety: automation commands obey the same permissions, approvals and audit as clicks; a visible "automation active" indicator, rate limits, allowlist for destructive commands requiring confirmation, off by default in production unless `ui.automation.enabled` (config key, tenant-restrictable)
- [x] M2e.5 Tests where an AI agent acts: (a) scripted-model agent completes tasks through the agent panel and command registry (install extension and approve permissions, create a datasource and run a query in Explore, build and save a dashboard, find it in Search); (b) a browser-MCP style loop driven by Playwright that only sees `page.describe()` plus the accessibility tree and picks commands; (c) negative tests: injected page text cannot trigger commands, destructive commands need approval, cross-tenant attempts fail; reports published with the CI results
- [x] M2e.6 Docs: `docs/AUTOMATION.md` (commands, context format, how to drive Nebula from Playwright MCP, Chrome DevTools MCP and the in-app agent) and `docs/THEMING.md` (how to create a theme)


## M8 Data experience: datasources, query languages, Explorer/Trace/Metric (user request 2026-12-26)
- [x] M8.1 Local dev data stack (docker, loopback only, containers named `nebula-dev-*`): OpenSearch, Prometheus, ClickHouse (+ OTel-style demo data generator for logs, traces, metrics), one-command up/down/seed, no secrets in git, docs/DEVDATA.md
- [x] M8.2 Credential encryption at rest: master key (KEK) from config/file/env, per-secret data keys (envelope), key id + rotation + re-encrypt command, tests, docs; no plaintext in DB, logs, API
- [~] M8.3 Core datasource-type interface: a datasource type is an extension (manifest contributes `datasourceType` with config schema, credential schema, test-connection, query languages); core routes queries to the type; connectors behave as built-in reference types
- [x] M8.4 Query-language layer in core: language registry (PPL, PromQL, SQL), parse/validate/autocomplete hooks, result frames contract (table, timeseries, trace), PPL against OpenSearch, PromQL against Prometheus, SQL against ClickHouse
- [x] M8.5 Datasource management UI: add/test/edit/delete datasources per type with credential form, multiple datasources per type, default selection
- [x] M8.6 Explorer extension (logs/search with PPL and SQL, field sidebar, histogram, table)
- [x] M8.7 Metrics extension (PromQL editor, instant/range, charts, multiple series, step/range controls)
- [x] M8.8 Trace extension (trace search, waterfall/span detail, service map/latency, linked logs)
- [x] M8.9 Visualization components in @nebula/ui (time series, bar, table, stat, heatmap, trace waterfall) driven by frames, usable by dashboards
- [ ] M8.10 Dashboards integration: panels save query+language+datasource+viz, variables; e2e on the dev data stack
- [ ] M8.11 Agent/MCP: query tools per language, schema discovery, explain results
- [ ] M8.12 CI: integration tests against the dev stack (service containers), publish results

## M2f Layout: collapsible nav and split panes (user request 2026-12-26)
- [x] M2f.1 Navigation bar hide/expand (icon-only rail or fully hidden), keyboard shortcut, state persisted per user, registered as commands (`layout.nav.toggle`)
- [x] M2f.2 Main page left/right split: resizable divider (mouse, touch, keyboard), min/max sizes, double-click reset, each pane hide/expand, sizes persisted per user and per view, commands (`layout.pane.toggle|resize`), ARIA separator semantics
- [x] M2f.3 @nebula/ui `SplitPane` component usable by extensions (Explorer: query left, results right; Trace: list and detail), theme tokens only, responsive collapse on narrow screens
- [x] M2f.4 Tests: e2e drag/keyboard resize, persistence, automation via commands, a11y; start after M2e merges (same shell files)

## M2g Agent sidebar and agent extension points (user request 2026-12-26)
- [x] M2g.1 Right sidebar is the agent sidebar: open/close, resize, maximize/restore (commands `agent.panel.open|close|maximize|restore`), state persisted, builds on M2f panes and the existing agent panel (M2b)
- [x] M2g.2 Core agent experience in core: conversation, streaming, tool-call and approval cards, history, context chips (current page via `page.describe()`, selected datasource), cost/usage display, stop/retry
- [x] M2g.3 Extension interfaces (public, versioned, in @nebula/sdk): `agent.registerTool`, `registerContextProvider`, `registerRenderer` (result/frame renderers e.g. chart, trace), `registerAction`/slash commands, `registerSidePanelView`; manifest `contributes.agent.*`; sandboxed in shadow roots, scope-checked, audited
- [x] M2g.4 Reference use: Explorer/Metrics/Trace extensions contribute tools and renderers (query tool per language, chart renderer); sample extension shows each extension point
- [x] M2g.5 Tests: maximize/restore e2e, extension-contributed tool runs end to end with a scripted model, isolation (an extension cannot read other extensions' context), docs/AGENT-EXPERIENCE.md

## X11 Reference review (user request 2026-12-26)
- [x] X11.1 docs/REFERENCES.md: feature matrix vs OpenSearch Dashboards, extension/sandbox model vs VS Code, plugin and extension-point model vs Grafana (+ Backstage, Kibana, Perses, Jaeger UI, Superset); what we adopt, skip, and why; gap list
- [ ] X11.2 Turn accepted gaps into backlog tasks (owner: coordinator); reviewer checks designs against REFERENCES.md

## X11.2 Gaps from docs/REFERENCES.md (proposed G1-G15, accepted by coordinator 2026-12-26; acceptance criteria are in the doc)
- [ ] G1 (P0) Frame contract and transform pipeline (typed table/timeseries/trace frames); extends M8.4, M8.9
- [ ] G2 (P0) Query-language extension interface (`queryLanguages` contribution: parse/validate/suggest/execute, no grammar in core); extends M8.4
- [ ] G3 (P0) Real iframe isolation with postMessage bridge as default for third-party extensions
- [ ] G4 (P0) Extension points for links and components (`contributes.links|components`, named versioned points)
- [ ] G5 (P1) Activation events (onRoute/onCommand/onDatasourceType) and deactivate contract
- [ ] G6 (P1) Context keys and `when` expressions shared by commands, menus, views, `page.describe()` (ties to M2e)
- [ ] G7 (P1) Provisioning: declarative datasources/dashboards/correlations from files, secretRef, dry-run, idempotent
- [ ] G8 (P1) Correlations: trace/log/metric links across datasources
- [ ] G9 (P1) Typed settings with tenant/user/datasource scopes and generated settings UI
- [ ] G10 (P1) Shared typed object store with export/import (not the saved-object model)
- [ ] G11 (P1) Dashboard format decision (incl. Perses) and variables; resolves M7.3 import question
- [ ] G12 (P2) Alerting extension
- [ ] G13 (P2) Entity catalog and application view
- [ ] G14 (P2) Notebooks, CSV and scheduled report export
- [ ] G15 (P2) API stability tiers, extension packs, CI running previous SDK major's samples

## X13 Review follow-ups (from the reviewer, triaged 2026-12-26)
- [ ] X13.1 R2-03 command ids lowercase-only, R2-04 document `X-Nebula-Source` as a client label (docs/AUTOMATION.md); do with G6
- [ ] X13.2 R5-01 declarative `forbidden` words are a hint, not a read-only control: document in docs/INTERFACES.md and ensure read-only is enforced by the connector/credentials

## M9 Migration (user request 2026-12-26)
- [x] M9.1 Design doc docs/MIGRATION.md: scope, OTel mapping tables per source (Splunk, ClickHouse, Prometheus, OpenSearch), target stores, resumability, cutover plan, coverage matrix
- [x] M9.2 Migration engine and CLI `nebula migrate` (plan/dry-run/run/resume/verify): source readers (Splunk REST export, ClickHouse, Prometheus range/remote-read, OpenSearch search_after), OTel normalisation, sinks (OpenSearch bulk, ClickHouse insert), checkpoints, rate limits, SSRF-safe, credentials via vault/secretRef only
- [x] M9.3 Query translation: SPL subset to PPL/SQL, Lucene/DSL/KQL to PPL, ClickHouse SQL and PromQL passthrough/validate, with unsupported-construct report
- [~] M9.4 Visualization migration: Grafana, OpenSearch Dashboards saved objects and Splunk dashboards to Nebula dashboards (panel type map, queries translated), report
- [~] M9.5 Verification: row/series counts and sample diffs between source and target; golden fixtures for each source (Splunk by fixtures, others against the local dev stack)
- [ ] M9.6 Migration extension UI and agent tools (plan, run, track, review report); API in api/openapi.yaml; audit
- [ ] M9.7 Extension model: core defines `migrationSource`, `migrationSink`, `translator` and `dashboardImporter` interfaces and manifest contributions (`contributes.migration.*`); the migration tool UI/agent tools are an extension (nebula.migrate); each source/sink type (splunk, clickhouse, prometheus, opensearch) and translator/importer set ships as its own extension (built-in reference implementations register through the same seam); a third party can add a source without a core change

## X15 Extension dependencies and extension-owned interfaces (user request 2026-12-26, docs/decisions/0001-extension-owned-interfaces.md)
- [x] X15.1 Manifest: `dependencies[]` (id, semver range, optional), `provides.apiVersion`, `provides.points[]`, `contributes.points.<id>[]`; schema, validation, docs/INTERFACES.md
- [x] X15.2 Resolver in core: install/enable/update/uninstall/disable checks (missing, version, cycle, policy ordering, dependents), cascade with confirmation, per-tenant, audit; API changes in api/openapi.yaml (install plan/dry-run lists what would be installed)
- [x] X15.3 Extension-point registry (frontend SDK and server): owner extension receives validated contributions; versioned; isolation preserved
- [x] X15.4 Store/Settings UI: show dependencies, dependents, provided points; install-with-dependencies flow; provisioning supports it
- [ ] X15.5 Migrate extension owns the migration points (M9.7 re-based on X15)

## X16 Extension sources and upload (user request 2026-12-26)
- [x] X16.1 Audit what exists (pkg pack/verify, registries, install API, versions/rollback) and write docs/EXTENSION-SOURCES.md: package format (manifest inside), registry index file format (local dir and S3 bucket), trust/signing per source
- [x] X16.2 Install from a local file path or an uploaded package: `POST /v1/extensions/upload` (multipart or presigned flow), size/type limits, zip-slip and manifest validation, sandboxed unpack, virus-safe handling, dry-run review before install, audit
- [x] X16.3 S3 registry source: configure a bucket/prefix as a registry (index file lists extensions and versions), read-only credentials via vault/secretRef, SSRF-safe, signature verification, cache and refresh; admin adds/removes registries in Settings
- [x] X16.4 Storage backends for installed packages: local versioned dir (sandbox, every version kept, rollback) and S3 backend (config), content-addressed, integrity checked on load
- [ ] X16.5 Settings UI: upload package, add registry (local/S3), see versions and source of each extension; CLI `nebula ext install --file/--registry`; provisioning supports sources
- [ ] X16.6 Tests: malicious packages (path traversal, huge, bad manifest, wrong signature), S3 via a local fake (and the dev stack if MinIO is added), version/rollback e2e

## X17 Core extensions distributed separately (user request 2026-12-26)
- [ ] X17.1 Build: `npm run dist:extensions` produces signed, versioned packages and a registry index for every in-repo extension; the Go binary and Docker image embed only the shell and platform, not extension bundles (size report shows the binary shrink)
- [ ] X17.2 Bootstrap: config `extensions.bootstrap` (list of required extension ids/ranges, source registry); after the server is listening it installs missing ones and keeps them updated (background, retry, backoff, dependency order, per-tenant policy default), `/healthz` and `/v1/boot` expose `extensions.pending`, the shell shows a clear "installing required extensions" state
- [ ] X17.3 Update channel: periodic check, staged update with approval policy (auto for platform-trusted channel, manual otherwise), rollback on failed activation, pinned versions for operators
- [ ] X17.4 Offline/air-gapped path: bootstrap from a local directory or bundle file; Docker image variant that ships the packages as a separate layer/volume
- [ ] X17.5 Release pipeline: CI publishes the extension packages and index (GitHub release or Pages/S3), signatures verified by the server's trust roots; tests for tampering and downgrade

## X18 Example data extension (user request 2026-12-26)
- [x] X18.1 `extensions/sample-data` (nebula.sample-data): install/refresh/remove OpenTelemetry example data (logs, traces, metrics; the demo system from cmd/nebula-devdata as a reusable generator) into a selected datasource (OpenSearch, ClickHouse, Prometheus remote write), prefixed indices/tables, idempotent, tracked so removal deletes exactly what it created, admin only with explicit confirmation, write credentials by secretRef, SSRF-safe, audit
- [ ] X18.2 Writes go through a sink interface (shared with migration sinks, M9), not ad-hoc code; datasets selectable (logs, traces, metrics, all), size presets, time window relative to now with refresh
- [x] X18.3 UI: Settings tab or extension page (pick datasource, preview what will be created, install, status, remove), commands/page context, scripted-model test; docs/SAMPLE-DATA.md

## X19 Datasource management as an extension (user question 2026-12-26)
- [x] X19.1 Move the datasource management UI (shell/views/datasources.tsx, schemaform.ts, prefill.ts, the datasource.* commands) out of the shell into `extensions/datasources` (nebula.datasources): a required "core extension" (distributed separately per X17, listed in `extensions.bootstrap`), contributes its page under Settings, keeps the server API (`/v1/datasources`, types, query) in core; secret handling rules (write-only fields, no secrets in command input, endpoint confirmation) unchanged; old `/admin/datasources` route redirects
- [ ] X19.2 Same review for the other built-in screens: what must stay in the shell (sign-in, nav, extension manager/Settings frame, command registry, agent panel) versus what becomes an extension (datasources, home/overview widgets); record the line in docs/DESIGN.md

## X20 Vanilla core and extension testability (user request 2026-12-26)
- [~] X20.1 Named "vanilla" suite: server with NO extensions installed (and with the bootstrap list empty): boot, sign-in, empty nav state, Settings/extension manager, install of a first extension, API/OpenAPI conformance, a11y, size budgets; runs in CI as its own job; a test fails if core code needs a specific extension to boot
- [~] X20.2 Extension test kit (`@nebula/testkit`, `nebula ext test`): start a server with the extension under test (from a dir or package), install/approve via API, log in per role, page helpers that pierce closed roots in test mode, scripted-model helper (commands only), conformance checks (manifest schema, permissions, isolation/CSS leak, a11y, size budget, no secrets in commands, uninstall cleanup); used by every in-repo extension and documented for third parties
- [ ] X20.3 Test inventory in docs/TESTING.md and the status script: counts per layer (Go, node unit/contract, e2e, Playwright incl. skipped/gated, live dev-stack), and which suites need the dev stack

## X21 UX excellence (user request 2026-12-26: raise the bar)
- [x] X21.1 UX audit with screenshots of every screen in light/dark/narrow; written critique ranked by impact (docs/UX-AUDIT.md); target design language (type scale, spacing, color roles, elevation, radii, motion, density modes, iconography) in docs/DESIGN.md
- [x] X21.2 Foundation: tokens, typography, component polish in @nebula/ui (buttons, inputs, tables, tabs, dialogs, toasts, menus, tooltips, badges, skeletons, empty states), motion with reduced-motion support, focus rings, density toggle
- [x] X21.3 Shell: sidebar/top bar refinement, command palette (Ctrl/Cmd+K) with navigation, commands, extensions' actions and recent items, breadcrumbs, page headers, Home as a useful landing (recent, favorites, health, getting started), first-run onboarding
- [x] X21.4 Data experiences: Explorer, Metrics, Trace polish (layout, density, loading skeletons, charts finish, linked navigation between logs/metrics/traces, saved views), Settings and sign-in polish
- [ ] X21.5 Visual QA: screenshot suite per screen and theme, reviewed against the design language by a separate critic agent; contrast, a11y, responsive checks; baselines under tests/ui snapshots

## Reviewer follow-ups (triage 2026-12-26)
- [ ] R21-01 M9: migration job SecretRef kinds `env`/`file` and the checkpoint path must be refused whenever a job originates from a tenant or the API (only operator CLI may use them); add a test and a guard in the job loader
- [ ] R15-03 X16: ratio check for uploaded archives should stream-count from the first byte against the declared limit
- [x] R22-01/R22-02 M2b.4: provider base URL allowlist is port-aware and requires https for non-loopback hosts (with the M2b.4 owner)
- [x] R23-01/R23-02 M3.4: tokens of external owners die with deprovisioning; tenant-lowerable `identity.token_max_ttl` (with the M2b.4 owner)
- [x] X21.6 One Explore experience (user question 2026-12-26: why both `explore` and `explorer`?): `nebula.explorer` is the product; retire the early sample `nebula.explore` from the default nav and from the test site, keep it only as a clearly labelled developer example (not enabled by default) or delete it after moving its sample-extension test coverage; `/explore` redirects to `/explorer`; same check for any other duplicate (dashboards vs a future dashboard product, search)
- [x] R27-01 X21.3: Home no longer probes datasources on load; an admin's "Check connections" click starts them (interim)
- [x] R27-01b Server-side datasource health record: rate-limited background probe (about 5 min, backoff on failure, never for sources whose type is metered unless opted in), `GET /v1/datasources/health`, Home only reads it
- [x] R27-02 Palette: destructive extension actions (`safe` not true) show the shell confirm dialog (or are hidden), with a test that a safe:false action does not run before confirmation
- [x] R27-03 Palette forms: `format: password`, `writeOnly` and redaction-regex names become masked inputs with data-nebula-redact and autocomplete=new-password, unit test
- [x] R27-04 `nebula.recent` key scoped by tenant and user, cleared on sign out
- [x] R27-05 MCP client allowlist (core/server/agent/mcpclient.go) follows the R22-01 port rule
- [x] R28-01 health items: non-admin readers get a stable code and generic text only, never raw connector errors (internal hostnames/IPs)
- [x] R28-02 health record signature includes a secret version (or resets on a credentials update) so replacing a credential re-probes at once
- [x] R28-03 pivot mark in extensions/_shared/src/links.ts bound to a hash of the exact target path+query and consumed on any arrival
- [x] X21.5 Visual QA: independent critique written (docs/UX-CRITIQUE.md, 3 blockers, 10 major, 14 minor, 25-item punch list)
- [x] X21.7 Fix the critique punch list in three parallel lanes: shell (Home, nav, palette, agent panel), lagging extensions (Dashboards, Search, Sample data, Datasources), data pages and mobile (Explorer, Metrics, Trace, Settings, Admin)
- [x] R29-01 (major) agent panel: chips must show exactly what buildContext sends (query text and first data row currently go to the model unseen); row data and query text opt-in; contract test that chip keys equal context keys (with the shell lane)
- [ ] X23 Share the UI kit across extensions instead of bundling a copy into each (import map entry for @nebula/ui and @nebula/ui/data served once, with a version check and the closed-root/CSP rules kept); every extension currently carries about 25 KB gzip of kit, which is why every kit change forces budget raises in 9 extensions
- [x] R30-01 agent context: an extension's runtime `sensitive:false` is honoured only if its manifest declares that context key as non-sensitive (or the value passes an ids-and-counts shape check), same pattern as R10-01
- [x] R30-02 extensions/_shared/src/plain.ts: replace the regex lookbehind (Safari before 16.4 cannot parse the bundle)
- [x] X21.5b Second independent critique (docs/UX-CRITIQUE-2.md): of 25 earlier items 6 closed, 17 partly, 2 open; no blockers
- [~] X21.9 Fix the second punch list in two lanes: shell (nav highlight, Hello sample placement, agent panel layout/composer/sent-vs-withheld view, breadcrumbs, sign-in, Home getting-started and health loading cue) and extensions (developer text and API paths out of user-facing errors and search results, compact dashboard panel errors, Traces tables, Extensions/Store tables, mobile trace waterfall)
- [ ] R31-01 (major, X23) shared Preact: freeze preact.options and shared kit exports after shell init, keep sensitive shell views on a private Preact copy, negative tests (must land with X23)
- [ ] R31-02 (nit, X23) see feedback/20261227-pass31.md
- [ ] R31-03 (nit) sign-in dummyHash must use the same hash parameters as real (possibly upgraded) hashes so unknown-user timing stays equal

## X24 UX flow and information design (user request 2026-12-27)
- [x] X24.1 Flow and IA design (no product code): for Explorer, Metrics, Traces and the cross-signal journey write docs/UX-FLOWS.md: user goals and jobs, the main sections and their order, what is shown first, how data is presented (table vs events vs histogram, field summaries, density, time handling), the minimum input to get a first result (defaults for datasource, time range, query, fields), progressive disclosure of advanced options, keyboard flow, empty and error flows; clickable HTML prototypes under docs/ux/proto/ with screenshots; review by the coordinator and the user before implementation
- [x] X24.0 Decisions (product owner, 2026-12-27): answers 2-6 accepted as recommended. Answer 1 changed: not every page needs a time range, so time is opt-in per page and the picker is a reusable component. Design: the picker stays in the kit (@nebula/ui/data) and the shared range lives in a core SDK host service ctx.time (a core module, not an extension: it is a platform primitive like theme, and interfaces owned by extensions would make every data extension depend on one). A page opts in by using the component or declaring contributes.timeRange; unlinking a page keeps its own range. No shell UI for time.
- [ ] X24.2 Implement the Explorer redesign from X24.1 (one primary action, smart defaults, remembered choices, query assist, results first)
- [x] X24.3 Implement Metrics and Traces flows from X24.1
- [ ] X24.4 Cross-signal journey (logs to metrics to traces and back) and Home entry points from X24.1
- [x] X24.1 Flow and IA design delivered (docs/UX-FLOWS.md, 9 prototypes under docs/ux/proto/ with 36 screenshots, 10 slices S1-S10); waiting for the product owner's answers to the six open questions before X24.2+

## Review follow-ups (2026-12-27)
- [x] R32-01 Theme stylesheet reachable by extensions through a global (major): keep sheet in kit module state, clone per shell-owned root, negative isolation test (agent working)
- [ ] X23.6 Browser test for the engines.ui out-of-range path and bundled-kit fallback (build-output test only today)
- [ ] M9.7 Validate the Splunk adapter against a real Splunk (fixtures only today)
- [ ] X21.10 Remove the in-page "< Traces" back link (top bar shows the page title only); per-screen dark and 390px visual review of the shell
- [ ] R32-02 Shell confirm dialog inherits styles from document-level custom properties (and agent panel open roots): audit shell roots for tokens not redefined inside the root (follow-up to R32-01)
- [ ] X24.2b Explorer remaining from UX-FLOWS 3.3: severity-stacked histogram with drag-to-brush, Context tab in expanded row, Wrap/Live, [ and ] keys, field sidebar groups, cramped data source select at 390px; X24.2 S1-S5 delivered and deployed (ctx.time, scope bar, zero-input first run, field:value search with compiled PPL, events list, states)
- [x] X24.5 Metrics and Traces adopt ctx.time (X24.3 prerequisite for range following across pages)

## X25 Standing UX design review (user request 2026-12-27)
- [x] X25.1 Independent UX review pass 1: walk every feature in a browser (light, dark, 390px), score static UX, measure information density (content vs chrome area, text per screen, controls per screen) and navigation effort (clicks and steps from Home to each feature and to each core task: find, configure, add data, switch to a correlated signal), publish docs/UX-REVIEW-3.md with a scorecard and ranked fix list, screenshots under docs/ux/review3/
- [ ] X25.2 Fix lanes from the pass 1 ranked list (each lane merges behind green tests; re-measure the same metrics after)
- [ ] X25.4 Evidence rule: every UI bug has a screenshot and every UX flow issue a short video clip (docs/ux/review3/shots, docs/ux/review3/video), linked from the report and the backlog entry. Run the UX review every 4 hours (cron, session-only): each pass appends a dated section to docs/UX-REVIEW-3.md and adds accepted findings to the backlog
- [x] X25.3 Make the review recurring: scripts/ux-metrics.mjs computes the density and effort numbers so every pass is comparable; a regression budget in tests; the bar is raised every pass

## X26 Feedback extension (user request 2026-12-27)
- [x] X26.1 nebula.feedback extension: one-click screen capture, attach page context (preview, redaction, opt-in), paste an image from the clipboard, free text and category, submit to admins; admin inbox (list, filter, status, comment, export), per-tenant storage with size caps, rate limit and audit, public API in the spec, automatable commands, agent tool to read the inbox for admins

## Review pass 34 (2026-12-27)
- [x] R34-01 Explorer compileSearch SQL branch escapes only quotes, not backslash or control chars, and `source` is not validated before FROM / source= (minor): validate source against /^[\w.*-]+$/, quote SQL per dialect or refuse backslash and control characters; tests incl. crafted share links and saved queries
- [x] R34-02 searchValue rewrites a double quote to a single quote so a quick filter can match another value (nit)
- [x] R34-03 tokenize gives no hint for unbalanced quote or paren (nit)
- [x] R34-04 multi-value SQL != excludes NULL rows (nit)
- [ ] X24.3b Metrics and Traces remaining from UX-FLOWS (S7-S9): legend table with isolate, anomaly band, RED tiles and scatter; trace detail insight strip and span drawer; back-stack and context chip across signals; dev-stack suites (NEBULA_DEVDATA=1) need updating for edit-promql/options steps and the new Traces filter ids; nav rail collapsed by default on Metrics and Traces

## X25 pass 1 ranked fixes (docs/UX-REVIEW-3.md; evidence in docs/ux/review3/)
- [x] X25.5 Modals at viewport level: scrim over the whole window, max-height with internal scroll, sticky footer; dialogs from extension pages are centred on the extension box and clipped (Add data source starts 186px above the top, Add button cut off, also at 390px) [lane A]
- [x] X25.6 Toasts must not cover row actions: after Install, Review and approve is unclickable about 5 s; Test after adding a data source waits the same [lane A]
- [x] X25.7 Add a data source in about 4 steps (type tiles, only required fields: Prometheus form shows 17 for 2 required, Save and test in one action); today 7 steps (Grafana 5) [lane B]
- [x] X25.8 Install and enable an extension in 5 steps (today 10, 7 s waiting on a toast): inline unsigned acknowledgement and policy, no Reload now [lane B]
- [x] X25.9 Remove duplicated entry points: Home lists the same destinations three times, dashboards has four importer buttons, Migration has two New migration buttons [lane B]
- [x] X25.10 Settings useful or honest: read-only table repeating the Data sources tab, API tokens tab errors with not implemented in the harness build [lane C]
- [x] X25.11 Use the empty space on sparse pages (Data sources, Migration, Settings, Search, Store at 7-10% content; target at least 15%, median 26%); compact My extensions (2.3 screens for 10 extensions) and Developer tools [lane C]
- [x] X25.12 One-click correlation: Related strip (Logs / Trace / Metrics) and a Back to logs chip instead of browser Back; log-trace-metrics-log is 6 steps today; Traces first result in 1 step with filters collapsed [lane D]
- [ ] X25.13 Dashboards: real query field for panels instead of raw JSON; 12px minimum font; mobile tab bar
- [ ] X25.14 Unmeasured in pass 1: real latency, API token creation on the live site, extension policy and install at 390px (row menu did not open in 3 automated attempts), keyboard-only effort, screen reader, zoom, dark mode scoring
- [ ] X25.15 Ratchet: docs/ux/review3/budget-ratchet.json must pass; budget-target.json fails today by design; tighten each pass
- [x] R35-01 metricsLink (extensions/_shared/src/links.ts) hardcodes http_requests_total{service=...} and omits \n in escaping (nit): use the datasource names and escape \n [lane D]
- [ ] X26.2 Feedback follow-ups: top-bar entry point (needs a shell extension point for the top bar), submit must require a signed-in user session not a read-only API token, per-admin unread tracking, persistent rate limit, capture check in Firefox and Safari and the getDisplayMedia fallback, paste with real clipboard permission
- [ ] X25.16 Lane B follow-ups: at 390px the install, API token, extension policy and metrics-to-traces flows do not complete in the automated metrics run (Store tab and row menu unreachable); content share dropped on Home, Dashboards and Migration (lane C to fill); switch the lane B specs back from dispatched clicks to normal clicks after lane A (X25.5)

## Review pass 36 (2026-12-27; feedback/20261227-pass36.md)
- [x] R36-01 Page capture and page context consent is promised but not enforced (major): require transient user activation, show a shell-drawn attributed notice on each use with a rate limit, honour includeSensitive only after a shell-drawn consent dialog, reword the permission text [security lane 1]
- [x] R36-02 ctx.ui.openDialog has no permission check and no attribution; spoofed Session expired modal; onClose re-open loop (minor) [security lane 1]
- [x] R36-03 Lane A contain change lets an extension overlay outrank the confirm dialog; confirm host in light DOM can be set to opacity 0 with a decoy; document-level --nb-* custom properties restyle confirm and dialogs (also settles R32-02) (minor): render confirm and dialogs in the top layer, re-declare tokens from boot-time values, check style and hit-test at click time [security lane 1]
- [x] R36-04 One user or one read-scope token can fill the tenant feedback quota (200 MB / 5000 items) in about a day; quota check not atomic; rate token spent before quota denial (minor): per-user cap, atomic check, submit requires a signed-in user session [security lane 2]
- [x] R36-05 Image dimension cap 8192 px per side lets a 512 KB image decode to about 256 MB in the admin browser (minor): cap width times height at about 16 Mpx and cap thumbnail size [security lane 2]
- [x] R36-06 Admin reads of screenshots and page context are not audited (nit) [security lane 2]
- [x] R36-07 In-memory feedback rate-limit map is never pruned (nit) [security lane 2]
- [ ] T-flake-1 tests/ui/settings.spec.mjs:116 once saw policy opt-in where blocked was expected after the viewer forgery attempts (403s held); not reproducible in 6 reruns; watch, add a log of who set the policy if it recurs

## Review pass 37 (2026-12-27; feedback/20261227-pass37.md): R36 fixes verified
- [x] R37-01 Confirm, consent, notice and dialog hosts are light-DOM elements: an extension holding the host can detach and re-attach it (leaves the top layer); a pointer-events:none decoy or an extension popover above it passes hitsHost (minor): require scrim.matches(":modal") at click time, fail closed via MutationObserver when the host is removed or moved
- [x] R37-02 Capture notice can be hidden by extension CSS or by removing its host; only the 3 s input gate and the rate limit remain (minor): first-use consent per extension for capture, or verify the notice is visible before returning pixels, or document the limit
- [x] R37-03 openDialog reopen guard is timing only (a 600 ms setTimeout loops dialogs) (minor): require user activation for openDialog or back off after repeated closes
- [x] R37-04 Session-only submit decided by role names token and oauth (nit): add a typed Principal.AuthMethod
- [x] R37-05 Lane D back trail in sessionStorage is extension-writable and backTo auto-runs hop.href; nebula.journey and nebula.pivot are not cleared at sign-out (nit): show the destination in the chip, clear both keys in clearRecents()

## X25 pass 2 ranked fixes (docs/UX-REVIEW-3.md section 10; evidence docs/ux/review3/shots/P2-*, video-pass2/)
Pass 2 headline: step bars all met (add data source 4, install 5, correlate 4, first result 1/1/1, send feedback 3-4, start migration 7); font 12 px everywhere; mean score 3.2 to 3.5; content share median at 1440 17% (target 18%+, 6 violations all content share); toasts under 0.6 s; dialogs inside the viewport. The pass-1 390px install failure was a real product problem and is fixed; policy, token and some correlate flows were runner problems.
- [x] X25.17 Feedback picture faithful to the page (capture lays the page out narrower: labels cut, text overlaps) [lane E]
- [x] X25.18 Top-bar Feedback button (needs a shell extension point for the top bar; phones have no shortcut; nav entry opens the inbox first: 5 steps at 390 vs 3) [lane E]
- [x] X25.19 Feedback inbox: one title, thumbnail preview, filters as chips (content 8% to 18%); feedback dialog: collapse the Page details block, scroll the message into view after capture, dialog under 80% of the viewport [lane E]
- [x] X25.20 Win back content share on Home, Traces and Dashboards (median 17% to 22%) [lane G]
- [x] X25.21 Migration: tiles per source (including Grafana) that start the wizard with the source chosen; fix the Four short steps copy above five step pills; default the target; steps to the plan 7 to 4 [lane F]
- [x] X25.22 Explorer sidebar must not collapse to an unlabeled icon rail where Feedback and Migration become icons only [lane F]
- [x] X25.23 Phones: 40 px row actions (28 px today), group the 12 first-party extensions, tab bar scrolls with a cue (Revocations and Trust out of sight) [lane F]
- [x] X25.24 Mark the current policy in the extension row menu instead of only disabling it [lane F]
- [x] X25.25 Runner robustness: clean workspace per task, realistic token flow, Custom drawn as a button; start-migration at 390 fails after other mutating flows (product or runner unknown) [lane G]
- [ ] X25.26 Pass 3 bar in docs/ux/review3/budget-target.json (18% content at 1440, 30% at 390 per screen, tighter step counts, feedback and migration flows); next review at the 4-hour tick

## Review pass 38 (2026-12-27; feedback/20261227-pass38.md): R37 fixes verified
- [ ] R38-01 The R37 checks call DOM APIs an extension can replace (document.elementsFromPoint, window.MutationObserver, Element.prototype.matches, getComputedStyle, checkVisibility); with them patched the decoy-over-Allow attack still works (minor): capture the originals once at shell start before any extension loads and call them via Reflect.apply, lock those properties in boot.js, e2e test where an extension patches elementsFromPoint and confirm still refuses, document in docs/ISOLATION.md that capture has no first-use consent and the notice check is best effort
- [ ] R38-02 Static operator tokens (AuthUnset) are not treated as automated and can submit feedback; the dialog back-off counts the person's own closes (about nine closes in two minutes lock the feedback dialog for about two minutes) (nit)
- [ ] R38-03 Overlay search misses nested roots and extension dialog bodies; capture has no first-use consent (known gaps, defer unless R38-01 work makes them cheap)

### Review pass 39
- [x] R39-01 (minor) gesture gate still reads patchable live APIs: use `native.now()`, capture the `userActivation` getter and `querySelectorAll` in `shell/native.ts`, add to the `boot.js` lock list, extend the e2e to patch them (app.ts, openDialog, pageguard.ts, overlayAbove).
- [x] R39-02 (nit) `shell/capture.ts` font inlining: fetch only URLs under `/_shell/` or `/ext/`, XML-escape the font-family values pasted into the SVG style.

### X25 pass 3 (UX-REVIEW-3.md section 12; evidence in docs/ux/review3/shots/P3-* and video-p3/)
- [x] X25.27 (major) phone touch targets 40 px in the correlation path: Explorer row Trace/Metrics links, Related chips, Run, top-bar buttons, data source select not cut (P3-01)
- [x] X25.28 (major) Traces at 390: no stray row menu at the left edge, compact trace rows instead of 190 px cards (P3-02)
- [x] X25.29 (major) Trace detail waterfall at 390: fit the panel, scroll cue, readable span names, "1 error" plural (P3-03)
- [x] X25.30 (minor) runner diagnostics for the intermittent correlate:metrics-to-traces timeout (P3-04, R5)
- [x] X25.31 (minor) content share on Data sources, Extensions admin, Migration wizard step 1, Feedback inbox (all under 18% at 1440)
- [x] X25.32 (minor) step budgets: add data source, install and enable, send feedback via nav, extension policy at 390
- [x] X25.33 (minor) Home: drop the Apps row duplicating the sidebar, fix "0 need attention" vs unsigned extensions; Developer tools repeated "unsigned" badge

### X27 Release versions x.y.z
- [x] X27.1 VERSION file, `scripts/version.mjs` (show, check, bump, --tag), CHANGELOG.md, Makefile stamps VERSION, unit test that VERSION, package.json and OpenAPI agree
- [x] X27.2 expose the version in the admin settings page and `GET /v1/version`; extension manifests keep their own versions (compat via engines)
- [x] X27.3 CI: on tag vX.Y.Z build the release and attach checksums; fail if the tag differs from VERSION

### Review pass 40
- [x] R40-01 (nit) unauthenticated `/healthz` returns the exact release version: return only status, or gate the version behind a config option (default off); keep `GET /v1/version` authenticated
- [x] R40-02 (nit) feedback inbox inline status select saves on every arrow-key change: commit on blur or Enter, add Undo
- [x] R40-03 (nit) Home extension counts capped at the first 100: follow `nextCursor` or label "100+"

### X28 Visualizations and dashboards as extensions (user request 2026-12-27)
- [x] X28.1 Design: ADR 0002 (visualization extension point in @nebula/sdk: frames in, options schema and editor schema, renderers, export, theming, a11y, missing/disabled type fallback), OSD parity matrix, separate-repo layout and kit, no core viz types
- [ ] X28.2 Core interface: `contributes.visualizations` manifest point, registry in the shell, host component used by Dashboards, Explorer and Metrics, per-tenant enable/disable, fallback panel
- [x] X28.3 Move today's built-in chart types (timeseries, bar, table, stat, heatmap, waterfall) out of core into extensions (`nebula.viz-basic` etc.), kit keeps only primitives
- [ ] X28.4 OSD parity wave 1: line, area, bar (vertical, horizontal, stacked), pie/donut, metric, gauge, goal, data table, heat map, tag cloud, markdown, controls (input)
- [ ] X28.5 OSD parity wave 2: region map, coordinate map, TSVB, Vega, Timeline, VisBuilder, maps, saved-search table (logs panel), Gantt/state timeline, Sankey, treemap
- [x] X28.6 Panel editor in Dashboards: choose a type from the registry, type-specific options form from the schema, live preview, query field (replaces raw JSON, X25.13), variables (M8.10)
- [ ] X28.7 Out-of-the-box dashboards: sample OTel data extension ships and installs ready-made dashboards (RED, logs overview, host/process) so the site shows dashboards on first open
- [ ] X28.8 Import mapping: OSD saved visualizations and Grafana panels map to registered type ids; unknown types import as a placeholder panel naming the extension to install
- [x] X28.9 Separate repo template and `nebula ext` scaffold for a visualization pack, with the extension test kit, size budget and docs
- [x] X28.1 done as a design: `docs/adr/0002-visualizations-as-extensions.md` (interface, manifest, registry, fallback, security, migration, repo layout) and `docs/VISUALIZATIONS.md` (OSD parity matrix, packs, waves). Findings on "no dashboards on the site": nothing creates one. Dashboards are saved per user in the extension's `user` storage (`DASH_PREFIX`), `nebula.sample-data` only writes OTel rows into a datasource (no dashboard code, no dashboards in `core/sampledata`), Dashboards ships no templates, so a fresh workspace shows an empty list (the only starting help is "add a panel" over the first datasource). Panel types are 3 (`timeseries`, `table`, `stat`). Also check that `nebula.dashboards` is installed and enabled on the deployed tenant (it is not a `coreExtension`).
  Lane plan (X28.2 to X28.9). Rules for all lanes: own only the listed paths, read the others; the interface files below are the contract, change them only through lane 1; one branch per lane, rebase on main, no `NEBULA_SIZE_ALLOW_GROWTH`. Gates: G1 = lane 1 merges the type-only skeleton (`viz.ts`, manifest schema entry, fixtures) first, under about one hour of work, so lanes 2, 3, 4, 6 can start; G2 = lanes 1 and 2 merged (registry, `VizHost`), then lane 3 pack wiring is switched on and X28.5 fans out; G3 = lanes 3 and 4 merged, then pages switch and the built-ins are deleted.
  - [x] X28.2a Lane 1 (core contract and server; first, small PRs, size M). Owns `packages/sdk/src/viz.ts` (types `VizType`, `VizInstance`, `VizProps`, `VizInput`, `VizEvent`, `VizSelection`, `VizTypeInfo`, `VizRef`, `VizResolution`, `VIZ_API_VERSION`), `packages/sdk/src/viz-registry.ts` (`VizRegistry`: `list/get/resolve/register/onChange`, reuses `PointRegistry` patterns), `packages/sdk/src/viz-schema.ts` (editor schema types, option defaults and validation using `jsonschema.ts`), the `export` lines in `packages/sdk/src/index.ts` and `ctx.viz` on `ExtensionContext`, `schema/extension.manifest.schema.json` (only `contributes.visualizations` and `engines.viz`), `core/server/viz/**` (install validation, id clash, `GET /v1/visualizations`, `GET /v1/visualizations/{id}`, tenant `viz.disabled` config key, usage count hook), the `# >>> paths:visualizations` and schemas areas of `api/openapi.yaml`, MCP tool `list_visualizations`, `cmd/nebula/wire_xviz.go`, `tests/contract` additions, `docs/INTERFACES.md` section for viz. Tests: sdk unit, Go unit, contract.
  - [x] X28.2b Lane 2 (host component, fallback, shell wiring; size M, starts at G1). Owns `packages/ui/src/viz/VizHost.tsx`, `Fallback.tsx` (states missing, disabled, blocked, incompatible, error; test id `viz-fallback`), `DataToggle.tsx` (data table toggle from frames), `events.ts` (event to filter/range mapping helpers), `viz.css`, `packages/ui/src/viz.ts` (new kit entry `@nebula/ui/viz`; add to the import map and `kit.json` in `scripts/build.mjs`, size budget in `packages/ui/test/size.spec.ts`), `shell/viz/loader.ts` (fetch list, lazy import of a type bundle, hot enable/disable, deliver to `ctx.viz`), host-side `export` (CSV from frames with formula escaping, PNG/SVG pipeline), `docs/VISUALIZATIONS.md` section "Host". Tests: `packages/ui/test/viz-host.spec.tsx` (fake types: ok, missing, disabled, throws, slow mount, zero size, theme change, events), a11y with axe, Playwright `tests/ui/viz-host.spec.mjs`.
  - [x] X28.3 Lane 3 (basic pack and removal of core types; size L, types in parallel sub-agents, starts at G1 with fixtures, wiring at G2). Owns `extensions/viz-basic/**` (manifest `nebula.viz-basic`, one folder per type under `src/<type>/` with `options.schema.json`, `editor.schema.json`, `preview.svg`, fixtures), moves the drawing code out of `packages/ui/src/charts/{TimeSeries,Others,FrameViz}.tsx` into the pack (the primitives `math.ts`, `styles.ts`, `frame.ts`, `charts.css` stay in the kit and are re-exported as `@nebula/ui/viz-kit`; the old `@nebula/ui/charts` exports `FrameViz` and the five components for one minor as a thin shim over `VizHost`, then delete at G3), `docs/CHARTS.md` rewrite, provisioning default for new tenants. Wave 1 types (X28.4): timeseries (line, area), bar (vertical, horizontal, grouped, stacked, percent), pie/donut, stat, gauge, goal, table, heatmap. Sub-agent split inside the lane: (3a) timeseries+bar, (3b) pie+gauge+goal+stat, (3c) table+heatmap. Also `extensions/viz-text/**` (markdown, tagcloud) and `extensions/viz-controls/**` (controls) as the same shape, so 3d and 3e. Tests: each type passes `conformViz` from lane 6 (until it lands: the spec tests in the pack).
  - [ ] X28.6 Lane 4 (Dashboards: model v2, panel editor, page migration; size L, starts at G1, uses `VizHost` at G2). Owns `extensions/dashboards/**`, `extensions/_shared/src/models.ts` and a new `extensions/_shared/src/panel-model.ts` (panel `viz: {type, version, options}`, `queries[]`, dashboard v2 envelope with `requires`, v1 to v2 in memory mapper), `extensions/explorer/**`, `extensions/metrics/**`, `extensions/trace/**` only for the swap of `FrameViz`/charts to `VizHost` (no other change), the editor (type chooser from `registry.list` ranked by `score`, options form rendered from `editorSchema`, live preview, query field in place of raw JSON (X25.13), variables (M8.10), dashboard banner for panels that need a pack), dashboards stored in the `tenant` scope for shared templates and `user` scope for personal ones, and the new extension point `dashboards.template` (id `dashboards.template`, version 1.0.0; contribution `{id, title, description, requires: [type ids], datasetKinds, path}`; the Dashboards empty state lists "Start from a template" and offers Install). Publishes the point schema early (it is the interface lane 5 builds on). Tests: `tests/ui/dashboards*.spec.mjs`, unit tests for the mapper, fallback visible with the pack disabled.
  - [ ] X28.7 and X28.8 Lane 5 (out-of-the-box content and import; size M, starts after lane 4 publishes `dashboards.template`, importer mapping can start at G1). Owns `extensions/sample-data/**` (contributes the templates: `otel-red`, `otel-logs-overview`, `otel-host-process`, panel JSON under `extensions/sample-data/templates/*.json` using only wave 1 type ids; after an install the success state has "Open dashboards"; install can also create the dashboards in tenant scope through the Dashboards point, idempotent, removed with the dataset), `core/sampledata/**` and `core/server/sampledata/**` only for template metadata that names the series/fields the panels query, `core/migrate/dashboards/**` (OSD and Grafana importers map `visState.type` and panel `type` through type `aliases`; unknown types become placeholder panels `viz.type = <alias or original id>` with a `requires` entry), `docs/SAMPLE-DATA.md`, `docs/MIGRATION.md` additions. Tests: Go unit with golden dashboards, `tests/e2e` that a fresh tenant plus sample install shows three dashboards.
  - [x] X28.9 Lane 6 (scaffold, conformance kit, then wave 2 fan-out; size M for scaffold, L for wave 2). Owns `packages/testkit/src/viz.ts` (`conformViz`, fixtures loader, `@nebula/testkit/viz` export), `cmd/nebula/ext_new_viz.go` (`nebula ext new --kind viz`), `templates/viz-pack/**` (repo layout of ADR 0002 section 12, CI workflow, size budget), `docs/EXTENSIONS-VIZ.md` (authoring guide), size budget enforcement in `nebula ext build`. Then X28.5 (wave 2) as three parallel sub-agents, each owning only its pack directory, after G2: (6a) `extensions/viz-flow/**` (sankey, treemap, state-timeline, gantt, topn, histogram, scatter, bar-gauge), (6b) `extensions/viz-geo/**` (region-map, coordinate-map, maps, geomap; bundled basemap and region sets; tile host allowlist) and `extensions/viz-logs/**` (saved-search, log-volume), (6c) `extensions/viz-advanced/**` (tsvb, vega, timeline, visbuilder, each with a custom editor; Vega without URL data and without `eval`). Each wave 2 type must pass `conformViz` and add its row status in `docs/VISUALIZATIONS.md` (only that pack's rows).
  - Ordering: lane 1 first (G1 type-only skeleton, then the registry and server), lanes 2, 3, 4, 6 start at G1 against the fixtures and fakes; G2 merges lanes 1 and 2; lane 5 starts when lane 4 publishes the template point; wave 2 (6a to 6c) starts at G2 and needs lane 6 conformance kit; G3 (pages on `VizHost`, built-in types deleted from core) closes X28.3. Shared files that two lanes could touch (`scripts/build.mjs` import map: lane 2 only; `api/openapi.yaml` visualizations area: lane 1 only; `docs/VISUALIZATIONS.md`: lane 2 for "Host", pack rows by their pack lane, otherwise lane 1; `AGENTS.md` repo map: each lane adds its line in the same commit as its first merge, conflicts resolved by rebase).

### Review pass 41 (X28 contract; feedback/20261227-pass41.md)
- [x] R41-01 (major) `ctx.viz.impl(id)` leaks another type's implementation to any extension: remove `impl` from the per-extension facade, host-private accessor only, freeze a bound wrapper at register(), register only for ids the resolved list says the extension owns
- [x] R41-02 (major) third-party viz packs see all rendered frames with no approved permission: add the `viz:render` permission (shown in the approval dialog, granted by default only to first-party signed packs), and X28.10 run non-first-party packs in a sandboxed iframe (no allow-same-origin, connect-src none, frames by postMessage)
- [x] R41-03 (major) id-clash check covers only the local-registry install path: one hook on every install, update, rollback (extstore too); the earlier-installed signed or first-party owner wins, a clash on update is refused
- [x] R41-04 (minor) alias claims: a pack cannot claim another pack's id as alias; duplicate aliases rejected at install
- [x] R41-05 (minor) optionsSchema compile must deny all loaders except nebula:// (no file: $ref), also for point schemas
- [x] R41-06 (nit) validateVisualizations: id format, title length, alias count, bundle and preview paths; surface audit errors; cross-process lock
- [ ] X28.10 sandboxed iframe host for third-party visualization packs (pairs with R41-02)

### X29 Security first (user request 2026-12-27)
- [ ] X29.1 Design security review: threat model template and checklist (docs/SECURITY-DESIGN-REVIEW.md); every ADR gets a threat model section; review ADR 0002 and the extension architecture now, hole list ranked, architecture changes proposed
- [ ] X29.2 Static scanner (`core/secscan` + `nebula ext scan` + `scripts/security-scan.mjs`): rules for manifests (permissions, csp, bundle hashes), JS bundles (eval, Function, dynamic import, innerHTML/outerHTML/insertAdjacentHTML/document.write, document.cookie, localStorage, postMessage without origin check, window.top/parent, fetch/XHR/WebSocket/sendBeacon to external hosts, prototype pollution, string timers, service workers, base64/obfuscation), Go (gosec/govulncheck if present, SSRF, path traversal, SQL/command injection patterns), dependencies (npm audit offline db, go.sum), secrets; SARIF output; severity; allowlist with justification
- [ ] X29.3 Scan gates: runs in `npm test` (test:security), CI, extension install/update/store admission (block on high, warn on medium, result stored and shown in the approval dialog), and re-scan of installed extensions on rule updates
- [ ] X29.4 AI scan: prompt pack (docs/security/ai-scan/*.md), runner `scripts/security-ai-scan.mjs` (local, opt-in, uses an operator-provided model command, never in CI by default), structured findings schema, diff mode, prompt-injection-safe handling of scanned code; findings feed feedback/INDEX-style reports
- [ ] X29.5 Policy: any hole is fixed immediately including architecture; vulnerable extension versions are revoked and their authors told to redo (docs/SECURITY-POLICY.md: severity, SLA, revocation, re-sign, advisory file, `nebula ext advisories`)
- [ ] X29.6 Reviewer duty: every reviewer pass includes a design security review of new designs and runs both scans; scan results are a section of the pass report

### X30 Help extension and quick tours (user request 2026-12-27)
- [ ] X30.1 `nebula.help` extension and a core `contributes.help` point (topics with id, title, route match, sections, video refs; extensions contribute their own topics; core names no page); `ctx.help.open(topic, section)`; a help page with search, sections, deep links, back to the page; opened from a top-bar Help button (contributes.topbar) and `?` shortcut; works light/dark/390; safe markdown only (no raw HTML)
- [ ] X30.2 Each page links to its help: Migration, Explorer, Metrics, Traces (and the other core pages) get a contextual "Help" link to their topic and section; commands `help.open`
- [ ] X30.3 Quick tour videos for Migration, Explorer, Metrics, Traces: `scripts/record-tours.mjs` drives the real UI on fake data with Playwright recordVideo, captions burned in or as WebVTT, 30 to 90 s, compressed webm (size budget per video), no autoplay, controls, transcript text next to each video; re-recordable in one command; a test that the tour script still completes (fails when UI drifts)
- [ ] X30.4 Security of help: media and docs same-origin only (CSP media-src 'self'), no external embeds, no raw HTML in help content, scan with X29 rules; help topics from third-party extensions rendered as sanitized markdown

### X31 Parallel test runner (user request 2026-12-27)
- [ ] X31.1 Design (docs/TEST-RUNNER.md): group manifest (`tests/groups.json`: id, command, needs, produces, resources, weight, shardable, retries policy), DAG scheduler, isolation (per-run temp dist dirs via env, random ports, own HOME/tmp, no shared mutable files such as dist/shell), load-aware concurrency, flake policy (retry only named specs and report them), what stays serial and why
- [ ] X31.2 Runner `scripts/test.mjs`: `npm test` runs all groups in parallel by DAG, `npm run test:group -- <ids>`, `--changed` (affected groups from git diff and the repo dependency graph in core/dev/graph), `--jobs N`, `--fail-fast`, per-group logs under reports/, one summary table with timings, JSON and JUnit output, exit code = any group red; serial reference kept as `npm run test:serial`
- [ ] X31.3 Make groups safe to run concurrently: isolate shell/ext build outputs (unit tests no longer wipe dist/shell), size tests read their own build, Playwright and Go e2e use random ports and temp dirs, Go packages parallel with build cache
- [ ] X31.4 Shard the slow groups: Playwright ui (`--shard`), Go packages by weight (wasmhost, core/dev slow ones), vanilla; target full green run time at least 2x faster than serial on this 16 vCPU box, measured and recorded in docs/perf
- [ ] X31.5 CI uses the same groups as a matrix (one job per group) with the runner's summary; parity check that serial and parallel run the same test ids

### Review pass 42 (feedback/20261227-pass42.md)
- [ ] R42-01 (major, design) viz frame CSP: serve the sandbox frame from a dedicated URL (`/_shell/viz-frame.html`) with `CSP: sandbox allow-scripts; default-src 'none'; script-src <explicit hash/nonce>; connect-src 'none'; frame-ancestors 'self'`; shell `frame-src` limited to that exact path; never loosen the shell CSP; fix ADR 0002 section 10.1
- [ ] R42-02 (major, design) close egress: bootstrap that deletes network globals (fetch, XHR, WebSocket, EventSource, RTCPeerConnection, sendBeacon, navigator.* senders) before the pack loads, `X-DNS-Prefetch-Control: off`, `frame-src 'none'` inside the frame, test that self-navigation is blocked by the shell frame-src; record the residual risk and keep viz:render default deny for unsigned packs
- [ ] R42-03 (minor, design) frame messages untrusted: validate emit/action/options.patch; export bytes as Blob download or built data: image only (never SVG in the DOM); bind the port handshake to contentWindow and close it on reload; deep-freeze or clone frames before the in-realm mount
- [ ] X30.5 Tour source format (user reference: Archify): `tours/*.tour.json` with schema (steps: caption, target selector or command, action, wait, duration), validator with stable rule codes, the recorder replaces a video only after the tour validates and completes; story mode in the help page (timeline, captions, step-by-step, keyboard, reduced motion) driven by the same source, so the video, the captions and the interactive walkthrough never drift
- [ ] X30.6 One-page explainer per help topic (conclusion first, one panel per question) and a workflow or architecture diagram per feature (Migration, Explorer, Metrics, Traces), authored as typed source, rendered offline in light/dark, a11y text alternatives

### X32 Security hardening from the first design review (docs/SECURITY-DESIGN-REVIEW.md; user rule: fix any hole at once, architecture included, extensions redo)
Note: the review calls these X30.n; renamed X32.n here because X30 is the help extension. S-ids are the review's hole ids.
- [ ] X32.1 (BLOCKER, now) S-001 extension asset serving: authenticate and tenant-check `/ext/`, `sandbox` CSP + `nosniff` + CORP on every response, type allowlist, refuse html/svg/xml at install and serve, never sniff; e2e tenant B and anonymous get 404, navigating to an asset cannot read cookies
- [~] X32.2 (BLOCKER) S-002 sandboxed runtime and bridge. **First slice DONE 2026-12-28 (visualization packs):** core owned frame document `/_sbx/frame/<rev>/frame.html` (own CSP, runtime pinned by hash, opaque origin, `viz.sandbox`, `viz.sandbox_origin`, `viz.sandbox_shell_origin`), iframe `sandbox="allow-scripts"`, validated MessageChannel bridge (schema, size, rate, strikes, heartbeat), extension-bound capability tokens (`mintExtensionToken`, `x-nebula-ext-token`, server derives the extension id from the token, closes S-003/S-034 for sandboxed extensions), VizHost path for non-first-party packs, third-party packs enabled by default when the sandbox is on, NEBULA-SA-2026-0007 (active), tests: `core/server/sbx`, `core/server/extkv/exttoken_test.go`, `tests/unit/sbx-bridge.test.mjs`, `tests/ui/viz-sandbox.spec.mjs`. **Remaining as new tasks:**
  - [ ] X32.2b (L) non-viz extension kinds in frames (pages, panels, commands, `web.isolation: "iframe"` as the third-party default), shell side proxies for `ctx.api`, `ctx.ui`, `ctx.points`; `engines.runtime`; legacy compatibility mode with a deadline; all third-party extensions rebuild, bump, re-sign
  - [ ] X32.2c (M) the permission to operationId map (`x-nebula-ext-permission` in the spec, replaces the single `x-nebula-ext-token` flag), per call audit `via` (extension id and token id on every call made with an ext token), per extension token scopes from granted permissions
  - [ ] X32.2d (M) bundle integrity on the sandbox path: `web.integrity` in the manifest and signature (X32.8), the shell compares the fetched bytes to the approved digest before sending them to a frame
  - [ ] X32.2e (S) server side `viz.frame.killed` audit (shell reports a kill through `POST` to a new audit endpoint or the journey channel), tenant policy `viz.third_party` (`off|signed-only|any`) and per datasource "first-party packs only"
  - [ ] X32.2f (S) separate listener or documented reverse proxy recipe for `viz.sandbox_origin` in `deploy/`, public suffix list for the registrable domain check, e2e with two origins (cross-site) and a Playwright cross-process busy-loop test
  - [ ] X32.2g (M) first-party packs in frames behind a flag (same bridge), `ctx.viz.worker`, tiles through the host, WebRTC egress canary (X32.17) and the `window[0]` nested frame residual (R42-02), token key rotation and shared key for multi node (`ext.token_key`) test
- [~] X32.3 (BLOCKER, partial: the token machinery it needs exists since X32.2 slice 1: `sbx.Minter`, `x-nebula-*` operation flags, `AuthExtBound` is automated so step-up and approval rules treat it as non-person; step-up itself not built) S-002 step-up (WebAuthn, password fallback in a shell dialog) bound to operation digest for the sensitive operation list, `x-nebula-step-up` in the spec
- [ ] X32.4 (major, now) S-003 storage ownership enforced server side (`kv:read:<id>`, shared keys, audit cross reads)
- [ ] X32.5 (major) S-004 signer pinning and namespaces (id+key pin, rotatesTo, signer_changed refusal, namespaces, first-party prefixes)
- [ ] X32.6 (major, now: items 2 and 3) S-005 revocation model: sticky revocations, mandatory signed index outside file:, then ranges, key revocation, minSafeVersion, revocation.changed kill switch, advisories feed, `nebula ext advisories`
- [ ] X32.7 (major) S-006 shell realm and secrets: freeze platform prototypes, secrets display and step-up outside the document, no sessionStorage bearer in production
- [ ] X32.8 (major) S-007 integrity: `web.integrity` in manifest and archive signature, import map integrity, `nebula ext verify`, periodic verification
- [x] X32.9 (major) DONE 2026-12-28 with the X32.2 first slice (frame runtime for packs, third-party packs run in frames, fail closed when `viz.sandbox` is off; first-party packs stay in-realm until X32.2g) S-008 viz isolation: frame runtime for packs (ADR 0002 section 15; supersedes X28.10 and R42-01..03), fail closed for third-party packs until frames exist
- [ ] X32.10 (major, now) S-009 one install check on all paths, ownership order, revoked never owns (R41-03 done in part)
- [ ] X32.11 (medium) S-010 CSP and Trusted Types (nonce import map, no inline style, Permissions-Policy, CORP, DNS prefetch off)
- [ ] X32.12 (medium) S-011 attribution of extension text in shell chrome
- [ ] X32.13 (medium) S-012 agent surface: ignore extension `safe`, scope ceiling for agent runs, approvals for tenant-wide writes, guarded dialer for MCP/OIDC/registry fetches
- [ ] X32.14 (medium) S-013 OAuth dynamic registration limits (expiry, caps, consent shows redirect host)
- [ ] X32.15 (minor, now) S-015 schema loader deny-all (R41-05 done) and S-019 production refuses dev defaults
- [ ] X32.16 (minor) S-017 package structure rules; S-018 audit failure fails sensitive ops, transactional viz settings
- [ ] X32.17 (medium) sandbox e2e suite (egress canaries: HTTP, DNS, WebRTC, navigation; flood and heartbeat; clickjacking; flags; hash mismatch)
- [ ] X32.18 (medium) second review pass: WASM limits, vault, OIDC, connectors, Explorer/Trace/Dashboards, supply chain, deploy
- [~] X32.19 (major, now) DONE in part (redaction pass, `model_egress` audit row with payload hash, `agent.send_page_context` default off, advisory NEBULA-SA-2026-0003; remaining: `agent.base_url` change behind admin step-up, X32.2/S-002) S-025 interim hardening of the existing agent egress before the AI gateway: one redaction pass on the final prompt (context providers and tool results too), an audit row per model call (tokens, payload hash, no text), `agent.base_url` change needs admin step-up plus audit; confirm the reasoned finding by reading `core/server/agent` first (size M)

### Review pass 43 (feedback/20261227-pass43.md, review of the security design review)
- [ ] R43-01 (major, plan) S-003 storage ownership cannot be enforced server side while all in-realm extensions share one session cookie: ship audit + namespacing now, real enforcement with S-002 extension-bound tokens (X32.2), with a forged-extId test
- [ ] R43-02 (major, plan) S-005 revocation needs authority scoping: honour a revocation only if signed by the operator advisory key or the key pinned for that extension id; a registry's own revocations only inside a namespace the operator granted it; `nebula.` namespace hard-coded to the first-party key; no registry can kill first-party ids or another publisher's key
- [ ] R43-03 (major, plan) S-012 agent surface raised to Major: taint rule (any write or egress tool call needs approval with provenance once untrusted data is in the model context), model output rendered with no active markup, injection test set in CI (X32.13)
- [ ] R43-04 (minor) frame `link` message cannot rely on a shell-seen gesture (clicks inside the frame are invisible to the shell): redesign (user activation relayed by the frame, shell confirms)
- [ ] R43-05 (minor) SVG export never sanitized and inlined; Blob or <img> only
- [ ] R43-06 (minor) authenticated /ext/ cache headers become `private` (revisits R13-02)
- [ ] R43-07 (minor) sandbox origin must be a different registrable domain; session cookies carry no Domain attribute (enforced check at startup)
- [ ] R43-08 (nit) block service-worker registration from /ext/ and name the WebRTC residual in ADR 0002 section 15
- [ ] R43-09 (nit) doc contradictions (public bundle versus S-016, copy versus transfer) and a per-page frame cap

### Review pass 44 (feedback/20261227-pass44.md, X32 now-lane review)
- [x] R44-01 (major, advisory NEBULA-SA-2026-0002) third-party viz packs blocked until the sandbox exists: `viz.Service.List` marks a pack `blocked` ("needs sandbox support") unless first-party. First-party = manifest `coreExtension` and an id in `nebula.`, and the copy comes from the operator's own extension directory, an operator (platform) source, or a release signed by the compiled-in first-party key (`Extension.FirstParty`, `extstore.Service.FirstParty`); the claim in a manifest alone never counts. Source builds (empty first-party keys) and the test site (the three `nebula.viz-*` packs installed unsigned from the operator catalog) keep working. Operator key `viz.allow_in_realm_packs` (default false, `NEBULA_VIZ_ALLOW_IN_REALM_PACKS`, docs/CONFIG.md) is refused at start without `--dev` or test mode and warns loudly when on; the e2e and H-9 fixtures set it. The `viz:render` approval text for non-first-party packs says it runs with the full session until the sandbox exists. Tests: core/server/viz (blocked by default, first-party passes, no id ownership), core/server/extstore (provenance), tests/views, tests/ui/viz-packs and viz-isolation specs (default closed). The frame runtime (X32.9) removes the key.
- [x] R44-02 (minor) `nebula_ext_token` cookie: server-set (`POST /ext/_session`, HttpOnly, SameSite=Strict, Path `/ext/`, 8 h), `DELETE /ext/_session` on sign-out and when the shell has no token, a script-written fallback only for older servers (also 8 h), and a cross-tab notice when another tab with a different token replaced it (the cookie is per browser, so one token per profile in token mode; documented in docs/INTERFACES.md). Production uses session cookies and never has this cookie. Not done: refusing by tenant on the server (a request for `/ext/` carries no tenant besides the cookie's; asset addresses are per tenant content, so a wrong-tenant cookie mostly yields 404, not another tenant's data).
- [x] R44-03 (minor) pinned-key revocation is scoped to the key: rule 3 revocations are stored in `revocations_scoped` with the key id and apply only to tenants whose installed version that key signed (`RevokedFor`, checked on serve, load, install, update, rollback); fleet-wide only through the advisory key, the first-party key or a namespace grant.
- [x] R44-04 (nit) `scanMode` on the store policy and a persistent notice in the Extensions settings when it is not `enforce`; "scan passed" never reads as "safe" (the dialogs and the unsigned acknowledgement say a scan is a screen, not proof).
- [x] R45-01 (minor) help topic provenance: `HelpTopic.extensionId` plus `firstParty` (the server verdict, carried in the boot payload as `firstParty`, never the id or a manifest claim); `helpTopicsFromManifests` lets first-party extensions claim ids first, `forRoute` prefers a first-party match, the Help viewer shows "Added by <extension>" on third-party topics. Tests in `tests/unit/help.test.mjs` and `core/server/httpapi/help_media_test.go`.
- [x] R45-02 (nit) `.webm` served from `/ext/` only when `extensions.Service.AssetFirstParty` (coreExtension, nebula. id, trusted provenance) says so; `.vtt`/`.md` are inert text and stay open. `media-src 'self'` unchanged. Test `TestWebmOnlyFromFirstPartyExtensions`.
- [x] R45-03 (minor) `extsrc.Manager.AddPlatform` refuses a name any tenant already uses for a source (`TenantNameChecker`, implemented by `extstore.Service`), so `sourceTrust` (name based) cannot promote a tenant source. Test `TestAddPlatformRefusesNameOfTenantSource`.

### X25 pass 4 (UX-REVIEW-3.md section 14; evidence docs/ux/review3/shots/P4-* and video-p4/)
- [x] X25.34 (major) P4-01 Dashboards Add panel dialog opens with a red "Something went wrong" banner; the new panel shows the same error with a Retry that cannot succeed: sensible default query and state per data source, no error before the person runs anything (Done: a new panel runs nothing until the person edits or presses Run preview (hint "Choose a query to see a preview"); a failing preview is explained inside the dialog with Details and Run again; a rejected query (bad_request, 4xx) on a panel offers Edit panel instead of Retry (`canRetry` in `extensions/_shared/src/plain.ts`); `tests/ui/dashboards-p4.spec.mjs`)
- [x] X25.35 (major) P4-02 switching the data source keeps the old query as raw JSON, error stays: reset or translate the query on source change, show the language of the source, query field not JSON (Done: the seed waits for the chosen source type (it used the previous type's starter), Prometheus starts with a valid `{type: range, expr: up}`, the previous query keeps the keys the new schema also has, the query field is text labelled with the language (PromQL, SQL))
- [x] X25.36 (major) P4-03 fallback panel names packs by raw id and shows Install when the pack is only turned off: human names, Turn on for admins when disabled, Install only when missing, a clear message for non-admins (Done: `typeName`/`packName` in `@nebula/ui/viz`; fallback and banner say "Markdown is part of Text visualizations, which is turned off", Turn on for admins, Install only when missing, "Ask your admin" otherwise)
- [x] X25.37 (major) P4-04 pie from a Prometheus range query makes one slice per timestamp instead of per series; heatmap shows No data on the same query: shape the frames per type (instant reduce, series split) and re-verify on the real dev data source (Done: pie takes one slice per series of a range query (new option `reducer`, default last), stat names tiles by the labels that differ, heatmap draws series x time (240 columns, 60 rows max); checked on nebula-dev-prometheus (go_gc_duration_seconds: 5 slices, 1200 cells))
- [x] X25.38 (minor) P4-05 disabled Save in view mode looks pending; P4-06 type picker is a flat select (icons, groups, search, previews); P4-07 first chart starts ~540 px down at 390 (banner and wrapped time-range card) (Done in part: P4-05 Save only while editing or with changes; P4-06 type picker grouped by category with a search box above 8 types (icons and previews not done); P4-07 shorter banner and no time range caption at 480 px (first panel y 540 to about 446 in the test, the Refresh button still wraps))
- [x] X25.39 (minor) P4-08 install dialog shows viz:render text but no scan sentence: show the scan result (clean, warnings, blocked) in approve and update dialogs (Done: `scanSentence` (`shell/views/logic.ts`) always shows a sentence in the Store install dialog (when the scan runs) and the approve and update dialogs (result, or that none is stored), as a wrapping note instead of a pill)
- [x] X25.40 (regression R8) the "N new feedback" toast stays over page and dialogs and says "Admin section", which does not exist (Done: toast text says "in the sidebar", holding a toast under the pointer is capped at 3x its time)
- [ ] X25.41 (minor) touch targets: 17 of 32 screens at 390 have a control under 40 px (Dashboard editor and panel editor 18 px); Home empty 19%, Settings tokens 19%, Extensions installed 19% content share at 1440
- [ ] X25.42 (R7) configurability and consistency scores fell (3.3 to 3.0 and 3.6 to 3.4): audit the new surfaces against the kit
- [ ] X25.43 step counts unchanged: X25.32 still open (add data source 4/5, install and enable 5/6, policy at 390 5, log to trace at 390 3, feedback via nav 4/5)
- [ ] X25.44 runner: install Help and the viz packs in the runner EXTS list, add flows for Help, the panel editor and fallback panel, the scan sentence, and the Dashboards template flow
- [ ] X25.45 scope gap: review Help, story mode and tour videos once nebula.help is merged (pass 5)

- [ ] R46-01 (nit, accepted): log a warning when the AddPlatform tenant-name check is skipped because the config store lacks the TenantNameChecker capability (core/server/extsrc/manager.go).

## X33 Trace and span replay, user-journey telemetry, AI model extensions (user request 2026-12-27, docs/REQUIREMENTS.md)
Amended by X37.1 (`docs/EVALUATION-X33-X36.md`): journeys (P1) start after the authorization engine (`core.journey` is an owned type) and the harness; the AI gateway X33.3b may start earlier (closes S-024 and S-025 egress); the replay stage (X33.4c to f) waits for X32.2 and X32.9; RCA and AI consumers follow the gateway. Extensions here declare `engines.securityLevel` and pass `conformAccess`.
- [x] X33.1 Design done: `docs/adr/0003-replay-journey-telemetry-ai-models.md`, `docs/REPLAY.md` (journey convention v1 with JSON schema, redaction, replay and the stage), `docs/AI-MODELS.md` (AI model extension kind, gateway, root cause analysis); findings S-022 to S-030 in `docs/SECURITY-DESIGN-REVIEW.md` section 7a. Sizes: S under 1 day, M 1 to 3, L 3 to 7. Phases P1 to P5 in ADR 0003 section 11. User confirmations pending: ADR 0003 section 14.
- Phase P1: journey telemetry (no replay, no AI; depends on nothing open)
  - [x] X33.2a (DONE) (M) config `telemetry.journey.{mode,retention,sample}` (off in production, local in dev/test, tenant tighten only), `/v1/boot` field, `docs/CONFIG.md` regenerated; OpenAPI `POST /v1/journeys`, `GET /v1/journeys`, `GET /v1/journeys/{id}`, `DELETE /v1/journeys`; the JSON schema from REPLAY.md 2.3 embedded and validated by `core/server/spec`
  - [x] X33.2b (DONE) (L) `core/server/journey` module (`wire_journey.go`): strict validation, server side redaction (banned names and patterns), `nebula.source` and tenant stamping, per tenant SQLite store with retention janitor, size and rate caps, audit of reads, per person pause, OTLP conversion and export through `core/server/telemetry`; Go tests incl. cross tenant and canaries (S-022, S-029, S-030)
  - [x] X33.2c (DONE) (M) SDK `ctx.journey` (`packages/sdk/src/journey.ts`: step, fields, trackCommand, mode), permission `journey:emit`, manifest `contributes.journeyFields`; emitter with allowlist classes, batching and `sendBeacon`; unit tests
  - [x] X33.2d (DONE) (M) shell instrumentation (`shell/journey/`): route, command registry, dialogs, errors, traceparent parent = open step; indicator and pause; devtools "Journeys" panel in `local` mode
  - [x] X33.2e (DONE) (M) first-party extensions emit journeys (Explorer, Metrics, Trace, Dashboards, Extensions admin, Search) with registered fields and expectations per REPLAY.md 4.2; e2e: the Trace journey from real clicks is stored and canary values never appear
  - [x] X33.2f (DONE) (S) docs: `docs/TRACE.md`, `docs/DEVTOOLS.md` cross references, `docs/PERF.md` budgets, privacy page text
  - [x] X33.2h (DONE, review pass 48, R48-01 to R48-05) trust labels (`client-claimed`), codes only for targets and app, user removal erases journeys (`auth.Service.OnUserRemoved`, server mode refuses until wired), audit fails closed for reads of others, uniform answer for a foreign journey id, journeys in the permission matrix
  - [ ] X33.2g (S) P1 follow-ups left out on purpose (see `docs/REPLAY.md` section 12): OTLP conversion and export of journey spans (with X34), `contributes.journeyFields` in the manifest and server side field registry from manifests (with X32.2), steps for Search and Help, devtools "Journeys" panel, admin page for the stored journeys and the per field allowlist
- Phase P2: AI model extension interface (first party consumers and mock first; third party consumers wait for X32.2)
  - [x] X33.3a (S) DONE: S-025 confirmed in part (see SECURITY-DESIGN-REVIEW S-025), credential injection decided in AI-MODELS.md 5.1a. spike: read `core/server/agent` and `wasmhost`; confirm S-025; decide the credential injection host function shape; update AI-MODELS.md
  - [ ] X33.3b (L) `core/server/aigw`: pipeline of AI-MODELS.md 6.1 (policy, classify, redact, taint, budget, approval, call, post), adapters `anthropic-messages` and `openai-chat` moved from `agent/`, guarded dialer, usage and audit rows (hash only), config `ai.*`; the agent uses it
  - [ ] X33.3c (M) manifest point `contributes.aiModels` and `contributes.aiUse` (schema, validation, install dialog G1/G2), permissions `ai:provide` `ai:use` `ai:tools` `ai:admin`, `engines.ai`
  - [ ] X33.3d (M) SDK `packages/sdk/src/ai.ts` (`ctx.ai` models, generate, preview, usage; stream events), OpenAPI operations with `x-nebula-ext-permission`, bridge mapping, preview tickets
  - [ ] X33.3e (M) tenant policy and admin UI (allowlist, defaults, budgets, class ceilings, egress statements, test request), step-up on hook-up (needs X32.3 for step-up; password dialog meanwhile)
  - [ ] X33.3f (M) `extensions/ai-mock` (echo, scripted, fail) and the conformance kit `conformAiModel` (testkit) plus Go `aigw/conformance`; injection test set and canary tests in CI (S-024, S-026)
  - [ ] X33.3g (M) WASM provider path with credential injection (`http.send` host function), only after X33.3a; third party providers stay blocked until X32.2 and G1 egress statement exist
- Phase P3: replay
  - [ ] X33.4a (M) `x-nebula-replay` marks in `api/openapi.yaml` (default none, reads only) plus the CI test that enumerates the spec (no non GET, step-up, approval or write MCP operation may be `read`); step class computation in `core/server/journey` (spec map, command `destructive` flag, unknown is destructive)
  - [ ] X33.4b (L) `extensions/replay` Level 0: list, filters, timeline, expected vs observed diff, server span and log links, agent tools `list_journeys` `get_journey`, "Share as test" export; permission `journey:read`; e2e on the Trace fixture journey
  - [ ] X33.4c (L) replay token kind and `GET /v1/replay/{journeyId}/frames` (signed frame URLs), server refusal of non read operations, audit; requires X32.2 token machinery
  - [ ] X33.4d (L) stage runtime (`/_sbx/replay/<rev>/stage.html`, core code with pinned hash), driver, replay bridge, fixtures provider (`contributes.replayFixtures`), shell side sibling frame with slot clamp and label (S-028); requires X32.2 and X32.9
  - [ ] X33.4e (M) Level 1 in the replay extension: play, step, neutralised steps display, `fixture` and (operator opt in) `live-read` modes, banner, budgets
  - [ ] X33.4f (M) replay e2e: fixture journey with install, delete, save steps against a canary server (zero non read requests), egress canaries from stage and child, unlisted revision refused, revoked revision refused, clickjacking attempt, flood
- Phase P4: root cause analysis
  - [ ] X33.5a (M) `extensions/rca` evidence bundle builder (pure, deterministic, capped, evidence ids), sources per AI-MODELS.md 9.1, unit tests with fixture journeys and traces
  - [ ] X33.5b (M) confirm dialog (G5) drawn by the shell, `ctx.ai.preview`, hypotheses rendering with evidence ids and "unsupported" labels, no active markup, proposals as normal commands
  - [ ] X33.5c (S) entry points: Replay step, Trace page, agent `/rca <journeyId>`; budget badge; audit purpose `rca.explain`
  - [ ] X33.5d (M) injection and misuse tests (attribute payloads, oversized evidence, model refusal, budget exceeded), scripted model e2e
- Phase P5: ties and review
  - [ ] X33.6a (M) agent panel and AI chat use `ctx.ai` (the panel is a consumer; `agent.*` config remains the default model entry); remove direct provider calls outside `aigw` and add the source scan rule (S-024, requirement 8)
  - [ ] X33.6b (M) third party consumer and provider enablement after X32.2: forged extension id test, G1 to G6 end to end, `docs/EXTENSION-POINTS.md` and `docs/INTERFACES.md` updated
  - [ ] X33.6c (M) design review second pass of the built system (ingest, stage, gateway, audit), advisories, `CHANGELOG.md`, docs `docs/AI-MODELS.md` and `docs/REPLAY.md` switched from design to as built

## X34 Alerting, anomaly detection, notifications (user request 2026-12-27, docs/REQUIREMENTS.md)
Amended by X37.1: order is scheduler, service identities and the authorization engine first; webhook and email channels first, a chat tool later; anomaly detection is statistical first; every extension declares `engines.securityLevel` and passes `conformAccess`.
- [ ] X34.1 Design (ADR plus docs/ALERTING.md, docs/NOTIFICATIONS.md): rule model and evaluation (server side scheduler versus datasource ruler), alert states and history, silences and routing, anomaly detector interface (statistical first, AI model optional via X33), the core notification interface for channel extensions, tenancy, RBAC, secrets, egress, cost and load limits, security design review. Required rules (R47-08): notification channels are egress sinks (S-024 rules: named hosts through the guarded dialer, webhook SSRF protection with no redirects and no internal ranges, credential injection by host, redaction, audit with hash, third party off by default, templates without code execution or markup injection); alert silences and rule pauses need RBAC, a time limit and audit; notification storms bounded per tenant; AI anomaly detection only through the X33 gateway; agent tools that pause or silence are write tools under the R43-03 taint rule.
- [ ] X34.2 Core interfaces in `@nebula/sdk` and the server: alert rule and state types, notification channel point (`contributes.notifications`), scheduler, audit, permissions, conformance kit.
- [ ] X34.3 Alerting extension: rules editor from a panel or query, states, history, silences, test notification.
- [ ] X34.4 Notification channel extensions: webhook, email (SMTP), one chat tool; each separable, with a mock channel as the sample.
- [ ] X34.5 Anomaly detection extension: seasonal baseline detector and threshold-free alerts over metrics; detector interface so others can ship detectors; optional AI explanation via the X33 interface.
- [ ] X34.6 Ties: Home and Dashboards show alert state; the agent panel can list and silence alerts (approval needed); Help topics and a tour; sample alerts in the sample data extension.

## X35 Job scheduler, service identities, reporting (user request 2026-12-27, docs/REQUIREMENTS.md)
Amended by X37.1: service identities (X35.3) before the scheduler runs anything unattended; cloud scheduler adapters are an interface plus a mock until a real one is asked for; reporting starts with CSV and JSON, PNG and PDF only after a renderer isolation design is reviewed; identity lifetimes follow the level controls (C14).
- [ ] X35.1 Design (ADR plus docs/SCHEDULER.md, docs/SERVICE-IDENTITIES.md, docs/REPORTING.md): scheduler interface (job, schedule, run, retry, concurrency, history, missed-run policy, idempotency), implementation choice per tenant (built-in extension, cloud scheduler extensions such as EventBridge/CloudWatch, cloud cron), service identity model (service principals or roles, credentials in the vault, scoped permissions, authorization on every run, rotation and revocation, no impersonation of the creator), required run-as rules (R47-02, S-numbers to be assigned: binding needs explicit grant `serviceidentity:use:<id>` and step-up; effective scope is the intersection of identity and job kind scope; a job definition change triggers re-authorisation; jobs pause when the creator is removed or loses the role; cloud schedulers send only signed single use triggers with job id and run id and never hold the credential; credential checked server side on every use; per tenant quotas, concurrency and wall-clock limits), report rules (R47-08: recipient allowlist, external recipients need admin approval, content never exceeds what the report author could see, PNG/PDF only through a token-less, egress-free sandboxed renderer with a signed one-time data feed; pausing jobs needs RBAC, time limit and audit; agent pause tools fall under the R43-03 taint rule), how alerting (X34) and reporting use it, tenancy, limits, audit, security design review (S-numbers).
- [ ] X35.2 Core interface and server: job and schedule types in `@nebula/sdk`, `contributes.scheduler` (implementations) and `contributes.jobs` (job kinds) points, run-as service identity, authorization checks, audit, admin on/off and implementation choice, conformance kit.
- [ ] X35.3 Service identities in credential and user management: create, scope, rotate, revoke service principals; permissions encoded in the credential; admin UI; agent tools need approval.
- [ ] X35.4 Built-in scheduler extension (our implementation; admin can turn it off or replace it).
- [ ] X35.5 Cloud scheduler extension sample (EventBridge or cloud cron style adapter) to prove the interface is open; mock implementation as the sample and conformance target.
- [ ] X35.6 Reporting extension: scheduled reports and exports of dashboards and saved queries (PDF/CSV/PNG as feasible), recipients through notification channels (X34), run as a service identity, report history; sample reports; Help topic and tour.
- [ ] X35.7 Ties: alerting (X34.3) evaluates through the scheduler; Home shows job and report status; agent panel can list and pause jobs (approval needed).

## X36 Authorization, sharing and access control UI (user request 2026-12-27, docs/REQUIREMENTS.md)
Design done: `docs/adr/0004-authorization-and-sharing.md`, `docs/AUTHORIZATION.md`, `docs/SHARING.md`; audit `docs/AUTHORIZATION-AUDIT.md` (125 operations, generated by `scripts/authz-audit.mjs`, kept current by `tests/unit/authz-audit.test.mjs`); findings S-031 to S-048 in `docs/SECURITY-DESIGN-REVIEW.md` section 7b. Order matters: X36.2b first (a major), then X37.2a (the test harness, day one), then 2c, then the engine. Amended by ADR 0005 (X37.1): the engine carries the epoch vector cache, level gate and `Explain` of `docs/POLICY-ENGINE.md`; every task here carries the definition of done of `docs/TESTING-SECURITY.md` section 1; extensions and core services are re-implemented per `docs/POLICY-ENGINE.md` section 9.3 (X37.6b). User answers applied to ADR 0004 and `docs/SHARING.md`: no deny entries, everyone-can-edit by owner choice (admin policy `sharing.everyone_write` can forbid it; forbidden by the strict and hardened levels), credential for public docs by default, migration preserves behaviour.
- [x] X36.1 Design done (ADR 0004, AUTHORIZATION.md, SHARING.md, security review S-031 to S-048). Decisions awaiting confirmation are in the ADR sections 2, 5, 6 and 10.
- [ ] X36.2 Audit and make every route authorized (partial: the audit is done)
  - [x] X36.2a (S) DONE: coverage matrix `docs/AUTHORIZATION-AUDIT.md`, audit script and doc test; findings S-031 to S-036.
  - [x] X36.2b (S) DONE, NEBULA-SA-2026-0004: `x-nebula-secret-response` flag in the spec (`spec.Operation.SecretResponse`), `authorize` before the cache, `idemScope` key; tests in `core/server/httpapi/idempotency_security_test.go`. **FIX NOW, major S-031**: idempotency cache keyed by tenant, user, credential and operation; authorization check before the lookup; no replay for secret returning operations (`createToken`, `rotateToken`, `putAgentProviderKey`); regression test that fails on the old code; advisory entry and CHANGELOG line (major deadlines: contain 24 h, fix 72 h).
  - [ ] X36.2c (M) S-032: `x-nebula-authz` rule on every operation (types, action, id source, list, create), spec loader and `httpapi.Module` route table refuse a missing rule, `Server.execute` enforces it (initially mapped to today's scopes and the five hand written checks, no behaviour change), CI tests of AUTHORIZATION.md section 6 (1 to 6 and the runtime negative test 8), the `core/secscan` rule 7. Needs the types registry skeleton of X36.3a and the harness X37.2a (the route coverage test runs first as a ratchet, then enforces).
  - [ ] X36.2d (S) S-036 and S-034 interim (S-034 cannot be closed without extension bound tokens, X32.2; the install/approval and `kv:read` guard already applies): non admin `listRoles` shows own roles only; `/openapi.json` and `/llms.txt` need a credential unless `api.public_docs` (default off in production; forced off by the `standard` level floor, X37.4); `docs/ISOLATION.md` note on `X-Nebula-Ext`.
  - [ ] X36.2c (M) PARTLY DONE by X38.1 (interim rule `x-nebula-authz: { check }` on all 115 operations, explicit scope everywhere, `spec.CheckAuthz` enforced by `httpapi.New` and `core/server/spec` tests, the `/mcp` scope drift fixed; the matrix test `cmd/nebula/authz_matrix_test.go` runs every operation, MCP tool and route outside the spec against the real binary). REMAINING: the full rule below (types, action, id source, list, create), module route table, `Server.execute` enforcement, the `core/secscan` rule 7. S-032: `x-nebula-authz` rule on every operation (types, action, id source, list, create), spec loader and `httpapi.Module` route table refuse a missing rule, `Server.execute` enforces it (initially mapped to today's scopes and the five hand written checks, no behaviour change), CI tests of AUTHORIZATION.md section 6 (1 to 6 and the runtime negative test 8), the `core/secscan` rule 7. Needs the types registry skeleton of X36.3a.
  - [ ] X36.2d (S) (the matrix test pins `/openapi.json` and `/llms.txt` as anonymous 200 with a KNOWN GAP comment: change it to 401 in the same commit) S-036 and S-034 interim (S-034 cannot be closed without extension bound tokens, X32.2; the install/approval and `kv:read` guard already applies): non admin `listRoles` shows own roles only; `/openapi.json` and `/llms.txt` need a credential unless `api.public_docs` (default off in production); `docs/ISOLATION.md` note on `X-Nebula-Ext`.
- [ ] X36.3 Core authorization engine and API
  - [~] X36.3a (L) FIRST SLICE DONE, uncached (resources, grants, Can/Filter, audit, epoch; branch worktree-agent-a677b7d49456fca0e). REMAINING: AccessPredicate, Explain, level gate, cache (X37.5a), authz_history, local groups (X36.3b), `authz.cache_ttl`. `core/server/authz`: types registry, resources and grants tables (own SQLite module), `Can`, `Filter`, `AccessPredicate`, `Explain`, level gate (step 0), decision reasons and audit rows; ships uncached first and equal to the reference evaluator (X37.2a, T3 and T4 green), the cache is X37.5a; evaluation unit and property tests, mutation checks; `wire_authz.go`, config `authz.cache_ttl`.
  - [ ] X36.3b (M) groups (local, `idp:` import from login claims), roles and templates, bindings (replaces `group-mappings`, which stays as an alias for one release), last admin guard, escalation refusal; `/v1/access/*` in `api/openapi.yaml` with MCP read tools and CLI `nebula access`.
  - [ ] X36.3c (M) manifest `contributes.resources` plus schema and validation, permission `resources:<type>`, install dialog line, SDK `ctx.access` (`packages/sdk/src/access.ts`), WASM host function `authz.can`, route rules for guest routes (S-035), testkit `conformAccess` (with X37.6a), manifest `engines.securityLevel`, `docs/EXTENSION-POINTS.md` and `docs/INTERFACES.md`.
  - [ ] X36.3d (L) migrate stored data: extension documents to resources (owner, ACL, `tenant` scope as `everyone` read plus admin write), datasources, tokens, sessions, feedback; the role translation; `nebula access migrate --dry-run`; oracle test old versus new (S-045) built on the pure function of X37.2a and run again at each level raise; remove the old paths.
  - [ ] X36.3e (M) apply `can` to core types: datasources (allowlist becomes role permissions), tokens, agent sessions, feedback, flags and config, migrate jobs; `access-admin` and `auditor` templates; delegated admin tests; cross tenant negatives for every type.
- [ ] X36.4 Admin access control UI (`extensions/access`, `nebula.access`, core extension)
  - [ ] X36.4a (L) Who can do what matrix (by person and by resource), side panel, presets.
  - [ ] X36.4b (M) Groups and roles editor with template gallery; first run checklist; plain language warnings.
  - [ ] X36.4c (M) Simulator ("can X do Y on Z", "what can X see") and History tab with revert.
  - [ ] X36.4e (see X37.7) searchable access control: the "Access" search bar belongs to this page (`docs/ACCESS-SEARCH.md`)
  - [ ] X36.4d (S) Help topic and quick tour, a11y and size budgets, UX screenshots, docs.
- [ ] X36.5 Per-user sharing (amended: `everyone` write is an owner choice when the type policy allows it; the policy default is allowed at `open` and `standard`, forbidden at `strict` and `hardened`)
  - [~] X36.5a (M) PARTLY DONE for dashboards (private default, share API, Share dialog in the extension, policy `sharing.everyone_write`, migration with dry run and oracle). REMAINING: shell level `ctx.access.openShareDialog`, share chips, undo, activity list, Saved queries and spaces, admin orphan view. Share dialog in the shell (`ctx.access.openShareDialog`), share chips, "Who has access", undo, policy for `everyone`, activity list.
  - [ ] X36.5b (M) Dashboards, Explorer saved queries, spaces and the Search extension use resources (private default, Share on every list and page), orphaned resources view for admins, `docs/HELP.md` topic.
- [ ] X36.6 (M) Import OpenSearch Security roles, role mappings, action groups and tenants through the migration tool (M9) per AUTHORIZATION.md section 13: plan report, fail closed, tests with fixture `roles.yml`.
- [ ] X36.7 Ties (each lands with its feature, size S to M): journeys (`core.journey`, audited admin access, evidence filtering for replay and RCA, X33.2b and X33.5a), alert rules and silences (X34.3), jobs, reports and service identities with `use` and live run checks (X35.3, X35.4, X35.6), report delivery acknowledgement, agent tools and Search filter (S-043).
- [ ] X36.8 (L, later) Row and field level restrictions (DLS/FLS and masking) on datasource permissions, `capabilities.rowFilter` and `fieldMask` per connector (OpenSearch, ClickHouse, Prometheus labels), adversarial tests (S-047).
- [ ] X36.9 (M) Second security pass of the built system (every store read path, search, export, agent tools, jobs), advisories, `CHANGELOG.md`.

## X37 Security levels, policy engine, conformance, testing from day one, access search (user request 2026-12-27, docs/REQUIREMENTS.md)
Design done: `docs/adr/0005-security-levels-and-policy-engine.md`, `docs/SECURITY-LEVELS.md`, `docs/POLICY-ENGINE.md`, `docs/TESTING-SECURITY.md`, `docs/ACCESS-SEARCH.md`, evaluation and roadmap `docs/EVALUATION-X33-X36.md`; findings S-049 to S-060 in `docs/SECURITY-DESIGN-REVIEW.md` section 7d. Interpretation of the terse request is an assumption to confirm (REQUIREMENTS.md). Sizes S under 1 day, M 1 to 3, L 3 to 7. Every task here and in X33 to X36 carries the definition of done of `docs/TESTING-SECURITY.md` section 1.
- [x] X37.1 Design done (the documents above). User confirmations pending: ADR 0005 and the report's list of decisions (level names and floors, no break glass, new installs at `standard`, config lower than stored is ignored with an alarm, four eyes at `strict` raise and `hardened`, search scope for people).
- Phase P0: day one (first, nothing else in X36 to X37 starts before 2a)
  - [~] X37.2a (M) DONE in part: harness, reference evaluator, matrix, cross tenant, monotone and cache-equivalence helpers, legacy decision as pure function. REMAINING: `tests/authz/matrix/*.json` format, route coverage ratchet file. test harness: `core/server/authz/authztest` (world DSL, reference evaluator under 200 lines, random world and sequence generator with printed seed, injected clock, policy writer that records bumps, level setter), `tests/authz/matrix/*.json` format and checker, deny by default route coverage as a ratchet against today's scopes (`tests/contract/authz-ratchet.json`, may only shrink), first matrix files for today's behaviour (datasources, tokens, extension storage), extraction of today's decision logic as a pure function for the migration oracle, doc test for the invalidation test names
  - [ ] X37.2b (S) wire the groups into the serial chain as `npm run test:authz` and into `tests/groups.json` when X31 lands (ids in TESTING-SECURITY.md section 6); nightly long fuzz job and weekly `scripts/authz-mutate.mjs` job in CI
  - [x] X37.3a (S, FIX NOW, S-049 interim; done: `core/server/config/security.go`, list in `cmd/nebula/security_keys.go`, NEBULA-SA-2026-0005; no step-up exists yet so loosening is refused outright; `api.public_docs` joins the list in X36.2d) `patchConfig` refuses to loosen `api.public_docs`, `agent.send_page_context`, `extensions.allow_unsigned` (and other security keys on a list in the spec, `x-nebula-security-control`) without admin step-up (password dialog meanwhile), audit row with before and after, regression test; confirm the reasoned finding by reading `core/server/config` first
  - [ ] X37.3b (S, S-056) per level assertion list for test and debug surfaces; confirm what a production build exposes; test
- Phase P1: engine, levels, conformance (after X37.2a; engine tasks are X36.3a to 3e, listed here with their X37 additions)
  - [ ] X37.4a (M) `core/server/seclevel`: level table with MAC and triggers, audit events, anchor file outside `nebula backup`, `Load()` with max of valid sources, refuse start when nothing valid (R48-09: write `security.level.initial` at first start, `site_born_at_level` in the sealed record, refuse to start on a non fresh data dir whose record is missing; R48-10: public `/healthz` says only `degraded`), config/env lower is ignored with alarm and degraded health, floors in the config schema and `patchConfig`; levels `open` and `standard` first; tests T6 (every downgrade path), `FuzzLevelRecord`
  - [ ] X37.4b (M) impact report and shadow mode: `GET /v1/security/level/impact`, `security.shadow_level`, lockout check, report hash, raise API with step-up, four eyes, scheduled raise and cancel, atomic raise (counters, blocked extensions, paused jobs), CLI `nebula security level`, recovery token (R48-07: two tokens, single use, bound to the minting operator, no admin creation at strict or hardened without the level's step-up and four eyes; R48-08: four eyes keyed on the target level, one step at a time, impact report lists the admins who can still sign in); `strict` and `hardened` controls land with their dependencies; spec contract test that no operation lowers a level
  - [ ] X37.4c (S) restore and import stamp (R48-06: the bundle stamp is advisory, an import above the site level is refused or goes through the raise flow, only the host restore CLI into an empty state dir adopts a stamp, test that no import path changes the level): `nebula backup` and restore leave level tables alone; optional external witness (`security.witness`)
  - [ ] X37.5a (L) decision cache per POLICY-ENGINE.md sections 5 to 8 (epoch vector, shards, admission, negatives, staleness, fail closed, sampler and breaker), counters wired into every policy write path with the coverage guard; invalidation tests of section 6; benchmarks and the 20 percent gate; ships off by default for one release (`authz.cache`)
  - [ ] X37.5b (S) decision log and metrics (reason codes, sampling by level, `authz_*` metrics), `Explain` API shared with the simulator
  - [ ] X37.6a (M) extension conformance: manifest `engines.securityLevel`, `blocked:level` state in the extensions service and admin UI, admission check, `nebula ext scan` rules `AUTHZ-ADHOC-OWNER`, `AUTHZ-OWN-ACL`, `AUTHZ-UNDECLARED-ROUTE`, `AUTHZ-USER-AS-PARAM` with fixtures, `conformAccess` in `@nebula/testkit` (shared with X36.3c), `tests/ext/conformance-authz.test.mjs` with the shrinking exemption list
  - [ ] X37.6b (L, split by component, batch of S to M) re-implementation of first party code per POLICY-ENGINE.md section 9.3: httpapi (X36.2c), extkv, auth, datasource, agent, feedback, wasmhost, extensions and registry, migratesvc, config and flags, vault; extensions dashboards, explorer, search, datasources, feedback, migrate, trace, metrics and the small ones (declarations and kit run). Each lands with its matrix rows, cross tenant tests and conformance
- Phase P2: operate and discover
  - [ ] X37.7a (M) access search API and MCP read tools (`/v1/access/search`, `/export`, `search_access`, `explain_access`, `search_access_history`, `list_actions`), query model, cursor, RBAC of the search, audit, limits, export job with step-up from `strict`, tests T11, `FuzzAccessSearchQuery`
  - [ ] X37.7b (M) search UI in `extensions/access` (four modes, chips, explain expander, saved searches, export), Help topic and tour, a11y and size budgets
  - [ ] X37.8 (S) Home card and admin Security page: current level, "what raising it would change", alarms (config ignored), quarterly reminder event; banner for `open`
  - [ ] X37.9 (M) second security pass of the built levels, cache and search (restore paths, backup tooling, multi node bound, export, agent tools), advisories, CHANGELOG, switch the design docs to as built
## X38 Permission matrix and performance numbers (user request 2026-12-27, docs/REQUIREMENTS.md)
- [x] X38.1 (M) Permission matrix test generated from `api/openapi.yaml`: every operation x anonymous, garbage, revoked and double-bearer credentials, viewer, editor, admin, an admin of another tenant, one token per single scope (below and exactly at the scope); denied calls leave the tenant's admin readable state unchanged; resource isolation (tenant, owner, datasource allowlist); every MCP tool by scope; routes outside the spec (`/ext`, login surface, test login, identity headers, tenant spoofing); expired token over HTTP in `core/server/auth`. Spec rule `x-nebula-authz` (interim) on every operation and `spec.CheckAuthz` (S-032 in part). Files: `cmd/nebula/authz_matrix_test.go`, `cmd/nebula/authz_harness_test.go`, `core/server/spec/spec_test.go`.
- [x] X38.2 (M) API suite in `cmd/nebula-bench` (`-suites api`): every GET and the main write endpoints at 1, 8 and 32 clients (smoke: 1 and 8, 0.4 s), RPS, p50/p95/p99, error rate; skipped endpoints are listed with the reason.
- [x] X38.3 (S) Cost of the authorization path: `BenchmarkAuth*` in `core/server/httpapi/bench_test.go`, budgets and a report table.
- [x] X38.4 (M) Page load time of every route in headless Chromium (`tests/perf/pages.mjs`): cold and warm, 1440 and 390 wide, light theme, 15 first-party extensions installed; ready, settled, LCP, bytes.
- [x] X38.5 (S) `tests/perf/report.mjs` renders `docs/perf/LATEST.md` (median of repeated runs), pattern budgets in `tests/perf/budgets.json`, docs in `docs/PERF.md`.
- [ ] X38.6 (S) Seed what the API suite cannot create yet (a signed-in feedback item, a visualization pack, a migration job, a registry) so the skipped endpoints are measured too.
- [ ] X38.7 (M) With X36.2c done: generate the matrix expectation from the full rule (type and action) instead of the scope, add per-role "forbidden but visible" cases (403 vs 404 rule of AUTHORIZATION.md section 5).
- [ ] X38.9 (S) `shell.gzipBytes` (whole embedded dist) is 272,533 bytes against the 150 KiB budget in `tests/perf/budgets.json` (the budget predates the shared kit chunks of X23): decide the budget (homepage critical path, which `tests/views/size.test.mjs` already gates) and fix the metric, or raise it with the reason. Also: `GET /v1/datasources/health` (115 to 180 rps) and `GET /v1/sampledata/export` (23 to 195 rps) are the slowest reads; `createDatasource` drops from 2,000 to 800 rps at 32 clients.
- [ ] X38.8 (S) Publish `docs/perf/latest.json` history on the perf page and compare page load time with a baseline per commit.

## R47 (pass 47)
- [x] R47-01 (major, design) confirm ticket bound to the shown payload: ADR 0003 requirement 16, docs/AI-MODELS.md section 6.4 (G5).
- [x] R47-02 (major, design) run-as delegation rules: docs/REQUIREMENTS.md X35 decisions, X35.1 line, docs/SECURITY-DESIGN-REVIEW.md section 7b.
- [x] R47-03 (minor) egress redaction widened (cookies, `pwd`, `pass`, `key`, `auth`, `private_key`, OAuth query values, quoted values with spaces, 40 character secrets); best effort stated in docs and the advisory. Tests `TestRedactReviewerForms`.
- [x] R47-04 (minor) `model_egress` audit fails closed for non local providers; agent audit table append-only (trigger) and hash chained; ADR 0003 STRIDE row corrected. Tests `TestExternalProviderIsNotCalledWhenAuditWriteFails`, `TestAgentAuditIsAppendOnlyAndChained`.
- [x] R47-05 (minor) datasource transport errors map to a fixed sentence plus request id, detail stays in the server log. Test `TestTransportErrorsDoNotLeakInternalAddresses`.
- [x] R47-06 (minor, design) default RCA evidence is the requester's own journeys: docs/AI-MODELS.md section 9.1, S-030.
- [x] R47-07 (nit) comment at run.go corrected (operator-only key).
- [x] R47-08 (minor, design) notification egress sinks, report recipient allowlist and renderer, silence and pause RBAC, agent taint rule: X34.1, X35.1, docs/SECURITY-DESIGN-REVIEW.md section 7b.

## UX review pass 5 (X25, 2026-12-27; evidence in docs/UX-REVIEW-3.md section 15, shots P5-*, videos in docs/ux/review3/video)
- [ ] X25.46 (major, P5-01) Help coverage: one topic per core page (Dashboards incl. editor and templates, Data sources, Extensions, Settings, Search, Sample data, Feedback); an in-page Help link on each; the plain index says "No guide for this page yet" and names the page.
- [ ] X25.47 (major, P5-02, P5-09) Templates: preselect the needed source, install in place (dialog) and return, reason on the disabled button, align the block, rename to "Start from a template".
- [ ] X25.48 (major, P5-03) Panel frame: buttons into a menu or overlay, body fills the frame, fallback shows its action and grows; legend for every series.
- [ ] X25.49 (major, P5-04, P5-14) Scan mode: one-line notice on Installed and Store, warning tone, dialog text per mode.
- [ ] X25.50 (minor, P5-05) Agent starters and context line: annotate what needs page data, name the withheld items.
- [ ] X25.51 (minor, P5-06..08) Help media: poster without spinner, durations from the file, no letterbox at 1440, caption outside the picture; search hits with breadcrumb; story step stays in view at 390.
- [ ] X25.52 (minor, P5-10) Panel editor: raw JSON behind "Advanced", Controls out of Charts, readable edit mode at 390.
- [ ] X25.53 (minor, P5-11) Toast once per session, never over a dialog.
- [ ] X25.54 (minor, P5-12, P5-13) Carry X25.41 and X25.42 (touch targets, step budgets) with the budget enforced in CI; runner flows and viz pack install in `ux-metrics.mjs` (Help link, `?`, story mode, templates, add panel per pack).

### Reviewer pass 49 (2026-12-28) — details in the review feedback file 20261228-pass49
- [x] R49-01 (fixed: `manifest.VizOnlyJSON`, `Extension.vizOnly`, `VisualizationPack.sandboxed`, mixed third-party packs blocked with `viz.MixedManifest`, shell follows the server, approval text, advisory NEBULA-SA-2026-0008, tests in core/server/viz and tests/views) (MAJOR, security first) The sandbox decision for a viz pack is made in the browser (`shell/app.ts` ~691) and only covers packs whose manifest is all visualizations. A third-party extension with a nav item or any other contribution loads in the shell realm with the full session while the server still reports its viz types as `frame`. Fix: server decides and exposes per extension; mixed third-party extensions get no `frame` viz types (or must be split); fix the stale `viz:render` approval wording ("until the sandbox exists"). Test with a hostile mixed-manifest fixture.
- [x] R49-02 (done) Security floors block routine enabling (`agent.send_page_context`, `agent.base_url_allow_hosts` can never loosen). Split tighten-only keys from enable-gated keys.
- [x] R49-03 (done) Deleting `security-floor.json` alone resets floors silently. Start degraded + audit when the file is missing but the site has history; authenticate the file.
- [x] R49-04 (done) tutorial-video `story.json` publishes step query/fragment (may hold tokens). Keep paths and query keys only.
- [x] R49-07 (done) Nested about:blank frame (`window[0]`) and WebRTC residuals: heartbeat check on `window.length`, MutationObserver kill, WebRTC canary test.
- [x] R49-05/06/08/09/10 nits (done): skill secret check on typed text, `serveDir` Host check and symlink escape; stale S-051 doc text and lower-level rebuild procedure in SECURITY-LEVELS.md; token mint ignores audit errors; short `ext.token_key` silently replaced; erasure hooks run before session revoke.
- [ ] R49-03b Check whether `server.dev` and `testmode.enabled` can be set on a non-loopback server (left open by the R49 fix); R49-07b add a separate WebRTC canary test (today only the `rtcType` check covers it); Playwright spec for the mixed-manifest third-party extension case.

### Reviewer pass 50 (2026-12-28) — authorization first slice; details in the review feedback file 20261228-pass50
- [x] R50-02 (first: contradicts the user's "preserve today's behaviour" answer) `transitional.go` makes all dashboards and queries visible to everyone through Search and GetShared/ListShared while the migration makes personal dashboards private. Make the shared-read paths follow the same rule as direct reads; extend the migration oracle to cover Search, GetShared and ListShared. FIXED/PINNED: reading the code and a new oracle test (TestMigrationOracleSharedReadPaths, TestSharedReadOfNewDocumentsFollowsTheEngine) found no widening for migrated data (Search lists only own personal documents and workspace documents; engine decides, same as direct reads); the shared-read result no longer depends on the transitional table for managed keys (`mShared`). No keep-visible option added (nothing becomes less visible).
- [x] R50-01 `extkv/managed.go` mPut answers a hidden "taken" 404 for an id owned by someone else but success for a free id: an existence oracle and id squatting. Answer identically (or generate server-side ids). PARTLY: collisions on create are audited (`extstorage.id_collision`) and rate limited (20 a minute); the answer for a taken id still differs from success for a free id, which is inherent while ids are chosen by the client. Real fix needs server-assigned ids or per-owner id namespace (open).
- [x] R50-04 setResourceGrant/removeResourceGrant use scope `write`: any write-scoped API token can share documents with everyone. Make them session-only or add a separate `share` scope. FIXED (session only, not MCP; advisory NEBULA-SA-2026-0009).
- [x] R50-05 Share dialog user lookup enumerates user names (ErrUnknownPrincipal vs success; the dry run writes no audit row; no rate limit). Uniform answer, audit, rate limit. FIXED (60 lookups a minute per person, audit incl. dry run, one answer).
- [x] R50-03 MigrateManaged runs in place at every start with no snapshot and no persisted report; colliding keys renamed `-mN` change URLs. Snapshot before, persisted report, run once. FIXED (ext_kv_snapshot, ext_kv_migrations, once at start via MigrateManagedOnce, renames audited and logged at warn; renaming itself is kept because dropping data is worse).
- [x] R50-06..10 nits: `sharing.everyone_write` is a business preference, not a one-way security floor; audit row is in a separate DB before commit (document "same transaction" honestly); Filter can return type-level actions such as "create" in the Can list; managed owner marker `r:` may collide with a user id `r:`; Create with opts.Grants must resolve grants through the Directory.

### Reviewer pass 51 (2026-12-28) — verified R50-02..10; details in the review feedback file 20261228-pass51
- [x] R51-01 FIXED (snapshot rows deleted by extension purge, `EraseUser` on the user-removed hook, `PurgeTenant`, retention key `extensions.migration_snapshot_retention` 30 days applied at start, `nebula access snapshot purge`; honest note: no tenant delete flow exists yet, so `PurgeTenant` has no caller; the saved migration reports name owners and keys and expire with the run but are not edited on user erasure) (first: privacy) `ext_kv_snapshot` keeps user dashboard content forever; extension purge (`extkv.go` ~114), user erasure and tenant delete do not touch it. Include it in erasure/purge/tenant delete, add a retention window and a purge command, regression test.
- [x] R51-03 = R50-01 residual FIXED (a taken id gets the same answer as a free one: stored under id plus random suffix, per person alias table `ext_kv_alias`, per process limiter removed, audit `extstorage.id_collision` kept for the operator; existing keys and URLs unchanged so no migration; residual: an admin's tenant scope create on an id held by someone's private document is still refused, admin only; a person who created a taken id sees the stored id in lists): the id oracle on managed create. Server-assigned ids or a per-owner id namespace; the 20/min limit is per process and several accounts multiply it.
- [x] R51-04 DONE (published time set to the commit time 02:10:14Z, the text states the R50-01 residual until R51-03 ships and that fixed[] stays empty until the release is cut; no version is tagged yet) Advisory NEBULA-SA-2026-0009: published time later than the fix commits; state the R50-01 residual instead of calling it fixed; fill `fixed[]` at release.
- [x] R51-06 VERIFIED NOT GATED, THEN GATED AS A GUARD RAIL (the Share dialog is in the dashboards extension and calls the grant operations through ctx.api, so nothing blocked an in-realm extension; now `ctx.api.fetch` refuses grant writes without the new permission `access:share`, SDK test with a hostile extension in packages/sdk/test/host.test.mjs, permission in schema, secscan, shell text and the dashboards manifest; honest residual: realm code can still call fetch directly with the cookie, the only real fix is X32.2 tokens or sandboxing; no first-party auto grant since Dashboards is not a coreExtension: an upgrade shows the permission as pending until an admin approves it) Confirm the shell gates session-only operations (grants) for in-realm extensions until X32.2 (tokens are blocked, but extensions in the shell realm run with the user's session).
- [x] R51-02 DONE (every managed key of a run is snapshotted under the same run id; the report is saved even when a run stops midway, with a `failed` field; tests with a second managed key and a failing one). R51-05 DONE (docs/AUTHORIZATION.md section 14, docs/SHARING.md section 6 and `nebula access` usage say rows that reappear after the marker need `nebula access migrate`). Original text: snapshot only the first managed key of a run (latent, one managed key today); legacy rows that reappear after the done marker (restore, old binary) stay invisible until a manual `nebula access migrate` — document it.
- [x] CHANGELOG (done, Unreleased section): if Search used to index other people's personal dashboards before X36.5a, say that this is a visible change.

### UX review pass 6 (2026-12-28) — docs/UX-REVIEW-3.md section 16; none of X25.46–54 was started (0 of 9); every pass 5 problem re-checked still reproduces
- [ ] X25.55 (MAJOR, P6-02) Sandbox frame: transparent background, theme and colour tokens through the bridge, height follows the panel. A sandboxed third-party viz pack draws on an opaque white box in dark mode. Evidence: docs/ux/review3/shots/P6-tp-approved-dark-390.jpg.
- [ ] X25.56 Share dialog polish (P6-05..07, P6-12): error next to the field with a hint, group/person suggestions, intro sentence follows the selected mode, wrapping rows at 390, readable disabled Add in dark, a Help topic for Dashboards and Share (P6-01). Evidence: docs/ux/review3/video/P6-share-dashboard-1440.webm.
- [ ] X25.57 Edit mode at 390: one title, one action row, Share and Export out of edit mode (P6-09). Evidence: docs/ux/review3/video/P6-panel-edit-390.webm.
- [ ] X25.58 Runner: flows for Help, `?`, templates, Share and the sandboxed pack; show skips as skips (the API token flow is skipped because the build answers 501); enforce `minTarget` in the ratchet (P6-10, P6-11).
- [ ] Pass 6 carries P6-01 (Help coverage), P6-03 (panel clipping), P6-04 (template flow), P6-08 (toast) into the open X25.46–54 items; do those first, they are older.

### Reviewer pass 52 (2026-12-28) — verified R51-01,02,04,05,06 and R50-01 (throttled oracle); details in the review feedback file 20261228-pass52
- [x] R52-01 FIXED (every new personal document is stored under a server key, the asked id is only the person's alias; create response, own list and key shape equal for taken and free ids, same writes and audit rows, regression `TestManagedStoredKeysAreOpaqueForTakenAndFree`; the access API resolves the alias so the dashboards extension needed no change; sharees see the stored key and the document's `id` follows it; honest residual: the stored key is visible to the people a document is shared with, that is by design; `extstorage.id_collision` became `extstorage.id_alias` with a `taken` detail for the operator only) (minor, first) R51-03 is only partly effective: the stored key `<id>-<6 random chars>` is visible in the create response (`mPut` rewrites the value `id`), in `mList`, and in the share dialog, so a person who creates `X` and sees `X-abc123` learns that `X` was taken; the collision path also does an extra insert and audit write (timing). Make stored keys opaque for everyone: always store under a server key, keep the asked id only as a per-person alias, or show the asked id in values and lists. Regression test compares create response, list and stored key shape for a taken and a free id. Dashboards must not assume the key equals its own `id` field.
- [x] R52-02 FIXED in the same commit as R52-01 (the denial is audited as `extstorage.tenant_create_denied`; the answer stays the engine's refusal because an admin cannot overwrite a document they cannot write; only an admin can reach this path) (nit) An admin tenant-scope create on an id held by someone's private document gets a hidden denial while a free id succeeds: audit the denial or give it the same treatment.
- [x] R52-03 FIXED (`isSharingWrite` resolves with `new URL` against the page origin and tests the decoded pathname; tests for dot segments plain and encoded, encoded slashes, double slashes, backslashes; still an SDK guard rail until X32.2) (nit) `isSharingWrite` in `packages/sdk/src/host.ts` tests the raw `path`, not the resolved URL: `/v1/x/../resources/t/i/grants` passes the regex and is then normalized by `fetch`. Resolve with `new URL` and test the pathname, with a test.
- [x] R52-04 DOCUMENTED, not redacted (docs/AUTHORIZATION.md "Migration reports": owner ids and keys stay until retention or `nebula access snapshot purge --all`; `PurgeTenant` still has no caller and the doc says the tenant delete flow must call it; no test can fail for a flow that does not exist yet) (nit) Saved migration reports keep owner ids and keys until the retention window ends (no document content): document it or redact on erasure. `PurgeTenant` needs a caller in a future tenant-delete flow.
- [x] R52-05 DONE except X38.9, which stays OPEN (all `uses:` pinned to SHAs with the version in a comment, each resolved from the API and checked; `.github/dependabot.yml` weekly for github-actions, npm and gomod; ratchet `tests/views/shell-gzip-ratchet.test.mjs` with baseline 284,190 B, budget unchanged at 307,200; honest notes: `anchore/sbom-action@v0` is a moving major tag so its SHA is the one at pin time, and the ratchet uses node zlib, not the Go bench, for its number; docs/CI.md) (nit) Pin GitHub Actions to commit SHAs (bump with dependabot or renovate); add a ratchet for the shell gzip budget (300 KB now) and keep X38.9 open.
