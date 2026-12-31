# Reference projects: what to adopt, what to skip

Task X11.1. User direction (2026-12-26, see REQUIREMENTS.md "Reference projects"): OpenSearch Dashboards is the **feature** reference (not its legacy or heavy design), VS Code is the reference for **hot extensions and sandboxing**, Grafana for **plugin and extension points**, other open source projects as useful.

Method and confidence. Written from working knowledge of these projects' public documentation and source layout as of roughly 2025; no live fetching was done for this revision. Everything is therefore a claim to be re-checked before it drives a decision. Marker legend: **(v)** well known and stable, low risk; **(?)** unverified detail or version-dependent, re-check against upstream docs before relying on it. Nebula status is taken from `docs/BACKLOG.md`, `schema/extension.manifest.schema.json` and `docs/ISOLATION.md` in this repo.

What Nebula is today, in one paragraph: a Go server with an OpenAPI-first contract (REST and MCP generated from one spec), tenant-scoped stores, a credential vault with envelope encryption, datasource connectors (Prometheus, OpenSearch, ClickHouse, S3, CloudWatch, Datadog), a signed `.nebulaext` store with permissions approval, per-tenant enable, hot-load, and revocation; a browser shell (Preact, Shadow DOM per extension, frozen built-ins, strict CSP); a wazero WASM host for server-side extension code; an agent gateway with a panel, approvals and generative UI; sample extensions (search, explore, dashboards, hello). Manifest contribution points today: `nav`, `datasourceTypes`, `mcpTools`, `commands`, `agentActions`, `agentComponents`, `agentContext`, `settings`; plus `permissions`, `dependencies`, `engines`, `web.isolation` (`shadow` or `iframe`, the latter planned).

---

## 1. OpenSearch Dashboards (OSD): feature matrix

Legend for the Nebula column: done = shipped, task id = planned in BACKLOG, none = not planned yet.

