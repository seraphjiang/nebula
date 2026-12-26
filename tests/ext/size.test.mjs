// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

// Raised with the M2.8 design system (was explore 20000, dashboards 24000, search 14000 JS): @nebula/ui components grew and each
// extension bundles its own copy. Measured 23.5 / 26.5 / 17.7 KB JS and 1.7 / 1.9 / 1.7 KB CSS gzip at the time of raising.
const BUDGET = { // gzip bytes: JS (includes its own copy of preact and the UI kit parts it uses) and CSS
  "extensions/explore": { js: 24_500, css: 2_200 },
  "extensions/dashboards": { js: 27_500, css: 2_400 },
  "extensions/search": { js: 19_000, css: 2_200 }, // M2f: three more icons in the kit (panel-left, maximize, minimize) took search from 18.4 to 18.6 KB
  // M8.6 Explorer: query bar, field sidebar, histogram, doc table, saved queries, own copy of preact and the kit parts. Measured 30.5 KB JS, 2.5 KB CSS gzip.
  "extensions/explorer": { js: 32_000, css: 3_000 },
  // M8.8 Trace: search form, results, waterfall (SVG tree), span detail, logs, RED and dependency tables, agent tool and renderer. Measured 33.7 KB JS, 2.2 KB CSS gzip (own copy of preact and the kit parts).
  "extensions/trace": { js: 34_500, css: 2_600 },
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
