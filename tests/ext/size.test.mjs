// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

// X23 (shared kit): preact and @nebula/ui are served once by the shell (dist/shell/kit-*.js, content hashed, immutable) and reached through the
// import map, so an extension bundle holds only its own code plus the kit's embedded stylesheet-free glue. Before X23 every extension carried its own
// copy of preact and the kit parts it used (about 25 KB gzip each, and every kit change raised nine budgets); the old budgets were
// explore 26.6, dashboards 38.4, search 26.8, explorer 41.6, metrics 45.2, trace 42.2, datasources 32.9, devtools 27.5, sample-data 30.4 KB JS gzip.
// Budgets are gzip bytes of index.js (level 6, as buildExt reports) and index.css, about 3% above the measured size so a kit change no longer touches them.
// A kit change is budgeted once, in tests/views/size.test.mjs (the shell's kit-*.js files). `--bundle-kit` builds are not budgeted here.
const BUDGET = {
  // measured after X23: explore 8.4 KB JS / 1.7 KB CSS, dashboards 13.2 / 2.4, search 4.8 / 2.2, explorer 16.1 / 3.2, metrics 13.6 / 2.6,
  // trace 18.2 / 3.2, datasources 9.0 / 2.3, devtools 10.9 / 2.0, sample-data 7.5 / 2.4 (JS gzip / CSS gzip)
  "extensions/explore": { js: 8_700, css: 2_200 },
  "extensions/dashboards": { js: 13_600, css: 2_450 },
  "extensions/search": { js: 5_000, css: 2_400 },
  "extensions/explorer": { js: 16_600, css: 3_500 },
  "extensions/metrics": { js: 14_000, css: 2_900 },
  "extensions/trace": { js: 18_700, css: 3_500 },
  "extensions/datasources": { js: 9_300, css: 2_450 },
  "extensions/devtools": { js: 11_300, css: 2_500 },
  "extensions/sample-data": { js: 7_800, css: 2_450 },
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