| Feature | What it does (OSD) | Nebula has / plans | Gap | Do NOT copy |
|---|---|---|---|---|
| Discover | Index-pattern bound log and document search: time picker, field sidebar with top values, histogram, document table with expandable JSON, saved searches, DQL/Lucene bar, (newer) PPL/SQL query-enhancement mode (v) | `nebula.explore` sample (M7.2), Explorer extension with PPL and SQL (M8.6) | Field sidebar, histogram brushing, doc expand, "surrounding documents", share-by-URL state | Index-pattern as a prerequisite object; the sprawling `data` plugin search-source abstraction; query state in a global app-state hash |
| Visualize / VisBuilder | Visualize: aggregation-based chart types (line, bar, pie, metric, table, gauge, heatmap, region/coordinate map, markdown, TSVB, Vega, TimeLine). VisBuilder: drag-and-drop field-to-chart builder (v) | M8.9 visualization components over frames; M8.10 panels save query + language + datasource + viz | A chart-type registry that extensions extend; a drag-and-drop builder is not planned | Aggregation-DSL-bound visualization editors (each viz type tied to ES aggs); five overlapping chart engines (Vega, TSVB, TimeLine, Visualize, VisBuilder); embeddable framework |
| Dashboards | Grid of saved visualizations/searches, time range, filters, drilldown, saved-object export/import, URL sharing, short URLs (v) | `nebula.dashboards` (M7.3, JSON format), M8.10 | Variables, repeat panels, per-panel datasource, time sync, dashboard versions, read-only share links | Dashboard as a saved-object graph with references and migrations; `kbn` embeddable plugin contract |
| Query Workbench | SQL and PPL console with tabular result, translate-to-DSL, download (v) | Part of Explorer (M8.6) and query language layer (M8.4) | Explain/translate pane (show the native query a PPL becomes), query history | Separate app per language |
| PPL / SQL | Piped Processing Language (`source=idx \| where \| stats \| sort`), SQL via the SQL plugin; both executed by OpenSearch plugin endpoints (`_plugins/_ppl`, `_plugins/_sql`) (v) | M8.4 language registry; OpenSearch connector exists (M4.3) | PPL parse/validate/autocomplete in the browser; PPL to frames (table and timeseries) | Embedding a full ANTLR grammar server-side in core; keep the grammar a language extension (task G2) |
| Observability: Logs | Event analytics: PPL query, visual explorer, live tail, saved queries and visualizations, log-to-trace correlation (v) | M8.6, linked logs from M8.8 | Live tail, patterns (log clustering), saved queries as first-class objects | Events-analytics saved-object model |
| Observability: Traces | Trace analytics over Data Prepper / OTel index (`otel-v1-apm-span-*`): dashboard (latency, error rate, throughput), trace list, waterfall, service map (v) | M8.8 | RED metrics dashboard, service map, span filters, trace-to-log jump | Hard dependency on a single index schema; keep a trace frame contract instead |
| Observability: Metrics | Prometheus datasource, PromQL editor, metrics explorer, saved to dashboards (v); stability varies by release (?) | M8.7 | Metric/label autocomplete, exemplars, range/step controls | Metric-specific saved-object type |
| Application analytics | Group logs, traces and metrics into an "application" by service/ppl filters; composite view (v) | none | Application/service entity page tying signals together | The saved-object "application" schema; ppl-filter-defined membership. Prefer a catalog (see Backstage) |
| Notebooks | Mixed markdown, PPL/SQL cells and visualizations; save and share (v) | none | Notebooks as an extension candidate; agent could author them | Saved-object storage of notebooks (OSD later moved to its own index (?)) |
| Alerting | Monitors (per query, bucket-level, cluster metrics, doc-level), triggers, destinations/channels, alerts dashboard (v) | none | Alert rules over datasource queries, notification channels, alert state UI | Plugin that only works against one backend; coupling monitor definition to OpenSearch DSL |
| Anomaly detection | Random Cut Forest detectors on indices, feature definitions, results overlay on charts (v) | none, and not recommended near term | Optional later; agent-driven anomaly explanation is cheaper first | Server-side ML plugin tied to the cluster |
| Data sources / multi-data-source | Manage remote OpenSearch clusters with credentials (basic, SigV4), "data source picker" in plugins; Prometheus and S3 via direct query (?) (v) | Datasource CRUD with vault (M4.2), connectors, M8.3 datasource type as an extension, M8.5 management UI | Per-panel datasource selection, default datasource per user, datasource health | Data source as a saved object holding encrypted blobs in the same index as dashboards; each plugin re-implementing a picker |
| Saved objects | Single `.kibana` style index of typed objects with references, migrations, import/export NDJSON, spaces (v) | Extension KV with quota (M4.6), dashboards JSON; no generic object store | A small typed object store (id, type, owner, ACL, version) shared by extensions; export/import | The whole model: migrations chain per type per version, reference graph resolution, importing legacy NDJSON as a primary format |
| Index patterns | Named wildcard + time field + cached field list, scripted fields, field formatters (v) | none (queries name the source directly) | Not needed if the query language names the source; a lightweight "field catalog" cache per datasource helps autocomplete | Index pattern as mandatory indirection; scripted fields; field formatter registry. Newer OSD versions are moving to "datasets" (?) |
| Management | Stack/Dashboards management: index patterns, saved objects, advanced settings, data sources, workspaces (v) | Admin screens (installed, store, revocations, audit, settings), config registry (M1c) | Settings UI generated from extension `settings` schema | Advanced-settings blob (one global key space with UI-registered keys) |
| Security plugin / multi-tenancy | Roles, role mappings, index/document/field-level security, tenants (Global, Private, custom) that partition saved objects, SAML/OIDC/LDAP (v) | Orgs, roles, RBAC, per-datasource grants (M3.3), tenant-scoped store, OIDC (M3.2) | Document/field-level query restrictions on datasources; SAML (optional); fine-grained grants by datasource label | "Tenant" as a UI-switched view over shared saved-object index. Nebula tenancy is an isolation boundary at the store, keep it. Workspaces (newer OSD feature) are a collaboration scope, not isolation (?) |
| Reporting | PDF/PNG/CSV of dashboards, Discover searches, scheduled reports and notification (v) | none | CSV export of any frame; scheduled snapshot via headless browser (Playwright is already in CI) | A headless-Chromium sidecar baked into the core |
| Maps | Region/coordinate maps, then the newer `maps-dashboards` with layers and geospatial queries (v) | none | Low priority; a geo frame renderer extension | Map service/tile dependencies in core |

### Cross-cutting lessons from OSD

Adopt: PPL as a first-class language; trace/log/metric correlation by shared ids; time picker with relative ranges and auto refresh; saved queries; "explore then add to dashboard" flow.
Skip: the `kbn` plugin platform (plugin per build, shared build-time dependency graph, lifecycle `setup/start/stop` on a monolithic app), saved-object migrations, server-side rendering of app chrome, fork-per-version compatibility with Elasticsearch/Kibana, i18n resource bundles that must be compiled in, opaque UI-state hashes in the URL.

