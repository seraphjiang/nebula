# ADR 0002: visualizations are extensions, the interface is core

Status: proposed (backlog X28.1), 2026-12-27; **amended 2026-12-27 after the security design review (X29.1)**: section 10 is superseded by sections 14 and 15, which are binding. Follows ADR 0001 (docs/decisions/0001-extension-owned-interfaces.md). The user's rule: the visualization interface is core in `@nebula/sdk`; every visualization type is an extension, none is built into core, each can live in its own repo, be installed, disabled or removed per tenant, and dashboards must degrade gracefully when a type is missing or disabled. Goal: feature parity with every OpenSearch Dashboards (OSD) visualization type (matrix: `docs/VISUALIZATIONS.md`).

## 1. Context: what exists today

- `@nebula/ui/charts` (`packages/ui/src/charts`) ships TimeSeries, BarChart, StatPanel, FrameTable, Heatmap and `FrameViz`, with `pickViz` / `compatibleViz` hard coded to the five kinds `timeseries | bar | stat | table | heatmap`. Explorer, Metrics and Trace import it directly; the Dashboards panel editor offers three types (`Viz = "timeseries" | "table" | "stat"` in `extensions/_shared/src/models.ts`) and renders through `ResultView`.
- A saved panel stores `viz` as a closed union and `query` as raw JSON. Nothing validates options and an unknown `viz` has no defined behaviour.
- Core therefore owns chart types. That violates the rule above and makes every new type a core release.

## 2. Decision

1. **Core owns the contract, not the types.** `@nebula/sdk` gains the visualization interface (section 4), a registry delivered by the shell, and one host component, `VizHost` (section 8), that Explorer, Metrics, Trace and Dashboards all use. The kit (`@nebula/ui`, `/charts`) keeps only primitives (axes, scales, legend, tooltip, data table, formatters, `frame.ts` converters) and no type.
2. **A visualization type is an extension contribution**, declared with `contributes.visualizations` (section 3) and implemented with `ctx.viz.register`. It is a normal extension: signed pack, permissions approval, per tenant policy (default-on, opt-in, blocked), revocation, `engines`. It may sit in this repo (first party packs) or in its own repository (section 12).
3. **No core type.** A tenant with zero visualization extensions still works: `VizHost` shows the built-in fallback (section 7: a plain data table via kit primitives, and the "install a visualization pack" prompt). The fallback is not a registered type and has no id.
4. **Extension point name: `nebula.visualizations`** is a core seam like `datasourceTypes` (declared in the manifest schema, validated at install), not an ADR 0001 owner-extension point, because Explorer, Metrics, Trace and the shell all consume it and core must route enable/disable. It is delivered through the same `PointRegistry` machinery (frozen validated JSON from `GET /v1/extension-points` plus the runtime implementation attached by the contributor), so no second mechanism is built.

## 3. Manifest shape: `contributes.visualizations`

```jsonc
"contributes": {
  "visualizations": [{
    "id": "nebula.viz.pie",              // globally unique, dotted, stable forever; saved dashboards store it
    "version": "1.0.0",                 // type version (semver); options schema changes follow semver
    "title": "Pie / donut",
    "description": "Share of a whole by category.",
    "icon": "chart-pie",                 // kit icon name
    "category": "basic",                 // basic | time | geo | text | builder | experimental (palette grouping)
    "aliases": ["osd:pie", "grafana:piechart"],  // ids importers (X28.8) and legacy panels map from
    "engines": { "viz": "^1.0.0" },      // visualization contract major the type was built for
    "accepts": [                          // data shapes, see section 4.2; the host ranks and filters by this
      { "shape": "table", "min": { "string": 1, "number": 1 }, "max": { "frames": 1 } }
    ],
    "optionsSchema": { /* JSON Schema 2020-12 of the saved options; defaults via "default" */ },
    "editorSchema": { /* UI schema over optionsSchema: sections, widgets, field bindings, conditions */ },
    "capabilities": ["export-png", "export-csv", "brush", "click", "legend", "thresholds"],
    "interactions": ["filter", "timeRange"], // events it may emit (section 4.5)
    "preview": "web/preview.png",         // static thumbnail for the type chooser
    "sizeHint": { "minW": 3, "minH": 3, "defaultW": 6, "defaultH": 4 }
  }]
}
```

Rules: ids are unique per tenant (the install refuses a clash with another extension, like datasource types); `optionsSchema` and `editorSchema` are size capped (64 KB each) and validated at install; `aliases` are advisory and never override an exact id; the bundle loads lazily (chunk per type, only when a panel on screen needs it).

## 4. SDK interface (`packages/sdk/src/viz.ts`, exported from `@nebula/sdk`)

### 4.1 Registration

```ts
export interface VizApi {
  /** Attach the implementation for a type this extension declared. Throws for an undeclared id. */
  register(id: string, impl: VizType): Disposable;
  /** What the host knows (all enabled types for this tenant): for pickers and for the host component. */
  list(opts?: { shape?: FrameShape; category?: string }): readonly VizTypeInfo[];
  get(id: string): VizTypeInfo | undefined;           // undefined: missing, disabled or blocked
  resolve(ref: VizRef): VizResolution;                 // see section 7
  onChange(cb: () => void): Disposable;                // install, enable, disable, remove
}
export interface VizType {
  /** Mount into a shadow root the host created. Returns a handle; the host never reaches into the type's DOM. */
  mount(root: ShadowRoot, props: VizProps): VizInstance;
  /** Optional: one default options object for the frames (the "smart default" when a person picks the type). */
  suggest?(input: VizInput): Partial<unknown> | undefined;
  /** Optional: how well this type fits the data, 0..1, for the type picker ranking ("recommended"). */
  score?(input: VizInput): number;
  /** Optional: migrate saved options from an older type version. Pure, no I/O. */
  migrate?(from: string, options: unknown): unknown;
}
export interface VizInstance {
  update(props: Partial<VizProps>): void;     // cheap, called on every data, options, size or theme change
  resize(size: { width: number; height: number }): void; // also driven by the host's ResizeObserver
  export(kind: "png" | "svg" | "csv" | "json"): Promise<Blob>; // only kinds in manifest capabilities
  focus(): void;                              // moves focus into the visualization (keyboard entry point)
  highlight?(sel: VizSelection | null): void; // cross-panel hover from the host
  destroy(): void;                            // release timers, observers, workers; idempotent
}
```

### 4.2 Input: frames in, shapes declared

```ts
export interface VizInput {
  frames: readonly Frame[];            // SDK Frame, shapes table | timeseries | trace (docs/INTERFACES.md)
  timeRange?: { from: number; to: number };   // epoch ms, the effective range of the panel
  stats?: { rows: number; truncated: boolean; tookMs: number };
  variables?: Readonly<Record<string, string | string[]>>; // dashboard variables, read only
}
```

The input is always frames. A type never queries; the host runs the query through `ctx.data` (permissions and datasource scoping stay in one place, section 10). Types that need more than frames (Vega, TSVB, Timeline, maps, controls) get it from frames plus options: Vega embeds its spec in options and reads the frames as named datasets; TSVB and Timeline hold several named queries in the panel (section 5, `queries[]`), delivered as several frames with `frame.name` equal to the query ref id. `accepts` in the manifest declares shape and column needs (`min: {string, number, time}`), so the host can say "this type needs a time column" instead of a blank chart. Helper converters (`frameSeries`, `frameItems`, `frameHeat`, `toEpochMs`, pivot, bucket, topN) live in `@nebula/sdk` frames helpers and the kit, not in a type.

