# Visualizations: OSD parity matrix and packs (X28.1)

Design: `docs/adr/0002-visualizations-as-extensions.md`. The interface (`@nebula/sdk` `viz.ts`, `VizHost`, registry, fallback) is core; every type below is an extension contribution (`contributes.visualizations`), provided by a pack. Types can move to their own repo and be disabled per tenant. Ids are `nebula.viz.<type>`; packs are `nebula.viz-<pack>`.

Waves: **W1** = X28.4 (the useful core set), **W2** = X28.5 (rest). Status "today" refers to `packages/ui/src/charts` before X28.3.

## Packs (proposed ids)

| Pack id | Types | Wave | Notes |
|---|---|---|---|
| `nebula.viz-basic` | timeseries, bar, pie, table, stat, gauge, goal, heatmap | W1 | Replaces today's built-ins (X28.3); default-on for new tenants, removable |
| `nebula.viz-text` | markdown, tagcloud | W1 | Small, no data permissions; markdown through the kit sanitizer |
| `nebula.viz-controls` | controls (input controls) | W1 | Emits `options` events that Dashboards turns into variables (M8.10) |
| `nebula.viz-flow` | sankey, treemap, state-timeline, gantt, topn, histogram, scatter, bar-gauge | W2 | Grafana-class and OSD Gantt |
| `nebula.viz-geo` | region-map, coordinate-map, maps (layers), geomap | W2 | Needs tile host allowlist; bundled low-zoom basemap |
| `nebula.viz-logs` | saved-search (logs panel), log-volume | W2 | Wraps the Explorer result table in a panel |
| `nebula.viz-advanced` | tsvb, vega, timeline, visbuilder | W2 | Each is a mini-language or builder; own options and a custom editor |
| `nebula.viz-trace` (later) | service-map, flame-graph, node-graph, trace-waterfall | W2+ | May stay in `extensions/trace` and register from there |

## Parity matrix

Shapes: `ts` = timeseries frame(s) (time column plus number columns, labels), `tbl` = table frame (string and number columns), `1n` = one number or one-row table, `multi` = several named frames (`queries[]`), `geo` = lat/lon or geohash/code columns, `txt` = no data needed. Options listed are the `optionsSchema` essentials (all have unit, decimals and thresholds where sensible via kit widgets).