---

## 2. VS Code

### 2.1 Mapping table

| VS Code concept | How it works (v unless marked) | Nebula today | Proposal |
|---|---|---|---|
| Extension host process | Extensions run in a separate Node process (local), web extension host (Worker), or remote host; UI process never runs extension code; RPC over a typed protocol; crash of host does not kill the window | Web code runs in the shell realm (Shadow DOM, frozen intrinsics); server code in WASM host (strong). `web.isolation: iframe` reserved in the schema, planned | Make `iframe` isolation real (sandboxed iframe + MessageChannel bridge) and the **default for third-party, unsigned or higher-risk extensions**; keep `shadow` for trusted first-party. This is the Nebula analogue of the extension host. (task G3) |
| Activation events | `activationEvents` in package.json: `onCommand:`, `onLanguage:`, `onView:`, `onUri`, `workspaceContains:`, `onStartupFinished`, `*`; since 1.74 many are inferred from `contributes` | Extension code loads when the shell loads/enables it (route or boot based; exact policy to be confirmed in `shell/`) | Add `activation` to manifest: `onRoute:<path>`, `onCommand:<id>`, `onDatasourceType:<type>`, `onAgentTool:<name>`, `onStartup`. Default is inferred from contributions. Boot cost then scales with use, not installed count |
| Contribution points | `contributes.commands/menus/views/viewsContainers/configuration/keybindings/languages/grammars/themes/snippets/...`, declarative so the host can show UI without running code | `contributes` has nav, datasourceTypes, mcpTools, commands, agentActions, agentComponents, agentContext, settings | Add `views` (slots: main, sidebar, panel, status), `menus` (command palette, context menus with when-clauses), `keybindings`, `themes`, `queryLanguages`, `frameRenderers`, `visualizations`, `configuration` (typed schema, see below) |
| Lazy activation | Manifest is read eagerly, code lazily; contribution UI placeholders appear without loading code | `nav` and `commands` are in the manifest already | Keep command palette and nav fed from manifest only; load web entry on first use |
| Hot install, no restart | Install, enable, disable, update of most extensions without reload (host restart for some); uninstall may need reload when the extension is active | Hot-load of registry installs into the runtime catalog (M1b.6), per-tenant enable | Define an explicit **deactivate contract**: `deactivate()` plus disposables so enable/disable/update unload cleanly in the SPA without full reload; version-skew handling while a tab is open (banner "extension updated, reload view") |
| Workspace trust | Restricted Mode: untrusted folders disable extensions that run code unless they declare `capabilities.untrustedWorkspaces`; per-extension `supported: true/false/limited` (v) | Install-time permission approval; no trust level for the *data* being opened | Reuse the idea differently: a **datasource trust level** (query-only/read-only vs. can write, can run raw queries from untrusted links). Links that preload a query (share URLs, agent suggestions) open in "restricted" mode and require click-to-run |
| Webview sandbox and CSP | Webviews are cross-origin iframes (own origin `vscode-webview://`), `postMessage`, no direct API access, strict CSP with nonce, `localResourceRoots`, retainContextWhenHidden has a cost | Strict shell CSP, closed shadow roots, frozen built-ins, `ctx.api.fetch` path guard; limitations listed in `docs/ISOLATION.md` | Same as host row: iframe with `sandbox="allow-scripts"` (no `allow-same-origin`), opaque origin, CSP via `<meta>`/header on the extension asset route, postMessage RPC. This fixes limitations 1 to 7 in ISOLATION.md for the extensions that opt in or are forced |
| API versioning | `engines.vscode: ^1.x`; API is additive; deprecated APIs kept; "proposed APIs" are gated per extension id and unusable in published extensions (v) | `engines.nebula` and `engines.sdk` semver ranges present | Add `@nebula/sdk` API **stability tiers** (stable, experimental): experimental calls need `"enabledApiProposals": [...]` and are rejected by the store for published packages. Add a compat test that runs the previous SDK major's sample extensions in CI |
| Marketplace and signing | Publisher verification, extension signature verification (VSIX signatures since 1.7x (?)), malware scanning, revocation list (v) | minisign signatures, trusted publisher keys, allowUnsigned policy, revocation list (M1b.3/.4) | Ahead of VS Code on revocation; add provenance fields (source repo + build attestation), a "verified publisher" badge in store UI, and a static scan step in `nebula ext publish` (X5) |
| Extension dependencies and packs | `extensionDependencies` (activation order, auto-install), `extensionPack` (bundle) (v) | `dependencies` map (id to semver) | Add `extensionPack` kind (manifest with no code, only `dependencies`) so "Observability suite" = Explorer + Metrics + Trace installs and approves permissions as one reviewed unit |
| Settings and configuration | `contributes.configuration`: JSON-Schema typed keys, scopes (application, machine, window, resource, language-overridable), UI auto-generated, `getConfiguration`, change events (v) | `contributes.settings` is an untyped object; config registry exists in core (M1c) | Make `contributes.settings` a JSON Schema fragment with scope (`tenant`, `user`, `datasource`), generated settings UI, `ctx.settings.onDidChange`; validation server-side through the existing config registry |
| Commands, keybindings, when-clauses | Command registry; `when` context-key expressions gate menus, keybindings and views; user keybinding overrides; `executeCommand` as the universal bus (v) | `commands` contribution; M2e.2 command registry planned (every action a command) | In M2e.2 add **context keys** (`nebula.route`, `datasource.type`, `agent.open`, `selection.kind`) and a `when` expression grammar usable in `commands`, `menus`, `keybindings`, `views`. Page context for AI (M2e.3) is the same key set exposed to the agent |

