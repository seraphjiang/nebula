// X25.29: "1 error", not "1 errors" (UX review 3, P3-03), and the ellipsis cut the stacked waterfall uses for long span names.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "nebula-plural-"));
await build({ entryPoints: [join(root, "extensions/_shared/src/count.ts")], outfile: join(dir, "count.mjs"), bundle: true, format: "esm", logLevel: "silent" });
const { plural, clip } = await import(pathToFileURL(join(dir, "count.mjs")).href);
rmSync(dir, { recursive: true, force: true });

test("plural: one is singular, zero and many are plural", () => {
  assert.equal(plural(1, "error"), "1 error");
  assert.equal(plural(0, "error"), "0 errors");
  assert.equal(plural(2, "error"), "2 errors");
  assert.equal(plural(5, "span"), "5 spans");
  assert.equal(plural(1, "span"), "1 span");
});

test("plural: irregular plurals are passed in; negative and fractional numbers are plural", () => {
  assert.equal(plural(1, "series", "series"), "1 series");
  assert.equal(plural(3, "series", "series"), "3 series");
  assert.equal(plural(1, "query", "queries"), "1 query");
  assert.equal(plural(2, "query", "queries"), "2 queries");
  assert.equal(plural(-1, "error"), "-1 errors");
  assert.equal(plural(1.5, "second"), "1.5 seconds");
});

test("clip: short text is kept, long text ends with one ellipsis within the limit", () => {
  assert.equal(clip("frontend GET /checkout", 40), "frontend GET /checkout");
  assert.equal(clip("frontend GET /checkout", 22), "frontend GET /checkout");
  const c = clip("checkout POST /checkout/confirm", 16);
  assert.equal(c.length, 16); assert.ok(c.endsWith("\u2026")); assert.equal(c.indexOf("\u2026"), c.length - 1);
  assert.equal(clip("abc", 1), "\u2026");
  assert.equal(clip("abc", 0), "\u2026");
  assert.equal(clip("anything", Infinity), "anything");
});