### 4.3 Props, options, editor

```ts
export interface VizProps {
  input: VizInput;
  options: unknown;                     // validated against optionsSchema before mount (defaults filled in)
  size: { width: number; height: number };
  theme: VizTheme;                      // section 4.4
  locale: string;
  mode: "view" | "edit" | "preview" | "print";   // print: no animation, static legend, light tokens
  state?: unknown; onState?(s: unknown): void;     // ephemeral view state the host keeps (legend hidden, zoom): not saved options
  emit(e: VizEvent): void;              // interaction events, section 4.5
  report(s: { state: "loading" | "ready" | "empty" | "error"; message?: string }): void;
}
```

- **`optionsSchema`** is the saved contract. The host fills defaults, validates (reuses `packages/sdk/src/jsonschema.ts`) and passes the result; invalid saved options never reach `mount`: the host shows the error state with "Reset options" and keeps the stored object untouched.
- **`editorSchema`** drives the panel editor form (X28.6) without any extension UI code: `{ sections: [{ id, title, fields: [{ path: "/legend/position", widget: "segmented|select|toggle|number|color|unit|thresholds|field-picker|text|code|slider|palette", label, help, when?: "/kind == 'bar'", bind?: { field: "number" } }] }] }`. `field-picker` offers the columns of the current frames (filtered by `bind`); `thresholds`, `unit`, `palette` are kit widgets so every type edits them the same way. Escape hatch: a type may add `editor: { mount(root, props) }` for a custom editor, rendered in the same shadow root as the form; it is optional and used by VisBuilder, Vega and TSVB only.
- **Resize.** The host owns the `ResizeObserver` and calls `resize` and `update({size})`; a type must not assume it fills a fixed box and must handle 0 size (hidden tab) by doing nothing.

### 4.4 Theming, a11y, empty and error states

- **Tokens.** A type draws with kit CSS variables only (`--nb-series-1..8`, text, surface, border, status colours, `--nb-font-*`, spacing, `--nb-density`). `VizTheme` = `{ mode: "light" | "dark", density: "comfortable" | "compact", series: string[] (resolved), text: string, grid: string, status: { ok, warn, error, info }, reducedMotion: boolean }` for canvas or WebGL code that cannot read CSS variables. The host re-sends it on theme change. Literal colours in a type fail the same lint as today's charts (`packages/ui/test/charts.spec.tsx`), moved into the testkit conformance suite.
- **Accessibility contract (checked by the conformance suite, section 12):** a focusable root with `role` and an `aria-label` summarising the content (type, series count, range, min, max, last); keyboard model: Tab enters, arrow keys move over data points or items, Home/End jump, Enter selects (emits `click`), Escape leaves a transient state (brush, tooltip); a live region reads the focused datum, the tooltip is `aria-hidden`; every type offers the numbers as a data table (host-provided toggle `Show data table`, built from the same frames, so a type gets it free); `prefers-reduced-motion` honoured; contrast of series tokens already ensured by the kit; touch targets 40 px on touch; axe clean.
- **States.** `report()` is optional; the host derives state itself: no frames or zero rows gives `empty` (a type may override the message via `emptyHint(options)`); a thrown `mount`/`update` error, an options error, or a timeout gives `error`. The host draws loading (skeleton after 150 ms), empty (title plus the likely reason: "no data in range, widen to 24h"), and error (message plus Retry, plus "Show data as table") with the kit `EmptyState` / `ErrorState`, never the type. A type renders only the ready state.

### 4.5 Interactions: events dashboards turn into filters or time range

```ts
export type VizEvent =
  | { type: "brush"; axis: "time"; from: number; to: number }           // drag a time range
  | { type: "brush"; axis: "value"; field: string; min: number; max: number }
  | { type: "click"; selection: VizSelection }                           // click-through: a datum, a slice, a cell, a node
  | { type: "hover"; selection: VizSelection | null }                    // cross-panel highlight, never a filter
  | { type: "select"; selections: VizSelection[] }                       // multi-select (controls, legend)
  | { type: "action"; id: string; payload?: unknown }                    // type-defined, host shows it in the panel menu
  | { type: "options"; patch: unknown };                                 // a control changed (the "controls" type: dashboard variables)
export interface VizSelection {
  frame: number; row?: number;                       // where in the input
  fields: Record<string, unknown>;                   // field name to value, the identity of the datum (series labels, category, bucket)
  timeRange?: { from: number; to: number };         // when the datum is a time bucket
}
```

