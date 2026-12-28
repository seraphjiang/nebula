// X39: the observability density tokens are one set in three places (compact default, comfortable, phone and touch): same names everywhere,
// no value in a page stylesheet that should be a token, the phone keeps the roomy values, and the manifest field that asks for tight margins is in both schemas.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const css = readFileSync("packages/ui/src/styles.css", "utf8");
const block = (start, endMark) => { const a = css.indexOf(start); assert.ok(a >= 0, start); return css.slice(a, css.indexOf(endMark, a)); };
const names = (b) => new Set([...b.matchAll(/(--nb-obs-[a-z-]+):/g)].map((m) => m[1]));
const base = block(":root {\n  --nb-obs-page-y", "\n}\n");
const comfy = block(':root[data-density="comfortable"], .nb-root[data-density="comfortable"] {', "\n}\n");
const touch = block("@media (max-width: 640px), (pointer: coarse) {\n  :root { --nb-obs-page-y", "\n}\n/* @tokens-end");
const val = (b, n) => (b.match(new RegExp(n + ": ([^;]+);")) || [])[1];

test("compact, comfortable and touch define the same token names", () => {
  const b = names(base);
  assert.ok(b.size >= 20, "the set exists");
  for (const [label, o] of [["comfortable", comfy], ["touch", touch]]) {
    const n = names(o);
    assert.deepEqual([...b].filter((x) => !n.has(x)), [], `${label} lacks tokens of the compact set`);
    assert.deepEqual([...n].filter((x) => !b.has(x)), [], `${label} has tokens the compact set does not`);
  }
});

test("compact is tighter than comfortable on every spacing token; touch keeps the 40 px friendly values", () => {
  const num = (s) => Number.parseFloat(String(s).split(" ")[0]);
  for (const n of ["--nb-obs-page-y", "--nb-obs-page-x", "--nb-obs-gap", "--nb-obs-log-row", "--nb-obs-tile-h", "--nb-obs-grid-row", "--nb-obs-row-pad", "--nb-obs-hist-h"]) assert.ok(num(val(base, n)) < num(val(comfy, n)), n);
  assert.ok(num(val(touch, "--nb-obs-log-row")) >= 30 && num(val(touch, "--nb-obs-row-pad")) >= 8, "touch keeps the roomy row");
  assert.equal(val(touch, "--nb-obs-page-x"), "16px");
});

test("tokens sit on :root only, so the document's density setting reaches every shadow root", () => {
  assert.doesNotMatch(base.split("{")[0], /:host|\.nb-root/);
});

test("a page stylesheet takes row height, gaps and margins from the tokens", () => {
  const ex = readFileSync("extensions/explorer/web/src/style.css", "utf8");
  assert.match(ex, /min-height: var\(--nb-obs-log-row\)/);
  assert.match(ex, /gap: var\(--nb-obs-gap\)/);
  for (const f of ["extensions/metrics/web/src/style.css", "extensions/trace/web/src/style.css", "extensions/dashboards/web/src/style.css"]) assert.match(readFileSync(f, "utf8"), /var\(--nb-obs-/, f);
});

test("pageDensity is in both manifest schemas and set on the four observability pages", () => {
  for (const f of ["schema/extension.manifest.schema.json", "packages/testkit/schema/extension.manifest.schema.json"]) assert.match(readFileSync(f, "utf8"), /"pageDensity": \{ "type": "string", "enum": \["dense"\]/);
  for (const e of ["explorer", "metrics", "trace", "dashboards"]) assert.equal(JSON.parse(readFileSync(`extensions/${e}/nebula.json`, "utf8")).contributes.nav[0].pageDensity, "dense", e);
});

test("X25.69: Compact is tighter than Default on a mouse, same token names, and a phone keeps the roomy values", () => {
  const a = css.indexOf(':root[data-density="compact"] { --nb-obs-page-y');
  assert.ok(a > 0, "a compact set exists");
  const compact = css.slice(a, css.indexOf("}", a));
  const num = (s) => Number.parseFloat(String(s).split(" ")[0]);
  assert.deepEqual([...names(compact)].filter((x) => !names(base).has(x)), [], "compact only sets tokens of the base set (the rest is inherited)");
  for (const n of ["--nb-obs-page-y", "--nb-obs-gap", "--nb-obs-log-row", "--nb-obs-tile-h", "--nb-obs-grid-row", "--nb-obs-row-pad", "--nb-obs-hist-h"]) assert.ok(num(val(compact, n)) < num(val(base, n)), `${n} is tighter in compact`);
  assert.match(css.slice(css.lastIndexOf("@media", a), a), /min-width: 641px\) and \(pointer: fine\)/, "mouse only");
});

test("X25.65: desktop hit areas are padded to 24 px in the pages that had 14 to 22 px controls", () => {
  for (const [f, sel] of [["extensions/explorer/web/src/style.css", ".ex-link"], ["extensions/trace/web/src/style.css", ".tr-link"], ["extensions/metrics/web/src/style.css", ".mx-link"], ["packages/ui/src/data/data.css", ".nbd-seg-btn"]]) {
    const t = readFileSync(f, "utf8");
    const re = new RegExp("\\(min-width: 641px\\) and \\(pointer: fine\\) \\{[^}]*" + sel.replace(".", "\\.") + "[^}]*min-height: 24px");
    assert.match(t, re, `${f}: ${sel} gets 24 px for a mouse`);
  }
});
