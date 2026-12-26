// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

// Raised with the M2.8 design system (was explore 20000, dashboards 24000, search 14000 JS): @nebula/ui components grew and each
// extension bundles its own copy. Measured 23.5 / 26.5 / 17.7 KB JS and 1.7 / 1.9 / 1.7 KB CSS gzip at the time of raising.
const BUDGET = { // gzip bytes: JS (includes its own copy of preact and the UI kit parts it uses) and CSS
  // M8.9: the kit gained 8 --nb-series-N tokens per mode (inlined in every extension): explore 24540 -> budget 24700, dashboards 27590 -> 27700.
  "extensions/explore": { js: 24_700, css: 2_200 },
  "extensions/dashboards": { js: 27_700, css: 2_400 },
  "extensions/search": { js: 19_000, css: 2_200 }, // M2f: three more icons in the kit (panel-left, maximize, minimize) took search from 18.4 to 18.6 KB
  // M8.6 Explorer: query bar, field sidebar, histogram, doc table, saved queries, own copy of preact and the kit parts. Measured 30.5 KB JS, 2.5 KB CSS gzip.
  "extensions/explorer": { js: 32_000, css: 3_000 },
  // M8.7 Metrics: PromQL editor, several queries, range and instant, saved and shared queries, agent tool and chart block, plus the kit and the charts entry
  // (@nebula/ui/charts, about 11 KB of it) and its own copy of preact. Measured 35.1 KB JS, 1.9 KB CSS gzip.
  "extensions/metrics": { js: 36_500, css: 2_500 },
  // M8.8 Trace: search form, results, waterfall (SVG tree), span detail, logs, RED and dependency tables, agent tool and renderer. Measured 33.7 KB JS, 2.2 KB CSS gzip (own copy of preact and the kit parts).
  "extensions/trace": { js: 34_500, css: 2_600 },
  // X19.1 Datasources (required core extension): schema-generated form, dialogs, table, five commands, own copy of preact and the kit parts. Measured 26.6 KB JS, 2.0 KB CSS gzip.
  "extensions/datasources": { js: 27_800, css: 2_200 },
  // M2d.5 developer tools: seven panels (tables, schema-generated run form, config, theme), plain nb- classes and no kit components. Measured 25.4 KB JS, 2.0 KB CSS gzip.
  "extensions/devtools": { js: 26_500, css: 2_500 },
  // X18 sample data: one form page (datasource, datasets, mode, options), plan table, installs with a remove dialog, seven commands; kit parts Alert, Badge, Button, Dialog, Input, Select. Measured 24.4 KB JS, 1.7 KB CSS gzip.
  "extensions/sample-data": { js: 25_500, css: 2_200 },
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