| OSD type (or Grafana-class) | Nebula id | Pack | Wave | Data shape | Options needed | Notes / gap vs today |
|---|---|---|---|---|---|---|
| Line | `nebula.viz.timeseries` (mode line) | basic | W1 | ts | stacking, line width, points, interpolation (linear, smooth, step), axis (left/right, log, min/max), legend (position, values), tooltip mode, thresholds, null handling (gap, zero, connect), series overrides (colour, axis, unit), annotations | Exists as TimeSeries; add multi axis and overrides |
| Area | `nebula.viz.timeseries` (mode area) | basic | W1 | ts | as line plus fill opacity, stacked, percent stacked | Exists (kind area) |
| Vertical bar (grouped, stacked, percentage) | `nebula.viz.bar` (orientation vertical) | basic | W1 | tbl or ts | x field, series split field, stacking none/stacked/percent, bar width, labels, axis, legend, thresholds | Today only a single-series list; add grouping and time buckets |
| Horizontal bar | `nebula.viz.bar` (orientation horizontal) | basic | W1 | tbl | as vertical, sort, limit (top N), "other" bucket | Exists as BarChart |
| Pie / donut | `nebula.viz.pie` | basic | W1 | tbl (1 string, 1 number) | donut ratio, label (name, value, percent), legend, limit and "other", sort, colours | New |
| Metric (single value) | `nebula.viz.stat` | basic | W1 | 1n, tbl, ts | reducer (last, mean, min, max, sum, count), colour mode (value, background), sparkline, text size, thresholds, several values layout, prefix/suffix | Exists as StatPanel; add reducers and multi value (OSD Metric shows several) |
| Gauge | `nebula.viz.gauge` | basic | W1 | 1n | min, max, ranges/thresholds, arc style (arc, circle), labels, unit | New |
| Goal | `nebula.viz.goal` | basic | W1 | 1n | target, ranges, show percent, orientation | New (gauge variant, same pack, shared code) |
| Data table | `nebula.viz.table` | basic | W1 | tbl | columns (show, order, width, unit, cell type: text, bar, colour, link, sparkline), sort, page size, totals row, row filter, split tables by field, copy and CSV | Exists as FrameTable; add pagination, column config, cell types, totals |
| Heat map | `nebula.viz.heatmap` | basic | W1 | tbl (x, y, value) or ts (histogram buckets) | colour scheme, scale (linear, log), range, bucket labels, legend, cell values | Exists |
| Tag cloud | `nebula.viz.tagcloud` | text | W1 | tbl (term, weight) | orientation, font size range, scale, max tags | New (SVG layout, no deps) |
| Markdown | `nebula.viz.markdown` | text | W1 | txt (variables optional) | markdown text, font size, variable interpolation `${var}` | New (sanitized) |
| Controls (input control) | `nebula.viz.controls` | controls | W1 | tbl (option lists) | controls list: kind (options list, range slider, text), field, label, multiselect, dynamic options query, parent control | Events `options`; becomes dashboard variables (X28.6) |
| Region map | `nebula.viz.region-map` | geo | W2 | geo (code or name + number) | region set (world countries, US states, EU, custom GeoJSON by upload), join field, colour scale, legend | Boundary files shipped in pack, no network |
| Coordinate map | `nebula.viz.coordinate-map` | geo | W2 | geo (lat/lon or geohash + value) | clustering, marker size by value, heat layer, zoom to data, tiles | Tile host allowlist |
| Maps (OSD maps plugin: layers) | `nebula.viz.maps` | geo | W2 | geo, multi | layers (basemap, markers, polygons, heat), per layer query ref, style, zoom/centre, tooltips | Multi layer; query per layer |
| Geomap (Grafana) | `nebula.viz.geomap` | geo | W2 | geo | same as maps with data layers; merged with `maps` if code sharing works | Optional alias |
| TSVB (time series visual builder) | `nebula.viz.tsvb` | advanced | W2 | multi (ts) | panel kind (time series, top N, gauge, metric, markdown, table), series list with aggregation, split by, filter, formula/math, axis, annotations, "ignore global filter", own index/datasource per series, olap-style pipeline | Custom editor; aggregations run in the datasource query, not in the type |
| Vega / Vega-Lite | `nebula.viz.vega` | advanced | W2 | multi (named datasets) | spec JSON (editor with validation), data bindings to query refs, signals bound to dashboard time | URL data refused; sandboxed worker for expression evaluation; no `eval` (use vega expression interpreter) |
| Timeline (OSD Timeline expressions) | `nebula.viz.timeline` | advanced | W2 | multi (ts) | expression text (`.es(...).derivative().label()`), interval, chart type per series | Expression parser in the pack; datasource calls are host queries; maps functions to Nebula queries |
| VisBuilder | `nebula.viz.visbuilder` | advanced | W2 | tbl | drag fields to dimension/metric slots; chosen chart (table, bar, line, area, metric); same options as that type | Emits `options` patch with new `queries[]` and a delegate type; reuses basic types |
| Saved search (logs, Discover) | `nebula.viz.saved-search` | logs | W2 | tbl (log rows) | columns, sort, row height, field formatting, expand row JSON, filter-on-click, level colouring, wrap | Re-uses Explorer result renderer; the log panel |
| Log volume histogram | `nebula.viz.log-volume` | logs | W2 | ts | stack by level, bucket size | Explorer's histogram as a type |
| Gantt chart (OSD plugin) | `nebula.viz.gantt` | flow | W2 | tbl (id, start, end/duration, group) | group by, label, colour field, time axis | Also covers span-style timelines |
| State timeline (Grafana) | `nebula.viz.state-timeline` | flow | W2 | ts (state/enum per series) or tbl | value mappings (value to text and colour), merge equal values, row height, show values | New; also "status history" via option |
| Top N | `nebula.viz.topn` | flow | W2 | tbl | field, metric, N, sort, bar or list, "other", links | Horizontal bar plus rank list, thin wrapper over bar |
| Sankey | `nebula.viz.sankey` | flow | W2 | tbl (source, target, value) | node width/padding, colour by node/link, align, min value, labels | Cycles rejected with an error state |
| Treemap | `nebula.viz.treemap` | flow | W2 | tbl (path columns + value) | hierarchy fields, size field, colour field, tiling, depth, labels | Also OSD observability treemap |
| Histogram / distribution | `nebula.viz.histogram` | flow | W2 | tbl (numeric), ts | bucket count/size, range, cumulative, log, overlay series | Percentile lines |
| Scatter / XY | `nebula.viz.scatter` | flow | W2 | tbl (x, y, size, colour) | axes, size field, colour field, trend line | |
| Bar gauge (Grafana) | `nebula.viz.bar-gauge` | flow | W2 | tbl, 1n | orientation, display mode (gradient, retro LCD, basic), min/max, thresholds | |
| Service map (OSD trace analytics) | `nebula.viz.service-map` | trace | W2+ | tbl (edges: from, to, calls, errors, latency) | node size/colour by metric, layout, click to filter | Stays with Trace if shared graph code is preferred |
| Flame graph (profiling) | `nebula.viz.flame-graph` | trace | W2+ | tbl (stack, value) | colour by package, search, diff | Optional |
| Node graph (Grafana) | `nebula.viz.node-graph` | trace | W2+ | multi (nodes, edges) | layout, colours, arc fields | Optional |
| Anomaly overlay (OSD anomaly detection) | an option of timeseries (`overlays[]`) | basic | W2 | ts + ts | upper/lower band frames, anomaly markers | Needs a second frame as band; no new type |
| Alert list, news, text, logs panel (Grafana) | markdown / saved-search | text, logs | W2 | | | Covered by the above; no separate type |

