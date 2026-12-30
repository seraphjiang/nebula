# Writing a visualization pack

How to build, test and ship visualization types as an extension, in this repository or in a repository of your own. The design is in `docs/adr/0002-visualizations-as-extensions.md` (interface: `packages/sdk/src/viz.ts`), the list of types in `docs/VISUALIZATIONS.md`. The rule: the visualization interface is core, every type is an extension, so a pack is relocatable (it depends only on `@nebula/sdk` and the kit), installable and can be turned off per tenant.

## 1. Scaffold

```
nebula ext new my-viz --kind viz --id acme.viz-flow --types sankey,state-timeline
cd my-viz && npm install && npm run build && npm test
```

- `--id` is the pack (extension) id, dotted lower case. Type ids are `<first part of the id>.viz.<type>`, here `acme.viz.sankey`. Type ids are stable forever: saved dashboards store them.
- `--types` are lower case words joined by hyphens (default `bars`). `--name` sets the pack title.
- The command never overwrites: the directory must be missing or empty. A refused run writes nothing.
- Each type starts as a small working implementation (horizontal bars from the first string and number columns) that already passes the kit; replace the drawing, keep the rules below.

What you get:

```
nebula.json                      manifest: id, engines { nebula, sdk, viz }, permissions [], contributes.visualizations[]
src/index.ts                     registers every type: ctx.viz.register(id, impl)
src/<type>/index.ts              the VizType: mount(root, props) -> { update, resize, export, focus, destroy }
src/<type>/options.schema.json   JSON Schema of the saved options, defaults via "default"
src/<type>/editor.schema.json    UI schema for the panel editor
src/<type>/preview.png           thumbnail (png or webp, about 240x160; the host never serves svg from web/) for the type chooser
fixtures/<type id>/*.frame.json  sample frames (a Frame or an array of Frames per file)
scripts/build.mjs                merges the schemas into nebula.json, bundles web/index.js, enforces the size budget
test/conform.test.mjs            conformViz for every type in nebula.json (no edit needed for new types)
.github/workflows/ci.yml         typecheck, build (size budget), test, pack; signing notes
```

Add a type later: copy a type folder and its fixtures directory, add the entry under `contributes.visualizations` in `nebula.json` (id, version, title, accepts, capabilities, interactions; `npm run build` fills in schemas and preview), import and register it in `src/index.ts`.

## 2. Rules a type must keep

- **No data access.** A pack gets frames from the host and asks for exactly one permission, `"viz:render"` (the server refuses a pack without it; it is not a data permission). Network is blocked by CSP; a type that needs outside resources (map tiles) needs a reviewed `net:fetch:<host>` entry and an admin approval, which the basic template does not have.
- **Theme.** Colours come from `props.theme` (series colours for canvas) or CSS variables (`--nb-*`). No literal colours; light, dark and compact must work. Update on `update({theme})`.
- **Accessibility.** The visual has a role and an accessible name; parts that can be chosen are focusable with a visible focus style; keyboard model: Tab into the chart, arrows move, Home/End jump, Enter selects, Escape clears. Text is at least 12 px. Respect `theme.reducedMotion`. On phones, touch targets are 40 px (checked in the browser pass, not in the kit, which has no layout).
- **States.** Empty data shows a sentence (not a blank), bad values (null, NaN, Infinity, hostile strings) never throw and never become markup. Report through `props.report`.
- **Events and capabilities.** Emit only events your `interactions` allow (brush on time = `timeRange` or `filter`, brush on a value, click and select = `filter`, `select` or `action`, hover = `hover`, `options` = `options`). `export(kind)` succeeds exactly for the kinds in `capabilities` (`export-png`, `export-svg`, `export-csv`) and CSV cells starting with `= + - @` are escaped.
- **Cleanup.** `destroy()` is idempotent and leaves no timer, animation frame, or window/document listener. Heavy work belongs in a host worker, not in `mount`.
- **Size.** Each type is measured alone (gzip, level 6) against `nebula.budgetGz` in `package.json` (default 25 KB, the ADR budget for basic types; map and Vega packs are larger and lazy). Raise it only with the measured number and the reason in a comment next to it.

