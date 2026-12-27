# Charts (`@nebula/ui/charts`, M8.9) and the visualization packs (X28.3)

**Status (X28.3, branch in progress).** The drawing code now also lives in visualization packs, which are the way forward: `extensions/viz-basic` (timeseries, bar, pie, stat, gauge, goal, table, heatmap), `extensions/viz-text` (markdown, tagcloud), `extensions/viz-controls` (controls); see `docs/VISUALIZATIONS.md` and ADR 0002. The kit keeps only primitives, exported as `packages/ui/src/viz-kit.ts` (`frame.ts`, `math.ts`, `styles.ts` and `charts.css` plus `mountPreact` and `adoptCss` for a type that draws with Preact into its shadow root). Until the shell's import map lists the `@nebula/ui/viz-kit` entry (lane 2, `scripts/build.mjs`), the same names are re-exported by `@nebula/ui/charts` and every pack reaches the kit through one file, `web/src/kit.ts`. The components below (`TimeSeries`, `BarChart`, `StatPanel`, `FrameTable`, `Heatmap`, `FrameViz`) keep working unchanged for Explorer, Metrics, Trace and Dashboards; they become a thin shim over `VizHost` when the pages switch (G3) and are deleted one minor later. Pack types are tested by `npm run test:viz`.

Small SVG and HTML components driven by result frames (`docs/INTERFACES.md`, frames with `meta.shape` of `table`, `timeseries` or `trace`). No chart library. They are a **separate entry** of `@nebula/ui` (`packages/ui/src/charts.ts`, built to `dist/charts.js`), so the kit's main bundle and the shell's critical path do not carry them. An extension imports `@nebula/ui/charts` (the extension build resolves it from source and tree-shakes); code that draws charts only sometimes can `await import("@nebula/ui/charts")`.

| Component | Input | Notes |
|---|---|---|
| `TimeSeries` | `series[]` (`{name, points:{t,v}[], unit?}`), `kind` line, area or bars, `unit`, `range`, `onZoom` | Several series, legend (press to hide, Shift to show only one), tooltip and crosshair, drag to zoom (emits `{from, to}` epoch ms, the caller changes the range), keyboard (arrows, Home, End, Enter twice selects a range, Escape), gaps in the data break the line, large series are downsampled keeping spikes, responsive (ResizeObserver), data table fallback |
| `BarChart` | `items[]` (`{label, value}`) | A real table underneath: label, bar, value |
| `StatPanel` | `value`, `label`, `unit`, `thresholds`, `spark` | One number, tone from thresholds, optional sparkline |
| `FrameTable` | a frame | Sortable, windowed for long results, units |
| `Heatmap` | `{xs, ys, z}` | Time across, category down; each cell has its value in a title and in the data table; arrow keys |
| `FrameViz` | `frames`, `viz?`, `switcher?` | Picks by shape and columns with `pickViz` (one number: stat; time series: time series; one string and one number column: bars; anything else: table; trace frames: table until the waterfall of M8.8), several time series frames share one chart. `switcher` shows the compatible alternatives |

Helpers: `frameSeries`, `frameItems`, `frameStat`, `frameHeat`, `pickViz`, `compatibleViz`, `formatValue(v, unit)` (units `percent`, `percentunit`, `s`, `ms`, `us`, `ns`, `bytes`, `bits`, `Bps`, `bps`, `reqps`, `ops`, `short`; anything else is appended as written). The frame types are structural (`FrameLike`): an SDK `Frame` fits, and the module imports nothing from the SDK.

## Design rules
- Colours are kit tokens only. Series use `--nb-series-1..8` (defined by the kit and by every theme, light, dark and OS dark; `packages/ui/scripts/contrast.mjs` checks 3:1 against the page and card surfaces). Text uses text tokens. Tests fail on a literal colour in the markup.
- The chart styles live in `packages/ui/src/charts/charts.css` and are adopted into the shadow root the chart is in, on first use (`adoptChartStyles`).
- Accessible by construction: the plot is a focusable group with an `aria-label` summarising series, range, min, max and last value; keyboard moves the crosshair and a live region reads the values (the tooltip itself is `aria-hidden` so pointer moves do not chatter); every chart offers the numbers as a table (`Show data table`, or the bars and heatmap tables themselves).
- Size budget: `dist/charts.js` 12 KB gzip (`packages/ui/test/size.spec.ts`; it includes its stylesheet and a second copy of `DataTable`).

## Tests
`packages/ui/test/charts.spec.tsx`: units, gaps, downsampling, frame conversions and viz choice, legend toggling, crosshair and tooltip, drag and keyboard zoom (and no zoom without `onZoom`), the data table, bars, area, many series, no literal colours, stat thresholds, table sorting, heatmap keys, `FrameViz` switching. Axe runs over the charts in the Metrics extension's Playwright suite (`docs/METRICS.md`).