Parity statement: every OSD Visualize type (Area, Line, Vertical/Horizontal Bar, Pie, Data Table, Metric, Gauge, Goal, Heat Map, Tag Cloud, Markdown, Controls, Region Map, Coordinate Map, TSVB, Vega, Timeline, VisBuilder), plus Maps, saved search panels, Gantt and the observability trace/log visualizations, has a row above. Types not planned: OSD "Search-source" 3D charts and the legacy Input Controls v1 (the controls row covers v2 behaviour), see `docs/REFERENCES.md` section on what not to copy.

## Wave 1 definition (X28.4)

basic: timeseries (line, area), bar (vertical, horizontal, grouped, stacked, percent), pie/donut, stat, gauge, goal, table, heatmap; text: markdown, tagcloud; controls: controls. That is 13 OSD types in three packs, enough for the shipped dashboards (X28.7: RED, logs overview, host/process).

## Data and options conventions

- Option names are lowerCamelCase; every option has a default so `{}` is valid. Colours are tokens (`series-3`, `status-error`) or `#rrggbb` only when a person picked a custom colour in the editor; types resolve tokens against the theme.
- Common option groups every type reuses through the kit editor widgets: `unit`, `decimals`, `thresholds`, `legend`, `tooltip`, `axes`, `mappings` (value to text/colour), `links` (click-through), `overrides` (per series or field).
- Frames shape contract: `docs/INTERFACES.md` (table, timeseries, trace). Each type's `accepts` says what it needs; the type chooser greys out types that cannot draw the current frames and explains why.
- Import mapping (X28.8): OSD saved visualization `visState.type` values (`line`, `area`, `histogram`, `horizontal_bar`, `pie`, `table`, `metric`, `gauge`, `goal`, `heatmap`, `tagcloud`, `markdown`, `input_control_vis`, `region_map`, `tile_map`, `metrics` (TSVB), `vega`, `timelion`) and Grafana panel `type` values (`timeseries`, `barchart`, `piechart`, `stat`, `gauge`, `table`, `heatmap`, `state-timeline`, `status-history`, `bargauge`, `histogram`, `text`, `geomap`, `nodeGraph`, `flamegraph`, `logs`) map through the `aliases` of the registered types; an unknown or uninstalled type imports as a placeholder panel (fallback panel, ADR 0002 section 7).

## Core contract and server (X28.2a)

The interface and server are specified in `docs/adr/0002-visualizations-as-extensions.md` and summarised in `docs/INTERFACES.md` section 2e. Code: `packages/sdk/src/{viz,viz-registry,viz-schema}.ts`, `core/server/viz`, `cmd/nebula/wire_xviz.go`, OpenAPI area `paths:X28`. Tests: `packages/sdk/test/viz.test.mjs`, `core/server/viz/viz_test.go`, `core/server/manifest/manifest_test.go`, `cmd/nebula/viz_e2e_test.go` (real binary, two tenants, enable/disable of a type and a pack, restart, audit).
## Host (X28.2b)

`VizHost` is the only component a page calls to draw a result (`@nebula/ui/viz`, `packages/ui/src/viz/`). It is core and holds no visualization type.

