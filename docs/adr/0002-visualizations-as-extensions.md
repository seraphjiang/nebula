# ADR 0002: visualizations are extensions, the interface is core

Status: proposed (backlog X28.1), 2026-12-27. Follows ADR 0001 (docs/decisions/0001-extension-owned-interfaces.md). The user's rule: the visualization interface is core in `@nebula/sdk`; every visualization type is an extension, none is built into core, each can live in its own repo, be installed, disabled or removed per tenant, and dashboards must degrade gracefully when a type is missing or disabled. Goal: feature parity with every OpenSearch Dashboards (OSD) visualization type (matrix: `docs/VISUALIZATIONS.md`).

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
    "preview": "web/preview.svg",         // static thumbnail for the type chooser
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

**Honest statement of the boundary (R41-02).** A visualization pack runs in the shell realm, like every extension (`docs/ISOLATION.md` limits 1, 4 and 5). The `ctx.viz` facade and the frames-only props remove convenience, not capability: pack code has `document`, same-origin `fetch` and navigation, and it receives every frame rendered with its types. The facade is advisory. The controls today are the install approval, the `viz:render` permission and the id rules below; the stronger boundary is the iframe sandbox of X28.10 (below), required before packs from outside the repository are offered without a warning.

- A type is extension code in a closed shadow root with the same isolation as any extension. Deliberately not a hostile-code boundary until X28.10 ships.
- **Permission `viz:render`.** A manifest that contributes visualizations MUST request `viz:render` (the manifest validator refuses it otherwise; `schema/extension.manifest.schema.json` lists it). The approval dialog and the Store show it as "Can see the data shown in panels of its types". It is granted like any permission: first-party extensions shipped with the server are installed default-on with the permissions they request (`core/provision`, `coreExtension`), signed packs are approved by an admin, unsigned and third-party packs get nothing until an admin grants it (default deny). The server lists a pack without the grant as `blocked`, the SDK refuses `ctx.viz.register` without it, and an admin cannot switch such a type on. Beyond `viz:render` a pack needs no data permission: it never gets `ctx.data` for datasources; a pack that asks for `datasource:*` is flagged in the approval dialog as unusual and `nebula ext test` fails it.
- **No implementation leaks (R41-01).** `ctx.viz` has no `impl` accessor. Only the shell's `VizHost` reads implementations, through `VizRegistry.hostImpl(id)` on the registry instance the shell owns (extensions are handed `api()` facades, never the registry). `register` is allowed only for an id the extension declares AND the resolved list gives to this extension in state `enabled`; a second live registration of the same id from the same extension is refused. The registry keeps a frozen wrapper (`mount`, `suggest`, `score`, `migrate` captured once), so mutating the original object later changes nothing.
- **Ids and aliases (R41-03, R41-04).** Ids and aliases share one namespace per tenant. One hook (`viz.Service.CheckInstall`) runs on every path that puts a manifest in front of a tenant: local install, upload review, registry install, stage update, approve update, rollback. A clash is a refusal with `viz_id_clash` (also for an update; there is no "blocked" state for new clashes), and the install and upload dialogs show the error text. Refused: a type id that equals another extension's type id or alias, an alias that equals another type's id or another extension's alias, an alias that equals an id in the same pack. For content installed before the hook existed the owner of a clashing id is the first by (verified, first-party or signed, then earlier installed, then id), never the alphabetical one alone; the others are listed `blocked` with the reason, and clashing aliases are dropped from the list. The SDK resolves an exact id first; an alias resolves only when one usable type claims it, two claimants resolve as `blocked`.
- **Schemas are data.** `optionsSchema` and point schemas compile with every loader denied (`manifest.CompilePointSchema`): `$ref` to `file:`, `http(s):` or any other resource fails with a generic message that never quotes content; only `#` fragments inside the document resolve. `validateVisualizations` also checks id format (dotted lower case, at most 100), title (1 to 80), description (400), alias count (32) and syntax, `accepts` count, capabilities and interactions enums, and that `preview` and `web.entry` are plain relative paths (no `..`, scheme, backslash or leading slash).
- **No data egress.** CSP `connect-src 'self'` blocks calls to other origins but not navigation or form posts; X28.10 closes that. Types that load external resources (map tiles, fonts, Vega URLs) need a manifest `net:fetch:<host>` allowlist that the admin reviews at approval (the geo pack declares its tile hosts; the default tile source is a self-hosted or bundled basemap). Frames are never passed to a pack that holds a network permission unless the admin approves "this pack may send data over the network" explicitly (default: no). Vega specs with `url` data sources are rejected by the Vega pack unless the host is on its allowlist. Export is local Blob only.
- **Size and CPU.** Per type budgets (declared `size` gz in manifest, enforced by `nebula ext build`; basic pack types at most 25 KB gz each, map and Vega packs larger and lazy), frames capped (`maxRows` as now), a mount/update watchdog (host marks the panel `error` after 5 s without return of `mount`; heavy work belongs in a worker the host provides: `ctx.viz.worker(fn)`).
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
  src/<type>/options.schema.json, editor.schema.json, preview.svg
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