### 2.2 Concrete manifest proposal (additive, backward compatible)

```jsonc
{
  "activation": ["onRoute:/explore", "onCommand:explore.run", "onDatasourceType:opensearch"],
  "contributes": {
    "views":        [{ "id": "explore.results", "slot": "main", "title": "Results", "when": "datasource.hasLanguage" }],
    "menus":        [{ "command": "explore.run", "place": "palette", "when": "route == '/explore'" }],
    "keybindings":  [{ "command": "explore.run", "key": "mod+enter", "when": "focus == 'query'" }],
    "queryLanguages":   [{ "id": "ppl", "title": "PPL", "module": "ppl.js" }],
    "frameRenderers":   [{ "frame": "timeseries", "id": "chart.line" }],
    "visualizations":   [{ "id": "chart.line", "title": "Time series", "accepts": ["timeseries"] }],
    "configuration": { "type": "object", "properties": { "explore.defaultRange": { "type": "string", "scope": "user", "default": "15m" } } }
  },
  "enabledApiProposals": [],
  "web": { "entry": "web.js", "isolation": "iframe" },
  "kind": "extension"   // or "pack" (dependencies only)
}
```

Adopt first: activation events, `when` contexts, typed configuration, iframe isolation, packs. Skip: `*` activation (discourage, lint), an in-process Node-style "extension host" for the server (WASM host already beats it), proposed-API gating until there are external authors, language server protocol (PPL/PromQL language support can be a plain function interface, task G2).

---

## 3. Grafana