- **Props.** `viz` (ctx.viz), saved `type`, `version`, `options`, `frames`, `timeRange`, `variables`, `mode`, `size`, `title`, `switcher`, `admin`, event callbacks (`onBrush`, `onFilter`, `onValueRange`, `onSelect`, `onHover`, `onOptions`, `onAction`), `onSwitchType`, `onInstall`, `onEnable`, `onResetOptions`, `onExport`, `validate`. The page decides what an event means; the type never does.
- **Resolution.** Explicit type, else the highest `score()` among enabled types that accept the frames, else the table fallback. `ok` and `upgrade` draw (`migrate` runs in memory before validation); `missing`, `disabled`, `blocked`, `incompatible` show the fallback; the type state wins over "no data".
- **Mount.** The host creates a shadow root, mounts once the box has a size, owns one `ResizeObserver`, calls `resize` and `update({size})` only for non-zero sizes (a hidden tab keeps the instance and does nothing), re-reads the theme (`VizTheme` from the kit CSS variables) on `data-theme`, `data-density` and OS scheme changes and calls `update({theme})`. A type that throws in `mount` or `update`, reports `error`, takes longer than 5 s to return from `mount` (`mountTimeoutMs`) or whose bundle does not load in 10 s (`loadTimeoutMs`) becomes the error fallback with Retry; the skeleton shows after 150 ms of loading.
- **Fallback (`viz-fallback`, `data-state`).** `missing` (admin: Install; others: ask an admin), `disabled` (admin: Turn on), `blocked`, `incompatible`, `error` (Retry; invalid saved options: Reset options, the stored object is untouched), and `none` (no packs installed, recommends `nebula.viz-basic`). Every state keeps the data as a table and offers "Show as" for enabled types that accept the frames.
- **Events.** `mapEvent` (`events.ts`) allows an event only when the manifest declares it (`interactions`, or the `brush` and `click` capabilities); undeclared events are dropped and reported once per type and kind to `onUndeclared` (audit); malformed events (NaN range, no primitive field to filter on) are dropped.
- **Toolbar.** Type switcher, "Show data table" (`aria-pressed`, same frames, first 500 rows), Download. CSV and JSON are produced by the host (CSV: RFC 4180, formula starters `= + - @ tab CR` quoted with a leading apostrophe, times as ISO); PNG and SVG come from the type only when its `capabilities` list `export-png` or `export-svg` (an SVG answer for PNG is rasterized on the page surface colour). The file goes to `onExport` or to a download link the click created; nothing leaves the browser.
- **Loader (`shell/viz/loader.ts`).** Fetches `GET /v1/visualizations` (404 means no packs), keeps the state the host reads, activates the extension that owns a type the first time a panel needs it (a pack whose only contribution is visualizations is not activated at boot), gives each extension a `ctx.viz` whose `register` accepts only the ids its manifest declares, and refreshes on `core.extensions.changed` and when the page becomes visible again (30 s minimum). It is created only when an enabled extension declares a visualization, so a deployment without packs makes no request.
- **Sandboxed packs (X32.2).** A pack that is not first-party has `runtime: "frame"` in the list; `loader.ts` never activates its extension in the shell realm and never returns an in-realm implementation for such a type, even if an extension registered one. Its `impl` is a proxy that creates the sandbox frame (`shell/viz/sandbox/host.ts`, a lazy chunk, offered only after it loaded) and drives it over the bridge: data in, `emit` events out (still through `mapEvent`), `export` as a validated Blob, `highlight`, `resize`. `VizHost` itself is unchanged: a frame that misbehaves or fails shows the normal error fallback ("Misbehaved: <pack> was stopped"). Frames are capped at 12 per page. Pack authors: one self contained ES module with `export default { activate(ctx) { ctx.viz.register(id, type) } }` (no bare imports), no `document` outside the given root, no network, `ctx.storage` only with the `kv` grant. Details and limits: `docs/ISOLATION.md`.
- **Pending other lanes.** The server endpoint, `VizRegistry` and `viz-schema` (option defaults and validation) are lane 1: until they merge, the loader keeps its own small registry with the same `VizApi` shape and `ctx.viz` is assigned in `shell/app.ts` after `createHostContext` (TODO there), and the host fills only top-level option defaults unless the page passes `validate`.
## Status of wave 1 packs (X28.3, X28.4)

Built in `extensions/viz-basic`, `viz-text`, `viz-controls` against the contract in `packages/sdk/src/viz.ts` and tested with fakes (`npm run test:viz`); they register through `ctx.viz.register` and do nothing on a host without it. Each type folder holds `options.schema.json`, `editor.schema.json`, `preview.png` (a small png or webp: `/ext/` refuses svg), `type.json` and fixtures in `fixtures/<type>/`; `nebula.json` is generated from them (`node gen-manifest.mjs`, `--check` in the tests).

| Type | State | Not yet |
|---|---|---|
| timeseries | line, area, stacked, percent, step, thresholds, legend, brush and click events | smooth interpolation, multi axis, series overrides, annotations |
| bar | vertical, horizontal, grouped, stacked, percent, split field, limit | "other" bucket, thresholds |
| pie | pie, donut, limit with Other, legend with values | |
| stat | reducers, several tiles, sparkline, thresholds, colour value or background | text size, value mappings |
| gauge, goal | value, min and max, thresholds, arc or half, horizontal or vertical goal | goal ranges |
| table | sort, pages, totals, hidden columns, row click | column widths, cell types (bar, link, sparkline), split tables |
| heatmap | time or category x, log scale, range, keyboard | colour schemes |
| markdown | safe renderer, `${variable}` | nested lists, tables |
| tagcloud | weight scale, click to filter, keyboard | rotation, spiral layout |
| controls | option list, multi select, range, text; emits `options` | dynamic options query, parent controls |

Data table toggle, PNG, CSV and the loading, empty-by-host and error states belong to `VizHost` (lane 2); the types draw only the ready state and show their own short message for an empty frame.