The host maps events; the type never decides the meaning. Dashboards: `brush time` sets the dashboard range (same as today's `onZoom`), `click` adds a filter `field = value` to the dashboard filter bar (or a drilldown link when the panel has one), `options` from a controls panel writes dashboard variables (M8.10), `hover` highlights the same selection in other panels that share the field. Explorer: `click` adds the filter to the query; `brush` sets the shared range (`ctx.time`). Metrics and Trace: the same events through their own mapping. The mapping is `VizHost` props (`onBrush`, `onClick`, ...) so a page chooses, never the type. A type declares what it can emit in `interactions`/`capabilities`; the host ignores undeclared events and audits the first one per session.

### 4.6 Export

`export("png"|"svg")` renders the current view at the current size (tokens resolved, no transparent dark mode bug: the host passes the page surface colour); `"csv"` is produced by the host from the frames (RFC 4180, formulas escaped with a leading quote against CSV injection) so every type gets it, a type implements `export` only for image formats. Panel menu "Download": PNG, CSV, JSON of the options. Large exports run in a worker the host owns. No export leaves the browser: the result is a Blob handed to a download link the user clicked.

## 5. Panel model and how saved dashboards reference types

Saved panel (replaces the closed `Viz` union; schema version 2 of the dashboard envelope):

```jsonc
{ "id": "p1", "title": "Requests", "x":0,"y":0,"w":6,"h":4,
  "viz": { "type": "nebula.viz.timeseries", "version": "1.2.0", "options": { ... } },
  "queries": [ { "ref": "A", "datasourceId": "ds_1", "language": "promql", "query": { ... } } ],  // 1..n; ref names the frame
  "timeRange": null, "links": [ ... ] }
```

- The dashboard stores the **type id, the type version it was last saved with, and the options object** only; never code, never a path to a bundle. The bundle is found by id through the registry.
- On open, `registry.resolve({type, version})` returns one of: `ok` (installed, enabled, compatible), `upgrade` (installed minor/patch newer: `migrate()` runs in memory, saved on the next explicit save), `incompatible` (type major differs: `migrate` missing), `disabled` (installed, tenant policy off), `missing` (not installed), `blocked` (revoked).
- v1 panels (`viz: "timeseries" | "table" | "stat"`) load through a one-time in-memory mapping to `nebula.viz.timeseries`, `nebula.viz.table`, `nebula.viz.stat` (alias table in the importer, X28.3); the file is rewritten to v2 on save only. Legacy `bar` and `heatmap` map the same way.
- Export/import (JSON envelope) carries the panel as above plus a `requires: [{ id, range }]` list of the type ids used, so an import on another tenant can say which packs to install before it opens.

## 6. Registry and per-tenant enable/disable

- **Source of truth is the extension registry that exists** (`core/server/extensions`, per tenant policy: default-on, opt-in, blocked, plus per tenant enable). Core adds `core/server/viz` (a module like other `httpapi.Module`s) that validates `contributes.visualizations` at install, rejects id clashes, and serves `GET /v1/visualizations` (the resolved list for the caller's tenant: id, version, title, category, accepts, schemas, owner extension, state `enabled|disabled|blocked`, bundle entry) and `GET /v1/visualizations/{id}`. New OpenAPI area `# >>> paths:visualizations` with `x-nebula-scope: read`; MCP tool `list_visualizations` so the agent can say which types exist. No new storage: state derives from the extension's state.
- **Enable/disable granularity: per extension (pack) and per type.** A tenant admin can disable a whole pack (extension policy) or one type of a pack (`tenant setting viz.disabled = [ids]`, config key declared once in `config.Key`). Disabling never deletes saved dashboards; they show the fallback panel and recover when re-enabled. Removing the extension is the same from the dashboard's view. Disabling or uninstalling a pack lists the dashboards that use its types ("used by 14 panels in 6 dashboards", from a server side index of `viz.type` kept by the Dashboards module's save path) before it confirms (audited, like ADR 0001 dependents).
- **Client side.** The shell loads the list on boot and on `onChange`, lazily imports a type's bundle when a panel needs it, and delivers it to `ctx.viz`. Hot enable/disable updates open pages without reload (the same hot-swap path as extension enable).
- **Types and dependency.** A pack that needs a datasource type or a sibling pack uses ADR 0001 `dependencies`; the Dashboards extension depends on no pack (it works with none).

## 7. Versioning and the fallback panel

- **Contract version.** `engines.viz` on a contribution is a semver range over the visualization contract (`VIZ_API_VERSION`, exported by the SDK, starts at 1.0.0). Core serves the range it supports; a type built for a different major is listed as `incompatible` and not mounted (clear message), same as `engines.ui` today. The SDK adds only optional members within a major.
- **Type version.** `version` is the type's own semver; `optionsSchema` changes: patch (no schema change), minor (additive, defaults), major (needs `migrate`). Dashboards pin nothing: they store the version they were saved with and always run the installed type, migrating up. Downgrade (saved newer than installed) shows the fallback with "saved with 2.0.0, installed 1.4.0".
- **Fallback panel** (drawn by `VizHost` from the kit, never by an extension; test id `viz-fallback`). Always shows: the panel title, the reason in plain words and a one-line action per state:
  - `missing`: "This panel uses *Sankey* (`nebula.viz.sankey`), which is not installed." Admins get "Install from <source>" (deep link to Extensions with the id searched); others see "Ask an admin".
  - `disabled`: "Turned off for this workspace." Admins get "Turn on".
  - `blocked`: "Blocked by policy."
  - `incompatible` / `error`: the message and Retry.
  - Always, so the dashboard stays useful: the panel's **data as a table** (kit `FrameTable` over the same frames, query still runs), a "Switch type" menu limited to enabled types that accept the data, and "Keep as is" (the saved panel is never modified by viewing).
  - Dashboard-level: a single banner "3 panels need a visualization pack" with the list and one Install-all action for admins. View mode never fails to render the grid because of a panel.
- **Zero packs installed:** the type chooser shows "No visualization packs installed" with the recommended pack `nebula.viz-basic` for admins; panels render the data table fallback so Explorer and Metrics keep working.

## 8. One host component for every page

`VizHost` (core, `@nebula/sdk` host side plus kit layout; not a type) is the only thing pages call:

```ts
VizHost({ ctx, viz?: { type?: string; options?: unknown }, frames, timeRange, variables,
          mode, size?: "fill" | {w,h}, switcher?: boolean, onBrush, onClick, onSelect, onOptions, onExport, testId })
```

It resolves the type (explicit `viz.type`, else `pickViz` = the highest `score()` among enabled types that accept the frames, else the data table fallback), creates the shadow root, mounts the type lazily, owns resize, theme, a11y wrappers, the data table toggle, loading/empty/error/fallback states, the panel menu (view data, export, inspect) and the event mapping. Explorer replaces its `FrameViz` use, Metrics its chart panel, Trace its latency and span charts (waterfall and service map stay in Trace: they are page specific components, not general visualization types; Trace may additionally register `nebula.viz.trace-waterfall` later), and Dashboards panels all call `VizHost`, so there is one behaviour for fallback, export and theming. `FrameViz`'s `switcher` becomes `VizHost switcher`, populated from `registry.list({shape})` (so Explorer offers whatever packs are enabled). Agent generative UI (`agentComponents`) may render a type by id through the same component.

## 9. Migration of today's built-in types (X28.3)

Mapping of `packages/ui/src/charts` content:

| Today | Goes to | Where it ends |
|---|---|---|
| `TimeSeries` (line, area, bars kinds) | type `nebula.viz.timeseries` (line/area), `nebula.viz.bar` | extension `nebula.viz-basic` |
| `BarChart` | `nebula.viz.bar` (horizontal) | `nebula.viz-basic` |
| `StatPanel` | `nebula.viz.stat` (alias metric) | `nebula.viz-basic` |
| `FrameTable` | `nebula.viz.table` | `nebula.viz-basic` |
| `Heatmap` | `nebula.viz.heatmap` | `nebula.viz-basic` |
| waterfall (Trace) | stays a Trace component | `extensions/trace` |
| axes, scales, legend, tooltip, crosshair, brush, data table, `formatValue`, `adoptChartStyles`, `frame.ts` | kit primitives, stay | `@nebula/ui/charts` (renamed export surface `@nebula/ui/viz-kit`, same entry file for compatibility for one minor) |

Steps: (1) land the interface and `VizHost` with a compatibility shim where `FrameViz` calls `VizHost` and the five types register from a first party pack built in the repo; (2) pages move to `VizHost`; (3) remove the type components from `packages/ui/src/charts` (size budget in `packages/ui/test/size.spec.ts` shrinks; extension bundles grow instead, per pack); (4) `FrameViz` and the five exports are deprecated for one minor, then deleted. The `nebula.viz-basic` pack is a normal extension, `default-on` for new tenants through provisioning (like the other first-party extensions) but removable. `nebula vanilla` mode (core with no extensions) must still pass: tests with zero packs expect the table fallback.

## 10. Security

- **Superseded by sections 14 and 15.** The original text said a type runs in a closed shadow root in the shell realm and that this is "deliberately not a hostile-code boundary; the install approval is the control". The review (`docs/SECURITY-DESIGN-REVIEW.md` S-002, S-008, pass 41 R41-02) found that false for packs from other repositories: the approval shows no permissions while the code holds the session. Third-party types now run in the sandboxed frame of section 15; in-realm mounting is for first-party signed packs only.
- **Permissions (amended: see 15.9).** A visualization pack needs no data permissions: it receives frames from the host and never gets `ctx.data`, `ctx.api` or `ctx.storage` for datasources. Its manifest permission set is expected to be empty; a pack that asks for `datasource:*` is flagged in the approval dialog as unusual and `nebula ext test` fails it.
- **No data egress.** CSP `connect-src 'self'` already blocks calls to other origins; the viz host additionally hands types a `ctx` facade with only `viz`, `log` and `ui.toast` (advisory only, in-realm first-party packs; third-party packs get no `ctx` at all, section 15). Types that load external resources (map tiles, fonts, Vega URLs) need a manifest `net:fetch:<host>` allowlist that the admin reviews at approval (the geo pack declares its tile hosts; the default tile source is a self-hosted or bundled basemap). Frames are never passed to a pack that holds a network permission unless the admin approves "this pack may send data over the network" explicitly (default: no); such a pack gets frames only after that approval. Vega specs with `url` data sources are rejected by the Vega pack unless the host is on its allowlist. Export is local Blob only.
- **Size and CPU.** Per type budgets (declared `size` gz in manifest, enforced by `nebula ext build`; basic pack types ≤ 25 KB gz each, map and Vega packs larger and lazy), frames capped (`maxRows` as now), a mount/update watchdog (host marks the panel `error` after 5 s without return of `mount`; heavy work belongs in a worker the host provides: `ctx.viz.worker(fn)`).
- **Untrusted input.** Options and saved dashboards are data: HTML in titles or markdown is sanitized by the kit's one sanitizer (the Markdown type uses it, no raw HTML, links `rel=noopener`, no `javascript:`), CSV export escapes formula starters, tag cloud/labels are text nodes.
- **Audit.** Install, enable, disable, remove, denied registrations and the first undeclared event are audited. A failed audit write is logged as a warning, never dropped silently. The enable/disable read-modify-write is serialised by an in-process mutex only: two server nodes on one database can lose a concurrent change (last writer wins); both changes are audited, and a compare-and-swap on the config key is the follow-up if multi-node writes become common.

### 10.1 X28.10: sandboxed iframe for third-party packs (the stronger boundary)

Status: planned, not built. In-realm mounting stays only for first-party signed packs (granted `viz:render` by the provisioning mechanism). Every other pack renders in an iframe, so its code cannot reach the shell DOM, storage, same-origin API or navigation, and the only channel out is a message to the host that the host validates.

**Frame.** The host creates one iframe per panel (or one per pack with a message channel per panel) from a Blob or `srcdoc` document it builds, which loads the pack's bundle from `/ext/<id>/<version>/<bundle>` as a module script:

```html
<iframe sandbox="allow-scripts" referrerpolicy="no-referrer" credentialless
        allow="" loading="lazy" title="Visualization: <type title>"></iframe>
```

- `sandbox="allow-scripts"` only: no `allow-same-origin` (the frame gets an opaque origin, so no cookies, `localStorage`, shell DOM or same-origin `fetch`), no `allow-top-navigation*`, no `allow-popups`, no `allow-forms`, no `allow-modals`, no `allow-downloads`, no `allow-pointer-lock`. An empty `allow` attribute turns off every powerful feature (camera, geolocation, clipboard, fullscreen, payment).
- **CSP of the frame document** (set in the `srcdoc` `<meta http-equiv>` and, when served from a URL, as a header; both must match):

```
default-src 'none';
script-src 'self' blob:;
style-src 'unsafe-inline';
img-src data: blob:;
font-src data:;
connect-src 'none';
frame-src 'none';
worker-src blob:;
form-action 'none';
base-uri 'none';
navigate-to 'none'
```

  `script-src 'self'` resolves against the frame's bundle URL (the host serves the bundle with `Access-Control-Allow-Origin: *` and immutable caching, since an opaque origin needs CORS to load a module). `connect-src 'none'` blocks fetch, XHR, WebSocket and EventSource; `form-action 'none'` and `navigate-to 'none'` (where supported; the sandbox flags cover the rest) block navigation and form posts as egress. Packs that declare a tile host get `img-src` extended with exactly the hosts the admin approved in `net:fetch:<host>`, nothing else.

**postMessage contract** (one `MessageChannel` per panel; the host transfers `port2` to the frame in the first message `{ nebula: "viz/1", type: "port" }` with `targetOrigin "*"` because the frame origin is opaque, and ignores any message that did not arrive on its own port). All messages are structured-cloneable JSON, version-tagged `v: 1`, and the host drops any message it does not know, any with extra keys at the top level, and any larger than 1 MiB (frames are sent in row chunks of at most 4096 rows per message, never as one blob over 8 MiB per panel).

Host to frame:

| `type` | payload |
|---|---|
| `init` | `{ id, options, size, theme, locale, mode, input: { timeRange, stats, variables }, apiVersion }` (frames follow as `frames`) |
| `frames` | `{ seq, frame, schema?, rows, last }` row chunks, `seq` increments per data revision |
| `update` | `{ props: Partial<{ options, size, theme, locale, mode, state }> }` |
| `resize` | `{ width, height }` |
| `highlight` | `{ selection \| null }` |
| `export` | `{ reqId, kind }` for `png`, `svg`, `json` |
| `focus` | `{}` |
| `destroy` | `{}` (the host also removes the iframe) |

Frame to host:

| `type` | payload and host validation |
|---|---|
| `ready` | `{ apiVersion }`, once; the host answers with `init` |
| `event` | `{ event: VizEvent }`; allowed only if the type's manifest `interactions` or `capabilities` declare it; fields are checked against the schema of `VizEvent` and field names against the frame columns; at most 60 per second per panel |
| `report` | `{ state, message? }`; `message` is capped at 300 characters and rendered as text |
| `export` | `{ reqId, ok, mime, data: ArrayBuffer }`; `mime` must match the kind, size at most 16 MiB, the host builds the Blob and the download link itself |
| `error` | `{ message, stack? }`; shown in the panel error state, logged, never evaluated |
| `size` | `{ height }` optional content height hint, clamped to the panel |

The host never forwards a frame message to another panel, never exposes `ctx`, and tears the iframe down on a missing `ready` within 5 s, a protocol violation, or 3 `error` messages in a minute (the panel shows the fallback table with "Show data as table"). Frames cross the boundary as data only, so a sandboxed pack still sees the rows of its own panels (the approval text for `viz:render` says so); what it can no longer do is read other panels, other extensions or the shell, or send the rows anywhere (`connect-src 'none'`, no navigation). Conformance suite additions: the same suite runs a pack in the frame and asserts that `fetch`, `window.open`, `top.location` and `document.cookie` all fail.

## 11. Parity target and waves

See `docs/VISUALIZATIONS.md` for the OSD matrix (every type, wave, data shape, options, owner pack). Wave 1 (X28.4) is the core set that makes dashboards useful (the OSD Visualize essentials plus metric/gauge/table). Wave 2 (X28.5) is the rest (maps, Vega, TSVB, Timeline, VisBuilder, logs panel, Grafana-class types).

## 12. Separate repo layout and kit (X28.9)

```
nebula-viz-<pack>/            # one repo per pack, or a monorepo of packs
  nebula.json                  # manifest: id nebula.viz-<pack>, contributes.visualizations[], engines { nebula, sdk, viz }, permissions: []
  src/<type>/index.ts          # register(): ctx.viz.register("nebula.viz.<type>", impl)
  src/<type>/options.schema.json, editor.schema.json, preview.png
  fixtures/<type>/*.frame.json # sample frames: the conformance suite and the type chooser previews use them
  test/                        # `nebula ext test` conformance + type unit tests + visual snapshots
  package.json                 # devDependencies only: @nebula/sdk, @nebula/ui, @nebula/testkit (peer; not bundled)
  .github/workflows/ci.yml     # build, test, size budget, sign
```

- `nebula ext new --kind viz` scaffolds it; `nebula ext build` bundles per type chunk with kit/Preact external (X23 import map), applies the size budget and writes `index.bundled.js` for old kits; `nebula ext pack|sign` produces the `.nebulaext`.
- **Viz test kit** (`@nebula/testkit/viz`): `conformViz(typeId, { fixtures })` mounts the type in a real shadow root and checks: options schema defaults produce a valid mount, `resize` to 0 and to large sizes, every declared `accepts` shape renders, empty and error frames do not throw, no literal colours, axe has no violations in light/dark/compact, keyboard model (Tab, arrows, Home/End, Enter, Escape), `export` kinds equal `capabilities`, events match `interactions`, `destroy` leaves no listeners or timers, theme change re-renders, 200k points stays under the frame budget, no network calls, bundle size under budget.
- **Distribution.** Packs are distributed like any extension source (`docs/EXTENSION-SOURCES.md`: registry, S3, local dir); first party packs live in `extensions/viz-*` of this repo (installed default-on as core extensions, `coreExtension: true`) until they are moved out, with no code change (a pack is relocatable by construction because it depends only on `@nebula/sdk` and the kit).
- **Compat guarantee.** `VIZ_API_VERSION` follows semver; the kit publishes the breaking-change list; the conformance suite of the previous major keeps running in CI for one major.

## 13. Consequences and risks

- One more core surface to keep stable: mitigated by keeping it small (frames in, schemas, mount/update/resize/export/destroy, six events).
- Many small packs: mitigated by packaging per theme (basic, geo, text, builder, flow, advanced) and `dependencies` for suites.
- Bundle load per panel: types load lazily and cache (immutable hashed chunks).
- OSD "saved visualization" object model is intentionally not copied (REFERENCES.md); importers (X28.8) convert to the panel model above.
- Open questions: whether the controls type should write variables directly (current choice: via `options` event to the host, decided in X28.6); whether a type may own query building (VisBuilder: current choice no, it emits `options` with a new `queries[]` patch).

## 14. Threat model (X29.1, 2026-12-27, design agent; reviewer: next pass)

Template: `docs/SECURITY-DESIGN-REVIEW.md` section 2. Findings that this section relies on are S-001 to S-014 in the same file.

### Assets
- A1 the viewer's session and API tokens; A2 the data in every panel (query results, which may hold personal or secret data); A3 secrets in datasources and options (connection names, URLs with tokens in saved queries); A4 the integrity of dashboards (what the panels show: wrong charts mislead decisions); A5 the shell's UI and the person's trust in it (consent, confirm, token display); A6 extension code and its signature chain; A7 availability of the dashboard page and the shell.

### Trust boundaries
- TB-V1 **host (shell) to type code**. Today none (same realm). Target: a sandboxed frame on a separate site, reached only over a private `MessageChannel` (section 15).
- TB-V2 type code to type code: separate frames, no shared realm or storage; frames of different packs never share a port.
- TB-V3 saved dashboard (data) to registry: a dashboard contains a type id, version and options only; options are untrusted data, validated against the type's `optionsSchema` by the host before they reach the frame.
- TB-V4 pack author to tenant: signature, namespace and signer pinning, integrity list, revocation (SECURITY-POLICY sections 5 and 8).
- TB-V5 frame to the outside world: no network, no navigation, no popups (15.2 and 15.3).

### Data flows
| # | Flow | Data | Control |
|---|---|---|---|
| V1 | datasource -> server -> shell | frames | existing API auth, scopes, tenant |
| V2 | shell -> frame | `init` (options, theme, size, contract version), `data` (the panel's frames only, columns the type declared or all if it accepts any, capped rows), `resize`, `theme`, `destroy` | private port, host schema, size caps (15.4) |
| V3 | frame -> shell | `ready`, `heartbeat`, `rendered`, `event` (the six contract events), `export` (bytes, Blob type allowlist), `link` (URL request), `error` | schema and caps, rate limit, user-gesture rules (15.4 to 15.6) |
| V4 | shell -> server -> frame bundle | the pack's files, by digest | authenticated, tenant scoped, integrity pinned (15.7) |
| V5 | importers and the dashboard editor -> options | JSON | optionsSchema validation, size cap, no URLs followed |

### Attackers
Hostile pack author (the main one); hostile tenant admin uploading a pack; hostile dashboard author (options as an attack on the pack: prototype pollution keys, huge arrays, `javascript:` links in labels); hostile data (labels and values designed to break rendering or inject markup); compromised pack signing key; remote web attacker (clickjacking, forcing a dashboard URL); a first-party pack with a bug (in scope: the sandbox applies to everything not first-party signed, and first-party is a short, auditable list).

### Abuse cases
| # | Attack | Stopped by | Test |
|---|---|---|---|
| U1 | Pack reads other panels' frames through `ctx.viz.impl()` or by patching another pack's object | No shared realm; `impl` removed; registry holds frozen wrappers (15.10) | viz e2e "pack B cannot observe pack A" |
| U2 | Pack acts as the admin viewing it (installs extensions, mints tokens) | Frame has no cookie, no storage, no `/v1` access; bridge exposes no API calls to viz packs at all; server refuses tokens not bound to the pack | hostile viz fixture |
| U3 | Pack sends frames to an attacker host (fetch, beacon, WebSocket, image, CSS url, form, navigation, popup, WebRTC, DNS prefetch) | Sandbox document CSP, `frame-src` exact, sandbox flags, no nested frames, no `allow-popups`, preamble that removes `RTCPeerConnection`, `X-DNS-Prefetch-Control: off`; separate site | egress canary suite (X30.19) |
| U4 | Pack steals what the person types or sees in the shell (keystrokes, token display) | Frame is a separate document; keystrokes in the shell never reach the frame's listeners | e2e: key typed in shell input is not delivered to a frame listener |
| U5 | Pack fakes a shell dialog or login inside its panel | Frame is clipped to its rect, cannot enter the top layer, provenance badge drawn by the shell outside the frame, shell dialogs only in the top layer, no fullscreen, `link` requests confirmed by the shell | clickjacking e2e (15.8) |
| U6 | Pack floods the bridge, allocates memory or loops forever | Rate and size limits, heartbeat kill, ready and render deadlines, frame destroyed and type auto-disabled for the page after 3 strikes, separate site for process isolation | flood and busy-loop tests |
| U7 | Pack file changed after approval | `web.integrity` in the signed manifest, `integrity` on the frame script, server-side digest in the frame URL, periodic directory verify | hash mismatch test |
| U8 | Pack takes over another pack's type id or alias | One install check on every path, namespace ownership, signer pinning, blocked/revoked packs never own an id | clash tests on each path |
| U9 | Vulnerable pack version stays alive | Revocation and kill switch event destroy frames of open pages within seconds | revoke-while-open e2e |
| U10 | Hostile options (`__proto__`, giant arrays, deep nesting) | Host validates against `optionsSchema` (own size and depth caps: 64 KB, depth 16), delivers via structured clone (no prototype chain), frame preamble freezes intrinsics | schema tests |
| U11 | Hostile frame message (wrong shape, wrong type, huge) | Schema validation in the shell, unknown `t` dropped and counted as a strike | bridge fuzz test |
| U12 | Export used as exfil or XSS (SVG, HTML) | Export Blob types limited to `text/csv`, `application/json`, `image/png`, `image/svg+xml` sanitized by the shell, downloaded as attachment, CSV formula escaping in the shell (not trusted from the frame) | export tests |

### STRIDE
- **S**: sender identity is the private port plus `event.source`; origin is `"null"` and never trusted. Type ids are owned (U8). The shell's chrome is distinguishable (U5).
- **T**: integrity list and signature (U7), options validated (U10), frames are copied (structured clone), the frame cannot change the shell DOM.
- **R**: install, enable, disable, revoke, strike and kill events and export requests are audited with extension id and version.
- **I**: no network from the frame (U3), only needed columns, no tokens or datasource ids in any message, export gated by user gesture.
- **D**: limits and watchdogs (U6); one pack cannot block another pack's frame in a separate process (needs the separate site); a failing pack gets the `error` fallback, the rest of the page works.
- **E**: no API access from viz packs at all; step-up and extension-bound tokens for any other extension kind (SECURITY-DESIGN-REVIEW S-002).

### Residual risk and decisions
1. WebRTC and DNS prefetch cannot be blocked by CSP in all browsers; the preamble removal and the absence of nested frames reduce it; an end-to-end canary test is the detector; **accepted** until a browser feature exists (owner: design agent, review date 2027-03-31).
2. A frame can draw misleading chart content (wrong numbers). Mitigation: "view data" always shows the host's table over the same frames (`FrameTable`); the panel menu shows the pack, version and signer. A hostile pack author can still mislead; the signature chain and review are the control. **Accepted.**
3. A busy loop in a browser that does not process-isolate sandboxed frames of another site can freeze the tab; heartbeat and the user-visible "stop this panel" action limit the time. **Accepted** for browsers without site isolation; documented.
4. First-party packs run in the realm. A bug there is a bug in core code and gets core review, the scans and the same SLA.

### Response plan
A hole in a pack: revoke its range (`SECURITY-POLICY.md` section 5), the kill switch destroys live frames, dashboards show the `blocked` fallback with the data table, the author must **bump, rebuild (new bridge SDK if needed), re-sign**. A hole in the sandbox runtime (core): hotfix release within the SLA; if the runtime cannot contain a pack, the operator turns off third-party packs with `viz.third_party=false` (the fallback panels stay usable); the contract `engines.runtime` is bumped when authors must rebuild.

## 15. Amendments from the review: the sandboxed runtime for visualization packs

This section is binding and replaces the in-realm mount for every pack that is not first-party. It is also the reference for any extension that later runs in an iframe (`web.isolation: "iframe"`, the default for third-party extensions after S-002).

### 15.1 Shape

A pack's types are mounted by the **frame loader** of the shell (`VizHost` creates the frame; no pack code runs in the shell realm).

```
shell page (origin O_shell)
  -- <iframe sandbox="allow-scripts" src="https://<sbx-site>/_sbx/<ext>/<rev>/frame.html"
            referrerpolicy="no-referrer" allow="" loading="eager" csp="<15.2 CSP>">
         sandbox document (opaque origin, no cookies, no storage, no network)
           loader (fixed runtime, shipped by core, hash known to the shell)
           pack bundle (<script type=module integrity=...>)
  <-> private MessageChannel port (15.4)
```

`<sbx-site>` is a **different site** (registrable domain) from the shell, for example `nebula-sbx.example` for `nebula.example`, served by the same binary on a second listener or by the reverse proxy (config `viz.sandbox_origin`, required in production; for development a different port on `localhost` is a different origin but the same site, which gives no process isolation: the dev default shows a banner). Reasons: process isolation (a busy loop or crash stays in its process, S-014 e), no shared cookies (SameSite is by site), the frame URL cannot be a shell route even by mistake.

### 15.2 Documents and headers

Response of `/_sbx/<ext>/<rev>/frame.html` (generated by the server for the pack's immutable revision, cacheable `immutable`, identical bytes for all tenants):

```
Content-Security-Policy: sandbox allow-scripts;
  default-src 'none'; script-src 'self' 'sha256-<runtime hash>'; style-src 'unsafe-inline';
  img-src data: blob:; font-src data:; media-src data: blob:; worker-src blob:;
  connect-src 'none'; frame-src 'none'; object-src 'none'; form-action 'none';
  base-uri 'none'; frame-ancestors https://<shell-origin>; navigate-to 'none'
Permissions-Policy: accelerometer=(), camera=(), display-capture=(), fullscreen=(), geolocation=(), microphone=(), payment=(), usb=(), clipboard-read=(), clipboard-write=()
Referrer-Policy: no-referrer
X-Content-Type-Options: nosniff
X-DNS-Prefetch-Control: off
Cross-Origin-Resource-Policy: cross-origin    (frame.html and the bundle: public, content addressed; CORS for module scripts: Access-Control-Allow-Origin: *)
Cross-Origin-Opener-Policy: same-origin
```

- The header `sandbox allow-scripts` makes the document opaque-origin **even if someone navigates to the URL directly** (S-001 lesson): the sandbox is not only the `<iframe sandbox>` attribute. The same header is sent on every file under `/_sbx/`.
- `style-src 'unsafe-inline'` is the one concession (chart libraries set `style` attributes); it is acceptable because the document has no network and no secrets; images are `data:` and `blob:` only so CSS `url()` cannot reach out. `navigate-to` is not implemented by browsers today; it is listed for the day it is, and the real control is the parent's `frame-src` (15.3).
- `frame-src 'none'` in the document: **no nested frames**, so a pack cannot obtain a pristine realm with an untouched `RTCPeerConnection` or a fresh `fetch`; `worker-src blob:` allows the host provided worker (`ctx.viz.worker`) whose `blob:` script inherits the document's CSP (no network in a worker either).
- The frame's CSP is also set through the iframe `csp` attribute (Chromium) so a pack served by a misconfigured server still cannot loosen it.
- A file is served under `/_sbx/` only for an extension revision that is assigned to the caller's tenant (cookie-less: the check uses a **signed URL token** in the path, minted by the shell through `GET /v1/visualizations/{id}/frame` with 5 minute validity and bound to tenant, extension, rev; the token is not a credential for anything else and the bundle is public by content, so a leak of it exposes nothing but the code).

### 15.3 The shell page changes (and what must not change)

- `frame-src` of the shell moves from `'none'` to the **exact sandbox origin** (`frame-src https://<sbx-site>`), **never `'self'`**. With `'self'` an extension in the realm could iframe a same-origin file with no CSP (S-001, S-014 a). This change ships only together with the S-001 fix (X30.1).
- That `frame-src` is also what stops a sandboxed frame from navigating itself to a hostile URL to carry data in the query string: the parent's `frame-src` is checked on every navigation of the child, so `location = "https://evil/?d=..."` is refused. This is a test (X30.19), not an assumption.
- Everything else in `shellCSP` stays; the nonce and Trusted Types change of S-010 is independent.
- `iframe` attributes, always: `sandbox="allow-scripts"` and nothing else. **Never** `allow-same-origin` (with `allow-scripts` it lets the document remove its own sandbox), `allow-top-navigation`, `allow-top-navigation-by-user-activation`, `allow-popups`, `allow-popups-to-escape-sandbox`, `allow-forms`, `allow-modals`, `allow-downloads`, `allow-pointer-lock`, `allow-presentation`, `allow-orientation-lock`, `allow-storage-access-by-user-activation`. A unit test asserts the string equals `allow-scripts`; a lint rule in the scanner (X29.2) fails any `allow-same-origin` in shell or extension source.

### 15.4 Bridge: `postMessage` schema, identity, limits

**Identity.** The frame's origin is `"null"`, so `event.origin` carries no information and `targetOrigin` must be `"*"`. Therefore:

1. The shell creates a `MessageChannel`, keeps `port1`, and sends `{t:"init"}` with `port2` transferred in a single `postMessage(msg, "*", [port2])` **only after** `iframe.load` fired and **only to** `iframe.contentWindow` of the frame it created. The `init` message carries no secret (nothing in it is sensitive if a hostile page received it).
2. After `init` all traffic uses the port. The shell ignores `window` `message` events entirely for this purpose (a `window` listener that sees a message with `event.source !== iframe.contentWindow` drops it and counts a strike against the sender's frame if any).
3. A port is bound to one frame, one pack, one panel instance; it is never given to anything else; a new mount makes a new frame and a new channel.

**Messages** (version `1`; every message is a plain object `{v:1, t, seq, ...}`, `seq` increases by one per sender; the receiver validates with a closed JSON Schema (`additionalProperties:false`), rejects unknown `t`, depth over 8, string over 64 KB, array over 100 000 items; structured clone only, no functions, no non-plain objects):

| Direction | `t` | Fields | Caps |
|---|---|---|---|
| shell to frame | `init` | `contract` (VIZ_API_VERSION), `typeId`, `options`, `theme` tokens, `size`, `locale`, `mode` | options 64 KB after validation |
| shell to frame | `data` | `frames` columnar (`names`, `types`, typed arrays transferred), `queryRefs` | 10 MB per message, rows capped by the panel's `maxRows`; no query text, no datasource ids, no connection details unless the type declares `needsQuery` and the admin allowed it |
| shell to frame | `resize`, `theme`, `options`, `destroy` | small | 8 KB |
| frame to shell | `ready` | `contract`, `capabilities` | once, within 5 s of `init` |
| frame to shell | `heartbeat` | `seq` | every 1 s |
| frame to shell | `rendered` | `dataSeq`, `ms` | per `data`, within 5 s |
| frame to shell | `event` | `name` in the six contract events, `payload` matching that event's schema | 4 KB, 30 per second |
| frame to shell | `export` | `kind` in `csv|json|png|svg`, bytes | one per user gesture, 20 MB, `svg` sanitized by the shell |
| frame to shell | `link` | `url` (http or https) | needs a user gesture seen by the shell in the last 3 s and shows a confirmation naming the host; never navigates silently |
| frame to shell | `error` | `message` | 500 characters, drawn as text |

**Rates.** Frame to shell: 60 messages per second sustained (burst 120) and 1 MB per second; shell to frame: coalesced (latest `data` wins). Over a limit: drop, count a strike. 3 strikes, a malformed message, or any over-size message: the shell **destroys the frame**, marks the panel `error` ("misbehaved: <pack>"), disables that type for the page session and writes an audit entry (`viz.frame.killed`, extension, version, reason). The panel shows the host's data table (section 7 fallback).

**Event handling in the shell.** Event payloads are data: the shell checks that field names exist in the panel's frames, that time ranges are numbers within the dashboard's range limits, that filter values are scalars, and then maps them to the same internal calls a person's click would make. A frame can never trigger a command, navigation, API call or dialog except through `event`, `export` and `link` as above.

### 15.5 Heartbeat and kill

The shell expects `ready` within 5 s of `init`, `heartbeat` every 1 s (kill after 3 missed), `rendered` within 5 s of each `data`. Kill means `iframe.remove()` (the browsing context and its workers are discarded) and a new frame only on the user's "Retry". A page-wide watchdog also stops mounting new frames for a pack that was killed twice. Because of process isolation (15.1) a stuck frame does not freeze the shell; where the browser does not isolate it, the shell still responds after the kill because the heartbeat check runs in the shell, not in the frame.

### 15.6 Data to the frame

The frame gets the minimum: the panel's frames (after the host's transforms), the options, theme tokens and size. Never: tokens, cookies, user or tenant identity, datasource ids or URLs, other panels' data, dashboard variables that are not part of this panel's queries, the page context or screenshots. Frames are copied (structured clone), so the frame cannot mutate the shell's data. The approval dialog for a pack says in words: "Sees the data of every panel that uses its charts. Cannot contact any server, cannot read anything else." and lists the pack's declared size and whether it requests `net:fetch` (not allowed in the frame: map tiles are fetched by the **host** from the tile allowlist and passed as `blob:` images, or are bundled).

### 15.7 Bundle hash pinning

1. `nebula ext build` writes `web.integrity` (sha384 of every file under `web/`) into the manifest; the archive signature covers the manifest.
2. The server builds `frame.html` for a revision: `<script type="module" src="./<entry>" integrity="sha384-..." crossorigin="anonymous">` and refuses to serve a file under `/_sbx/` whose digest differs from the list (and the server verifies the directory periodically, S-007).
3. The shell computes the expected loader hash and the pack entry hash from `/v1/visualizations` (`bundleIntegrity`) and passes the entry hash in the signed frame URL token; a mismatch between what the list says and what was served fails the mount with "integrity check failed" and an audit entry.
4. Hashes do not replace the signature: they bind the bytes that run to the bytes the admin approved.

### 15.8 Clickjacking and UI deception

- The frame is clipped to its panel box (`overflow:hidden; contain:strict; isolation:isolate`), has no `fullscreen` permission, cannot enter the top layer, and every shell dialog is a top-layer `<dialog>` in a closed root (R37, R38) that draws above frames. Frames never receive focus programmatically from the shell outside the panel; the keyboard order enters and leaves the frame by Tab like any panel.
- The shell draws the **provenance badge** (pack name, "third party" or signer label, version) in the panel chrome outside the frame, and the panel menu shows it too. A sandboxed frame draws no chrome the shell would accept as its own.
- The shell page remains unframeable (`frame-ancestors 'none'`); the sandbox documents can be framed only by the shell origin (`frame-ancestors https://<shell-origin>`), so another site cannot embed a pack to use the frame loader for its own purposes.
- `link` requests show the shell's own confirmation with the destination host; a frame cannot open windows (no `allow-popups`), cannot navigate the top window, cannot submit forms.
- Dashboards that embed many third-party panels show the badge on each; there is no "hide provenance" option.

### 15.9 Permissions, consent and policy (replaces the section 10 paragraph on permissions)

- A viz pack's manifest permission set must be empty; the scanner and the install check fail a pack that asks for anything else (`datasource:*`, `net:fetch:*`, `kv`, `secret:*`): a pack that needs network (tiles) declares `viz.tiles: [host...]` which the **host** fetches.
- Install shows, in plain words, what the sandbox gives and takes (15.6), the signer and key fingerprint (pinned, S-004), and "third-party code that draws your data".
- Tenant policy `viz.third_party` (default: `signed-only`): `off` (only first-party packs), `signed-only`, `any` (development). Per datasource option "do not render with third-party packs" (a datasource can be marked sensitive: only first-party packs).
- Tenant admin approval is per pack version range; a new major version that changes `accepts` or capabilities needs approval again.

### 15.10 Registry, ids and the facade (R41-01, R41-03, R41-04, R41-06 resolved here)

- The registry in the shell holds **frozen wrappers** bound at registration; `ctx.viz.impl` does not exist; the host accessor is module-private; `register(type)` succeeds only for an id the resolved list says this extension owns and that is `enabled`; a second `register` for a live id is refused.
- First-party in-realm packs: allowed only if `signedBy` is in the operator's first-party key list **and** the extension id has the first-party prefix (S-004). They get the same bridge shape (frames in, events out) through an in-process adapter so the contract is the same and the frame can be turned on for them later without author work.
- Id ownership is decided by (1) first-party prefix and key, (2) the pinned signer, (3) the earlier installation, never by sort order; a blocked or revoked pack owns nothing. The same check runs on install, upload, update and rollback, and as a backstop in `viz.List`. Aliases obey the id rule. The Go validator checks id format (dotted lower case, at most 100 characters), title and description length, alias count, `bundle` path (relative, no `..`, no scheme), enums, `accepts` limits; `optionsSchema` compiles with a deny-all loader (S-015).

### 15.11 What authors redo

Pack authors: rebuild with the bridge SDK (`@nebula/sdk/viz-frame`, `nebula ext build --kind viz`), which produces the entry that talks to the loader instead of calling `ctx`; remove any use of `document` outside the given root element, `window.parent`, `localStorage`, `fetch`, `XMLHttpRequest`, `WebSocket`, `eval` (all are blocked or absent in the frame); declare an empty permission set; set `engines.viz` and `engines.runtime`; **bump the version, rebuild, re-sign**. Packs built before this change have no `web.integrity` and no bridge entry: they are listed `incompatible` ("needs rebuild for the sandbox runtime"), never mounted in the shell realm unless first-party.

### 15.13 Roots handed to in-realm packs (H-9, amendment of the interim state)

Until the sandboxed runtime (X30.2) ships, first-party packs run in the shell realm. Rules for the host: `VizHost` creates one **closed** shadow root per type instance, keeps it in a private map, and passes the type only that root; no parent element, `ctx` page handle or container is passed, and Dashboards, Explorer, Metrics and Trace pass none (they only call `VizHost`). Components that the shell mounts for extensions (agent panel blocks and panels) get closed roots as well. Effect: another panel's drawn content is unreachable. **Limit, stated plainly:** a ShadowRoot always exposes `.host`, and any appended node has `getRootNode()`, so a same-realm pack can still reach the tree that contains its host (the page's chrome). A facade cannot hide this; a same-origin frame does not either (`frameElement` is recoverable through another frame). Therefore third-party packs must not run in-realm (section 15.1); the regression `tests/ui/viz-isolation.spec.mjs` pins the current behaviour and must be flipped to "nothing reachable" with X30.2. Third-party pack impact (advisory format): *Affected: packs that relied on an open root (`host.shadowRoot`) or on reaching Dashboards' DOM. Action: none for packs that only draw into `root`; rebuild against the next kit. Third-party packs are moved to the sandboxed frame by X30.2 anyway.*

### 15.14 As built: first slice of X32.2 (2026-12-28)

Built: sections 15.1 to 15.6, 15.8 and the token part of the design; the differences from the text above are decisions, not omissions.

- **Document and CSP.** `/_sbx/frame/<rev>/frame.html` (not `/_sbx/<ext>/<rev>/`): one document for every pack, because the pack's bytes do not travel as a sub resource. The runtime is an **inline script pinned by sha256** (`script-src 'sha256-...' blob:`), `rev` is derived from that hash. `worker-src 'none'` (stricter than `blob:`; a host worker for `ctx.viz.worker` can come later). `frame-ancestors` is `'self'` in development and `viz.sandbox_shell_origin` when `viz.sandbox_origin` is set; `viz.sandbox_origin` that shares a registrable domain with the shell is refused outside `--dev` (R43-07; the registrable domain check is a conservative label heuristic, not the public suffix list).
- **Pack bytes.** The **shell fetches the bundle from `/ext/` with the person's own credential** (no signed frame URL, no `/_sbx/<ext>/` file serving) and sends it over the bridge; the frame imports it as a blob module. Consequence: no per frame signed token and nothing to leak in a URL (R43-09); a pack must be one self contained module. The frame has no way to fetch anything. `web.integrity` (15.7 items 1 and 2, S-007) is **not** built: the bytes the shell fetched are not yet compared to an approved digest (new X32 task).
- **Frame hardening.** The runtime removes the network and window globals before the pack exists (R42-02) and nulls `contentWindow` of frames and objects. `window[0]` on a nested `about:blank` frame is not hidden (residual, `docs/ISOLATION.md`).
- **Bridge.** As 15.4 with these changes: the handshake is one `window` message to `iframe.contentWindow` and everything after is on the private port; messages are validated by `shell/viz/sandbox/protocol.ts`; the heartbeat, ready and render timers are in `channel.ts`; kill removes the iframe and the pack is off after two kills on the page. **R43-04:** no gesture rule; every `link` request shows the shell confirmation with the full URL, at most one per 10 s, a faster second request kills the frame. **R43-05:** export bytes are checked (PNG signature, SVG without script, foreignObject, event handlers, DOCTYPE or external references) and returned only as a Blob; nothing is parsed into the DOM, the host's existing PNG path draws the SVG through an `<img>`. **R43-09:** at most 12 live frames per page (the 13th panel shows the fallback with the reason), data is copied by `postMessage` before it is transferred, and a panel's frames are capped at one million cells.
- **Tokens (S-002 item 4, S-003, S-034).** `POST /v1/extensions/{id}/sandbox-token` (`mintExtensionToken`) returns an HMAC signed token for (tenant, person, extension id), 10 minutes, scopes `read` and `write` only, no roles, empty data source allowlist, `AuthMethod` `ext-bound` (automated for every person/automation rule). The shell holds it (the frame never does: R43 "the 60 s bearer is exfiltratable") and attaches it to `/v1/ext-storage/<ext>/user/...` calls. Only operations marked `x-nebula-ext-token` accept it (today the four storage operations); `Server.authenticate` rejects it on every other route, MCP and `/ext/`. The server sets the caller extension from the token and answers 403 `ext_claim_mismatch` to a different `X-Nebula-Ext`. The `kv` grant is required to get a token, so a pack approved with `viz:render` alone has no storage. Not built: the full permission to operationId map (`x-nebula-ext-permission`), audit `via` on every call (only the mint is audited), step-up, `engines.runtime`.
- **Registry and ids (15.10).** `viz.Service` decides the runtime per pack: `realm` for first-party (or the explicit dev key), `frame` when the sandbox is on, blocked ("needs sandbox support") when `viz.sandbox` is off. The loader never returns an in-realm implementation for a `frame` type and never activates its extension in the realm; a third-party extension that has other contributions than visualizations still loads in the realm for those (the rest of X32.2).
- **Not built here:** nested viz containers, `ctx.viz.worker`, tiles through the host (`viz.tiles`), `viz.third_party` policy and per datasource sensitivity, server side `viz.frame.killed` audit (the shell reports through its audit hook; the console shows it).

### 15.12 Required tests (X30.19, X28 lanes)

Egress canaries for every channel (fetch, beacon, WebSocket, EventSource, image, CSS url, form, link, `window.open`, `location`, WebRTC, DNS prefetch) against a local canary server; the iframe attribute is exactly `allow-scripts`; the sandbox document served directly has an opaque origin; frame cannot read cookies, storage or `parent`; flood, oversize and malformed messages kill the frame; busy loop is killed by heartbeat; `postMessage` from another window is ignored; hash mismatch refuses the mount; revoke while open destroys the frame; keystrokes in the shell are not delivered to the frame; a pack cannot register another pack's id; export blob types and CSV formula escaping.