| Grafana concept | Notes (v unless marked) | Adopt / skip for Nebula |
|---|---|---|
| Plugin types | `panel` (visualization), `datasource` (query + config editor, optional backend), `app` (pages, nav, bundles panels/datasources/dashboards), later also `renderer`, `secretsmanager` | Adopt the model: Nebula "datasource type" and "visualization/frame renderer" as separate contribution kinds, "app" = an extension with nav + views (already ours). Skip separate plugin-type taxonomy at top level; a single `contributes` object is simpler |
| `plugin.json` | id, type, name, `info`, `dependencies.grafanaDependency`, `includes` (pages, dashboards for apps), `routes` (proxy to datasource backend with templated headers), `backend: true`, `executable`, `alerting`, `metrics`, `logs`, `streaming`, `annotations` capability flags (v) | Our `nebula.json` is analogous. Adopt capability flags on datasource types (`supportsLogs`, `supportsMetrics`, `supportsTraces`, `supportsAlerting`, `supportsAnnotations`) so Explorer/Metrics/Trace know where to offer a datasource. Skip proxy `routes` with header templating: Nebula routes credentials through the vault and connector, never the browser |
| Extension points: links and components | Grafana 11/12 `extensions`: an app **exposes** components/functions (`exposedComponents`) and **extends** link/component points (`extensions` with `addLink`, `addComponent`, hooks `usePluginComponent`, `usePluginLinks`, `usePluginComponents`, `usePluginFunctions`); typed ids like `grafana/dashboard/panel/menu`; declared in plugin.json (?) (v on idea, ? on exact API names across versions) | **Adopt**. Nebula should name stable *extension points* owned by core and by extensions: `explorer/row/actions`, `trace/span/actions`, `metrics/series/menu`, `dashboard/panel/menu`, `agent/message/actions`. Other extensions `contributes.links` / `contributes.components` into them. Declarative in manifest (as Grafana now requires) so permission review sees them. Extension-owned points are namespaced (`<extid>/...`) and versioned |
| Provisioning | YAML/JSON files for datasources, dashboards, alerting, plugins; applied at start and on reload; secure fields via env substitution (v) | **Adopt** a `provisioning` directory/API: declarative datasources (with `secretRef` into vault or env), dashboards, flags, policy. Idempotent apply, `--dry-run`, shown as "provisioned, read-only" in UI |
| Plugin signing levels | `private`, `community`, `commercial`; unsigned blocked by default unless `allow_loading_unsigned_plugins`; signature covers file manifest hashes (MANIFEST.txt) (v) | Equivalent already (minisign, `allowUnsigned`). Adopt **levels** in policy: `first-party`, `verified`, `community`, `unsigned`, mapping to isolation default (first-party shadow, others iframe) and to the permissions they may request |
| Frontend sandbox | Grafana added an experimental plugin frontend sandbox (Near Membrane / realm shadowing of `window`/`document`) behind a feature toggle (?) | Skip as the main answer. Realm-shadowing JS sandboxes are fragile; Nebula already freezes intrinsics. Prefer real browser boundary (iframe) per VS Code |
| Scenes | Library for composing dashboards/apps as trees of scene objects (variables, time range, query runners, layouts, URL sync) used by Grafana 10+ dashboards (v) | **Adopt the idea, not the library**: state objects (time range, variables, datasource, query runner) that bind to URL and are shared across panels. Our frame contract plus a small `@nebula/ui` "query runner" + variables module is enough |
| Dashboards as code | JSON model; Grafonnet/Jsonnet, Grafana Foundation SDK (TS/Go/Python builders), `grafana-ctl`/terraform provider, v2 schema (`dashboard.grafana.app`, k8s-style resources) (?) | Adopt: dashboards have a **versioned JSON schema in `schema/`** with validation, a TS builder in the SDK, and file-based provisioning; the format decision is ADR 0012 (`docs/adr/0012-dashboard-format.md`): own v2 document, Perses and Grafana JSON as import only, no new envelope |
| Alerting | Unified alerting: rules from any alert-capable datasource, folders, evaluation groups, contact points, notification policies/routing tree, silences, mute timings; Grafana-managed vs datasource-managed (Mimir/Loki ruler) (v) | Plan a thin alerting extension: rule = query + condition + schedule, contact points as outbound integrations (M6.3), state history in store. Skip multi-dimensional alert instances and the full routing tree at first |
| Explore | Query-centric workspace separate from dashboards, split view comparing two queries, query history, "add to dashboard", logs and metrics in one place, correlations/links (v) | **Adopt**: the Explorer/Metrics extensions should support split compare (M2f split pane), query history, add-to-dashboard. Matches the user's left/right split request |
| Correlations | Config-driven links from a field in one datasource's result to a query in another, with regex transformation; "Explore to Logs/Traces" shortcuts (v) | **Adopt** as a `correlations` provisioned object: `{sourceDatasource, field, targetDatasource, queryTemplate}`; powers trace to logs and log to trace without hard-coding |
| Tempo UX | TraceQL search builder, trace waterfall with span detail, service graph, span metrics RED, node graph, "trace to logs/metrics/profiles" via datasource settings, trace-id derived fields in logs (v) | Adopt waterfall + service graph + trace-to-logs settings on the datasource type (M8.8). Skip TraceQL builder (backend specific) |
| Loki UX | LogQL builder + code mode, log volume histogram, live tail, derived fields, log context, detected fields/labels, "Logs Drilldown" app (v) | Adopt log volume histogram, field facets, context ("surrounding"), derived fields (= correlations) for Explorer (M8.6) |
| Prometheus UX | Builder/Code toggle, metrics browser, label autocomplete with the query context, instant/range/exemplars, `$__interval`, `$__rate_interval`, step/min-step, query inspector, "Metrics Drilldown" app (v) | Adopt for M8.7: builder/code toggle, label autocomplete from the datasource, `step` handling, interval variables, query inspector (show request, frames, timing; useful for the agent too) |

