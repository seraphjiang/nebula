import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { checkRegression, closure, dynamicImports, flattenReport, measureBuffer, parseHistory, sparkline, staticImports, trendMarkdown } from "./size-lib.mjs";

test("measureBuffer reports raw, gzip and brotli; compressible input shrinks, brotli beats gzip on text", () => {
  const m = measureBuffer(Buffer.from("function f(){return 1}\n".repeat(200)));
  assert.ok(m.gzip < m.raw / 5 && m.brotli <= m.gzip);
});

test("closure follows static imports only and ignores dynamic ones", () => {
  const d = mkdtempSync(join(tmpdir(), "size-lib-"));
  try {
    writeFileSync(join(d, "app.js"), `import{a as b}from"./c1.js";import"./c2.js";export{x}from"./c3.js";const l=()=>import("./lazy.js");`);
    writeFileSync(join(d, "c1.js"), `import"./c4.js";export const a=1;`);
    for (const f of ["c2.js", "c3.js", "c4.js", "lazy.js"]) writeFileSync(join(d, f), "export {}");
    assert.deepEqual(closure(d, "app.js"), ["app.js", "c1.js", "c2.js", "c3.js", "c4.js"]);
    assert.deepEqual(dynamicImports(`x;import("./lazy.js")`), ["lazy.js"]);
    assert.deepEqual(staticImports(`import"./a.js";import{q}from"./b.js"`), ["a.js", "b.js"]);
  } finally { rmSync(d, { recursive: true, force: true }); }
});

const T = (raw, gzip, brotli) => ({ raw, gzip, brotli });
test("flattenReport keeps only numbers and names metrics per group", () => {
  const f = flattenReport({ home: { files: [1, 2], total: T(10, 5, 4) }, extensions: { explore: { total: T(100, 50, 40) } }, go: { bytes: 99, gzip: 33 },
    browser: { readyMs: 120.5, requestsToReady: 26, transferToReady: 1000, longTasks: 0, longTaskMs: 0, requested: ["/"] } });
  assert.equal(f["home.gzip"], 5); assert.equal(f["ext.explore.brotli"], 40); assert.equal(f["go.bytes"], 99); assert.equal(f["browser.readyMs"], 120.5);
  assert.equal(f["browser.requested"], undefined);
  assert.equal(flattenReport({ browser: { skipped: "no chromium" } })["browser.readyMs"], undefined);
});

test("regression check: more than 10% growth fails, within passes, env var allows, no history passes", () => {
  const hist = [{ sha: "aaa", metrics: { "home.gzip": 1000 } }, { sha: "bbb", metrics: { "home.gzip": 2000 } }];
  assert.equal(checkRegression({ "home.gzip": 2200 }, hist).ok, true, "exactly 10% is fine");
  const bad = checkRegression({ "home.gzip": 2201 }, hist);
  assert.equal(bad.ok, false); assert.match(bad.note, /NEBULA_SIZE_ALLOW_GROWTH/); assert.equal(bad.sha, "bbb", "compares with the LAST entry");
  const ok = checkRegression({ "home.gzip": 3000 }, hist, { allow: true });
  assert.ok(ok.ok && ok.allowed);
  assert.equal(checkRegression({ "home.gzip": 100 }, hist).ok, true, "shrinking is fine");
  assert.equal(checkRegression({ "home.gzip": 9e9 }, []).ok, true);
});

test("sparkline scales to the range and is flat for constant series", () => {
  assert.equal(sparkline([1, 2, 3, 4, 5, 6, 7, 8]), "▁▂▃▄▅▆▇█");
  assert.equal(sparkline([5, 5, 5]), "▁▁▁");
  assert.equal(sparkline([]), "");
});

test("trend markdown shows latest, delta vs previous and vs 10 runs ago", () => {
  const h = Array.from({ length: 12 }, (_, i) => ({ sha: "s" + i, subject: "c" + i, ts: "2026-01-01T00:00:00Z", metrics: { "home.gzip": 1000 + i * 100, "home.raw": 5000, "ext.x.gzip": 700 } }));
  const md = trendMarkdown(h);
  assert.match(md, /\| `home\.gzip` \| 2100 B \| \+100 B \| \+1000 B \|/);
  assert.match(md, /\| `ext\.x\.gzip` \| 700 B \| 0 \| 0 \|/);
  assert.match(trendMarkdown([]), /No runs recorded/);
});

test("parseHistory skips blank and malformed lines", () => {
  assert.equal(parseHistory(`{"sha":"a","metrics":{}}\n\nnot json\n{"nometrics":1}\n{"sha":"b","metrics":{"x":1}}\n`).length, 2);
});
