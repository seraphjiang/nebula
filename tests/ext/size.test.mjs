// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

// Raised with the M2.8 design system (was explore 20000, dashboards 24000, search 14000 JS): @nebula/ui components grew and each
// extension bundles its own copy. Measured 23.5 / 26.5 / 17.7 KB JS and 1.7 / 1.9 / 1.7 KB CSS gzip at the time of raising.
// X21 design pass: the kit stylesheet every extension embeds grew about 0.7 KB gzip net (flatter controls, quiet danger button, designed empty state, motion tokens; the palette and
// Home styles live in the shell, not the kit). Measured explore 25.5, dashboards 28.6, search 19.8, explorer 32.3, trace 35.0, devtools 26.5 KB JS gzip; budgets raised by 0.5 to 1.3 KB. X21.7c raised again on purpose (narrow-screen toolbar, stacked cards, trace header): explorer 40.2, metrics 43.7, trace 40.8 KB.
// X23.2 punch list 2 (extensions lane): plain-language errors (humanError, Details disclosure, FriendlyError) in every extension, compact dashboard panel errors and banner,
// trace row menus and sticky-label waterfall. Budgets raised by 0.3 to 1.7 KB gzip on purpose; they shrink again after X23 (kit imports no longer duplicated per extension).
const BUDGET = { // gzip bytes: JS (includes its own copy of preact and the UI kit parts it uses) and CSS
  // M8.9: the kit gained 8 --nb-series-N tokens per mode (inlined in every extension): explore 24540 -> budget 24700, dashboards 27590 -> 27700.
  "extensions/explore": { js: 27_300, css: 2_200 },
  // X22: rebuilt on the kit (PageHeader, EmptyState, @nebula/ui/data toolbar, range picker, row menu, error state, Checkbox). Measured 36.8 KB JS, 2.3 KB CSS gzip.
  "extensions/dashboards": { js: 39_600, css: 2_750 },
  "extensions/search": { js: 28_000, css: 2_400 }, // X22: grouped result rows, example chips, error and empty states from @nebula/ui and @nebula/ui/data. Measured 25.5 KB JS, 2.2 KB CSS gzip.
  // // M2f: three more icons in the kit (panel-left, maximize, minimize) took search from 18.4 to 18.6 KB
  // M8.6 Explorer: query bar, field sidebar, histogram, doc table, saved queries, own copy of preact and the kit parts. Measured 30.5 KB JS, 2.5 KB CSS gzip.
  // X21.4: rebuilt on @nebula/ui/data (toolbar, range picker, chart panel, split layout, error state; about 9 KB gzip with its stylesheet, bundled per extension). Measured 39.2 KB JS, 3.1 KB CSS gzip.
  "extensions/explorer": { js: 42_500, css: 3_500 },
  // M8.7 Metrics: PromQL editor, several queries, range and instant, saved and shared queries, agent tool and chart block, plus the kit and the charts entry
  // (@nebula/ui/charts, about 11 KB of it) and its own copy of preact. Measured 35.1 KB JS, 1.9 KB CSS gzip.
  // X21.4: same data kit. Measured 42.7 KB JS, 2.4 KB CSS gzip.
  "extensions/metrics": { js: 45_900, css: 2_900 },
  // M8.8 Trace: search form, results, waterfall (SVG tree), span detail, logs, RED and dependency tables, agent tool and renderer. Measured 33.7 KB JS, 2.2 KB CSS gzip (own copy of preact and the kit parts).
  // X21.4: same data kit. Measured 39.8 KB JS, 2.7 KB CSS gzip.
  "extensions/trace": { js: 44_200, css: 3_500 },
  // X19.1 Datasources (required core extension): schema-generated form, dialogs, table, five commands, own copy of preact and the kit parts. Measured 26.6 KB JS, 2.0 KB CSS gzip (X21: kit CSS +0.7 KB).
  "extensions/datasources": { js: 33_600, css: 2_500 }, // X22: row menu, status dots, health record, error state, kit Checkbox, mobile cards. Measured 31.6 KB JS, 2.3 KB CSS gzip.
  //
  // M2d.5 developer tools: seven panels (tables, schema-generated run form, config, theme), plain nb- classes and no kit components. Measured 25.4 KB JS, 2.0 KB CSS gzip.
  "extensions/devtools": { js: 27_500, css: 2_500 },
  // X18 sample data: one form page (datasource, datasets, mode, options), plan table, installs with a remove dialog, seven commands; kit parts Alert, Badge, Button, Dialog, Input, Select. Measured 24.4 KB JS, 1.7 KB CSS gzip.
  "extensions/sample-data": { js: 31_200, css: 2_550 }, // X22: four step page, kit Checkbox/Radio, status dots, success state with links, own progress bar. Measured 29.1 KB JS, 2.4 KB CSS gzip.
};
for (const [dir, b] of Object.entries(BUDGET)) {
  test(`${dir} stays within its bundle budget`, async () => {
    const out = await buildExt(dir);
    const js = out.find((s) => s.file === "index.js"), css = out.find((s) => s.file === "index.css");
    console.log(`# size ${dir}: js ${js.bytes} B (${js.gzip} B gzip, budget ${b.js}), css ${css.bytes} B (${css.gzip} B gzip, budget ${b.css})`);
    assert.ok(js.gzip <= b.js, `${dir} index.js is ${js.gzip} B gzip, budget ${b.js}`);
    assert.ok(css.gzip <= b.css, `${dir} index.css is ${css.gzip} B gzip, budget ${b.css}`);
  });
}