Skip from Grafana: AngularJS-era remnants, React plugin bundles that share Grafana's runtime via SystemJS externals (our import map already handles shared deps), backend plugin gRPC process model (WASM host covers it), organization/team/folder permission matrix as-is.

---

## 4. Other projects (short)

### Backstage (CNCF)
Frontend: new frontend system with **extension blueprints** (`createFrontendPlugin`, extensions attach to extension points forming a tree, overridable by config) (?). Backend plugins via `createBackendPlugin` with dependency-injected services. Software catalog: entities as YAML descriptors (`catalog-info.yaml`) with kinds, relations, owner, lifecycle; processors and providers ingest. Adopt: an **entity catalog** concept for "services/applications" that ties logs, traces, metrics and dashboards (answers OSD application analytics without saved-object baggage); extension tree with explicit attach points and config override. Skip: monolith built at deploy time (plugins compiled into the app; Nebula's whole point is runtime install), heavy TypeScript DI framework.

### Kibana
What to avoid: plugin platform coupled to the Kibana build (plugins must be built against the exact Kibana version, `kibana.json` + `bootstrap` + `@kbn/optimizer`), the saved-object migration pipeline, a global `data` plugin with search strategies and bfetch, Spaces tied to saved objects, embeddables/Lens as a deep abstraction, license-gated features. Learn from: **ES|QL** (piped query language with typed columns, editor with autocomplete and validation, columnar response `{columns, values}` which maps directly onto Nebula frames; the editor-in-Discover flow), Discover's field-statistics and data-view-less "ES|QL mode". Adopt: a columnar response as the lingua franca of the table frame; language services (validate, suggest) running in the browser from the language extension.

### Perses
CNCF sandbox dashboard project. Dashboards as code: **dashboard JSON/YAML with a published schema**, CRD-style resources (`kind`, `metadata`, `spec`), projects and global resources, CLI `percli` with lint/apply/diff, Go and CUE SDKs, GitOps friendly, K8s operator (v). Plugin model: plugins are packages of **panel, query, datasource, variable, explore** types, defined by **CUE schemas** plus a React implementation built as Module Federation remotes; plugin schema is validated server-side (?). Adopt: the resource envelope (`kind/metadata/spec`) for dashboards, datasources, correlations so provisioning, export, diff, and agents all use one shape; schema-first plugin types (query plugin = schema + editor + runner). Consider using the Perses dashboard spec directly as Nebula's dashboard format (decision task below). Skip: CUE as a requirement, Module Federation (import maps simpler).

### Jaeger UI
Reference for trace UX: search form (service, operation, tags, duration, lookback), trace timeline with collapsible spans, minimap, span detail with tags/logs/process, trace comparison (diff), DAG/dependency graph, critical path highlight (?), deep-linkable trace ids, JSON import of a trace file (v). Adopt: timeline minimap and search-within-trace, trace compare, JSON upload for offline analysis in M8.8. Skip: its own storage-bound API; use frames.

### Apache Superset
Chart plugins with a stable `buildQuery`/`transformProps`/`Chart` contract, SQL Lab (multi-tab query editor with history, saved queries, async execution and result backend), semantic layer (datasets, metrics, calculated columns), dashboard native filters and cross-filtering, row-level security, alerts and reports (v). Adopt: a viz plugin contract of **query-builder + data transform + renderer**; cross-filtering between panels; async long-running query with polling and result cache (matters for ClickHouse and cost guard, M4.5); query tabs and history. Skip: the Flask + SQLAlchemy dataset-first model (datasets as mandatory intermediate objects, like index patterns), a Celery dependency.

### Headlamp
Kubernetes UI built on a **runtime plugin system**: plugins are JS bundles loaded by the app at runtime from a plugins folder (or desktop), registering sidebar entries, routes, detail-view sections, headers, actions through `registerXxx` calls on a plugin SDK, plus per-cluster auth via backend proxy (v). Close to Nebula's model: validates the "registered-at-runtime in shared realm" tradeoff and its limits. Adopt: registration helpers for **detail-view sections and action buttons** on typed objects (the extension-points idea at small scale); plugin settings component. Skip: no sandbox, no signing; Nebula is already ahead.

### Retool and Appsmith (only where relevant)
Low-code app builders with datasource "resources" (credentials stored server-side, queries run server-side with a JS transformer layer), query-as-reactive-state, and drag-drop UI. Relevant parts: **server-side credential custody with browser never seeing secrets** (Nebula does this), and **query + JS transformer** step between result and chart (a frame transform pipeline, useful in dashboards: rename, join, calculate, similar to Grafana "transformations"). Skip: drag-drop builder, self-hosted app runtime, JS eval of arbitrary user code in the page.

---

## 5. Synthesis

### 5.1 Top 15 gaps, ranked by value

Ids here are proposals (`G1`..`G15`) for the coordinator to turn into backlog tasks under X11.2. Where an existing task already covers part of the gap, it is cited.

| Rank | Proposed task | Gap (source) | Acceptance criterion (one line) | Priority |
|---|---|---|---|---|
| 1 | G1 Frame contract and transform pipeline | Table, timeseries, trace frames with typed columns and metadata; transformations (join, rename, calc, filter) between query and viz (Grafana transforms, ES\|QL columnar, Retool) | A query result from any connector renders in table and time series via one frame schema, with at least 3 transforms covered by contract tests; extends M8.4/M8.9 | P0 |
| 2 | G2 Query language extension interface | Languages (PPL, PromQL, SQL) as extensions with parse/validate/suggest/execute hooks, `queryLanguages` contribution (OSD PPL, Kibana ES\|QL, VS Code languages) | A sample language extension registered via manifest provides completion and a diagnostic in the editor, and the core imports no language grammar; extends M8.4 | P0 |
| 3 | G3 Iframe isolation runtime | Real boundary for third-party web code, postMessage RPC bridge (VS Code webview, ISOLATION.md limits) | `web.isolation: iframe` extension renders and calls `ctx.api`; a hostile fixture cannot read shell DOM, storage or token; isolation e2e extended | P0 |
| 4 | G4 Extension points (links and components) | Declarative `contributes.links/components` into named, versioned points (Grafana extensions, Backstage) | Extension B adds an action to Explorer row menu in the manifest only; disabling B removes it without reload | P0 |
| 5 | G5 Activation events and deactivate contract | Lazy load by route/command/datasource type; clean unload (VS Code) | With 20 installed extensions only the used ones load web code (asserted in a perf test); disable calls `deactivate` and removes listeners | P1 |
| 6 | G6 Context keys and `when` expressions | One expression grammar for menus, keybindings, views, agent context (VS Code) | `when: "route == '/explore' && datasource.type == 'opensearch'"` hides/shows a command in palette and is listed in `page.describe()`; ties to M2e.2/M2e.3 | P1 |
| 7 | G7 Provisioning | Declarative datasources, dashboards, correlations, policy from files/API, `secretRef`, idempotent, dry-run (Grafana, Perses) | `nebula provision apply --dry-run` prints a diff; second apply is a no-op; provisioned items read-only in UI | P1 |
| 8 | G8 Correlations and trace/log/metric linking | Config-driven field-to-query links across datasources (Grafana correlations, OSD observability) | Clicking a trace id in Explorer opens Trace view; clicking a span opens logs for that service and time window, configured only by data, in an e2e on the dev stack (M8.1) | P1 |
| 9 | G9 Typed settings with scopes | `contributes.configuration` JSON Schema, scopes tenant/user/datasource, generated UI (VS Code) | Extension setting appears in generated settings page, validated server-side, change event delivered to the running extension | P1 |
| 10 | G10 Shared typed object store | Small typed, versioned, ACL'd store for saved queries, dashboards, notebooks, correlations with export/import; deliberately not the OSD saved-object model | Extensions put/get/list typed objects with owner and share scope under tenant isolation; export/import round trip test; no reference-graph migration engine | P1 |
| 11 | G11 Dashboard format decision and variables | Variables, repeat, per-panel datasource, versioned schema, dashboards as code, OSD import (Perses, Grafana, OSD) | Decision doc + schema in `schema/`; a dashboard with a datasource variable and repeated panel validates and renders; resolves M7.3 import question | P1 |
| 12 | G12 Alerting extension | Rules over datasource queries, channels, state history (Grafana, OSD Alerting) | A rule evaluates on a schedule against the dev Prometheus, fires to a webhook (M6.3) and shows state history; evaluation under the server cost guard | P2 |
| 13 | G13 Entity catalog and application view | Service/application entity linking signals (Backstage, OSD application analytics) | An entity page for a service lists its dashboards, recent errors, top traces via correlations, defined by data not code | P2 |
| 14 | G14 Notebooks and reporting | Cells (markdown, query, viz) shareable; CSV/PDF/PNG export, scheduled (OSD Notebooks and Reporting, Superset reports) | Export any frame to CSV from the UI and API; a notebook with query and viz cells saves, reloads, and is agent-editable | P2 |
| 15 | G15 API stability tiers, extension packs, and compat CI | Experimental API proposals gate, `kind: pack`, previous-SDK-major sample runs in CI (VS Code) | Store rejects a published extension using an experimental API; a pack installs three extensions with one permission review; CI runs N-1 SDK samples green | P2 |

Notes on ordering: items 1 to 4 unlock the user's stated architecture (datasource types and languages as extensions, interfaces in core) and should land with or before M8.3/M8.4. Item 3 is the largest security improvement per effort. Items 12 to 15 are valuable but do not block Explorer, Metrics, Trace.

### 5.2 Design principles we keep

1. Core defines interfaces; extensions implement them (datasource types, query languages, renderers, tools). Core ships no vendor grammar or vendor index schema.
2. One OpenAPI spec generates REST, MCP and the agent surface; anything a user can click an agent can call, under the same permissions, approvals and audit.
3. Tenant isolation is a store-level boundary, not a UI filter.
4. Credentials never reach the browser; envelope encryption with a rotatable KEK; connectors run server-side with limits (rows, time, cost).
5. Runtime install without rebuilding core: signed packages, permission approval at install, revocation, per-tenant enable, hot-load.
6. Server-side extension code runs in WASM with capability-checked host functions.
7. Frames are the data lingua franca between connectors, transforms, renderers and the agent.
8. Config and flags are typed, layered, and redacted; no environment details in the repository (hygiene scan).
9. Themes are tokens, UI actions are commands, pages describe themselves (M2e): the UI is automatable by design.
10. Prefer small declarative manifests over imperative registration, so the host can review, display and disable contributions without running code.

### 5.3 Traps to avoid

1. Rebuilding the saved-object platform (typed references, migration chains, NDJSON legacy import as primary format).
2. Mandatory indirection objects (index patterns, datasets) before a query can run.
3. Compile-time plugins (Kibana/Backstage/OSD style): any design that needs rebuilding core to add an extension.
4. Realm-shadow JavaScript sandboxes as the main security story; use the browser's real boundaries (iframe sandbox, CSP) and the server's WASM host.
5. Shipping vendor query grammars in core (ANTLR PPL, PromQL parser in the server binary).
6. Several chart engines at once (OSD has five); one frame-driven renderer interface with swappable implementations.
7. Credential proxying through browser-visible routes with templated headers (Grafana `routes` pattern).
8. A global advanced-settings key space with no schema or scope.
9. Plugin types taxonomy at top level that forces one extension to be several packages.
10. Tenancy as a switchable view over shared data (OSD tenants) instead of an isolation boundary.
11. `*` activation and eager loading; unbounded boot cost as extensions accumulate.
12. Adopting a sibling project's dashboard or plugin format wholesale without a decision record (Perses spec, Grafana JSON): decide once (G11, decided in ADR 0012), then freeze and version.
13. Treating the agent as a separate system: tools, context and renderers must be ordinary extension contributions (M2g.3), not a parallel registry.

### 5.4 Verification to-do for reviewers

Re-check against upstream before accepting: Grafana extension point API names and manifest declaration requirements (3.extension points row); OSD data-source and "datasets" direction, Notebooks storage, Prometheus support stability; VS Code extension signature verification scope; Perses plugin packaging (CUE plus Module Federation) and Backstage new frontend system terminology; Jaeger critical-path feature. All marked (?) above.

## Help videos and tutorials: Archify (added 2026-12-27, user reference)
- Source: https://github.com/tt-a1i/archify (Apache-2.0). Decision 2026-12-28 (user request): used as a tool to generate the README architecture diagrams (`docs/diagrams/`), run from a separate directory outside the repository. Its code is not vendored; the generated HTML and SVG embed its viewer, so `NOTICE` carries the Apache-2.0 attribution. For the help videos (X30) it is still reference only.
- Ideas we adopt for X30: schema-first tour source (typed JSON: steps with caption, target, action, duration) that is validated before a recording replaces the previous one (a broken tour never overwrites a good video); Story mode in the help page (timeline, captions, step-by-step, keyboard) next to the recorded video; single-file offline output for sharing; light/dark and `prefers-reduced-motion` honoured; one-page explainers (conclusion first, one panel per question) for each help topic; architecture and workflow diagrams per feature in the help page; 1080p WebM export as an option; stable machine-readable diagnostics when a tour step fails.
