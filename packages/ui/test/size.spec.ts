import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { fileURLToPath } from "node:url";

// Budgets in gzip bytes. Raise deliberately, never casually. The JS bundle already embeds the CSS
// (needed for adoptStyles), and preact is an external peer so it is not counted.
// M2.8 design system: tokens for two themes, ~35 components, 40 inline icons. Measured 16.6 KB / 7.4 KB gzip at the time of raising.
// M2f SplitPane (separator behaviour, layout store, nav rail and split styles): 19.2 KB / 8.3 KB gzip at the time of raising.
const BUDGET = { "dist/index.js": 19.5 * 1024, "dist/ui.css": 8.5 * 1024 };

for (const [file, max] of Object.entries(BUDGET)) {
  test(`size budget: ${file} <= ${max} B gzip`, () => {
    const buf = readFileSync(fileURLToPath(new URL(`../${file}`, import.meta.url)));
    const gz = gzipSync(buf, { level: 9 }).length;
    console.log(`  ${file}: ${gz} B gzip (budget ${max})`);
    assert.ok(gz <= max, `${file} is ${gz} B gzip, over budget ${max}`);
  });
}

test("bundle keeps preact external (not inlined)", () => {
  const js = readFileSync(fileURLToPath(new URL("../dist/index.js", import.meta.url)), "utf8");
  assert.match(js, /from"preact/);
  assert.ok(!js.includes("__PREACT"), "preact runtime must not be bundled");
});