## 3. The kit: `@nebula/testkit/viz`

```js
import { conformViz, assertConformViz, loadVizFixtures, formatResults } from "@nebula/testkit/viz";
const r = await conformViz(id, { declaration, impl, fixtures: loadVizFixtures("fixtures", id), bundle: { file }, budgetGz });
// r = { typeId, ok, failed: [check names], results: [{ check, ok, skipped?, errors[], warnings[] }] }
```

`assertConformViz` throws with a readable report (use it in `node:test`). It mounts the type in a closed shadow root in happy-dom (peer dependency, installed by the scaffold), with the network, timers and listeners instrumented. Options: `skip: [checkNames]`, `perfBudgetMs` (default 1500), `window`.

| Check | What fails it |
|---|---|
| declaration | id mismatch or format, version not semver, no title, `engines.viz`, `optionsSchema` or `accepts` missing, schemas over 64 KB, no fixture satisfying a declared `accepts` entry |
| defaults-mount | defaults of the options schema do not validate, mount with defaults renders nothing or returns an incomplete instance |
| accepts-render | for each `accepts` entry its fixture does not render or reports `error` |
| resize | `resize` or `update({size})` throws for 0x0, 1x1, 4000x3000, or the root ends up empty |
| empty-and-bad-data | no frames, empty frame, or null/NaN/Infinity/hostile cells throw, or a hostile string becomes an element |
| theme-change | `update({theme})` or `update({options, input})` throws, or the root empties |
| no-literal-colours | hex, `rgb()`, `hsl()` and the like or named colours in the rendered markup (the colours the harness passes in `theme.series` are allowed) |
| a11y-structure | svg or canvas without role and name, img without alt, unnamed buttons, click handler on a non-focusable element, font under 12 px, outline removed without `:focus-visible` |
| a11y-axe | axe-core serious or critical violations (colour contrast and region rules are off: no layout in happy-dom), in light, dark and compact; skipped, with the reason, when axe cannot run in the DOM |
| keyboard | `focus()` focuses nothing in an interactive type, or key events throw |
| export-matches-capabilities | declared export fails or is empty, or an undeclared export succeeds |
| events-match-interactions | an event not allowed by `interactions`, or an unknown event type, while the harness clicks and presses every element |
| destroy-clean | timers, animation frames or window/document listeners left after `destroy()` |
| no-network | `fetch`, XHR, WebSocket, EventSource calls, external `src`/`href`, external CSS |
| perf-200k | mount plus update with 200000 rows over `perfBudgetMs`, or an absurd DOM; the measured time is a warning on every run |
| bundle-size | gzip over the budget (skipped when no `bundle` is passed) |

Limits, stated plainly: happy-dom has no layout, so target sizes, real contrast and canvas pixels are not measured, and the keyboard check only proves focus and that keys do not throw. The Playwright pass of `nebula ext test` and the host specs (lane 2) cover those. "Re-renders on theme change" is checked as no throw and not empty, not as a visual diff. Fixtures use the Frame shape of `@nebula/sdk`; the shape is read from `meta.shape`, or `timeseries` when the first field is a time.

## 4. Build, pack, ship

`npm run build` writes `web/index.js` (SDK, Preact and kit stay external: the shell serves one copy through the import map) and prints one line per type with its gzip size; it exits 1 when a type is over budget. `nebula ext pack . --out dist/pack.nebulaext [--key secret.key]` produces the deterministic package, `nebula ext verify` checks it. Distribution is like any extension (`docs/EXTENSION-SOURCES.md`). First party packs live under `extensions/viz-*` of this repository until moved out, with no code change.

Compatibility: `VIZ_API_VERSION` is semver; declare `engines.viz` as the major you built for. Saved dashboards keep working when the pack is missing or disabled: the host shows a fallback panel naming the pack to install.

## 5. Status

Done: `conformViz`, fixtures loader, `nebula ext new --kind viz`, the template, this guide. `nebula ext build` and `nebula ext validate` now exist for any extension, but a pack still enforces its size budget in the template's `scripts/build.mjs` and CI. Not done: the keyboard and theme checks against a real browser; the Playwright visual snapshots a pack may add. Wave 2 packs are separate work (backlog X28.5).
