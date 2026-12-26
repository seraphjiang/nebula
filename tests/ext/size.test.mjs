// Bundle size budgets (gzip) for the sample extensions. Numbers are printed so CI logs and reports show them.
import { test } from "node:test";
import assert from "node:assert/strict";
import { buildExt } from "../../scripts/build.mjs";

const BUDGET = { // gzip bytes: JS (includes its own copy of preact and the UI kit parts it uses) and CSS
  "extensions/explore": { js: 20_000, css: 2_200 },
  "extensions/dashboards": { js: 24_000, css: 2_400 },
  "extensions/search": { js: 14_000, css: 2_200 },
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
