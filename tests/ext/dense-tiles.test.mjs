// X39: tiles of one size in the dashboard grid (evenTiles) and the pixel token parser. Pure logic.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "dense-tiles-")), "grid.mjs");
await build({ entryPoints: [join(root, "extensions/dashboards/web/src/grid.tsx")], outfile: out, bundle: true, format: "esm", logLevel: "silent", jsx: "automatic", jsxImportSource: "preact" });
const { evenTiles, px } = await import(pathToFileURL(out).href);

const P = (id, x, y, w, h, kind = "stat") => ({ id, title: id, x, y, w, h, kind });
const isStat = (q) => q.kind === "stat";

test("tiles in one row take the smallest height of the row, others and other rows are untouched", () => {
  const ps = [P("a", 0, 0, 3, 2), P("b", 3, 0, 3, 3), P("c", 6, 0, 3, 2), P("d", 9, 0, 3, 4, "timeseries"), P("e", 0, 4, 3, 3)];
  const r = evenTiles(ps, isStat);
  assert.deepEqual(r.map((q) => q.h), [2, 2, 2, 4, 3]);
  assert.equal(r[3], ps[3], "a non tile keeps its identity");
});

test("never grows a panel into the row below (the result is never taller than the input)", () => {
  const ps = [P("a", 0, 0, 3, 5), P("b", 3, 0, 3, 1)];
  for (const [i, q] of evenTiles(ps, isStat).entries()) assert.ok(q.h <= ps[i].h);
});

test("no tiles, no change; the input is not mutated", () => {
  const ps = [P("a", 0, 0, 3, 2, "table"), P("b", 3, 0, 3, 3, "table")];
  assert.deepEqual(evenTiles(ps, isStat), ps);
  const snap = JSON.stringify(ps); evenTiles(ps, () => true); assert.equal(JSON.stringify(ps), snap);
});

test("px reads a token or falls back", () => {
  assert.equal(px("44px", 64), 44); assert.equal(px(" 6px", 10), 6);
  assert.equal(px("", 64), 64); assert.equal(px("auto", 10), 10); assert.equal(px("-3px", 10), 10);
});
