// X25.p38-5: the palette lists an agent action by a short title, not by its whole description.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "shorttitle-")), "s.mjs");
await build({ entryPoints: [join(root, "shell/short-title.ts")], outfile: out, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const { shortTitle, SHORT_TITLE_MAX } = await import(pathToFileURL(out).href);

test("the first sentence is the title", () => {
  assert.equal(shortTitle("Delete a data source. Destructive: dashboards and saved queries that use it stop working; ask first."), "Delete a data source");
  assert.equal(shortTitle("Search dashboards, saved queries and datasources"), "Search dashboards, saved queries and datasources");
  assert.equal(shortTitle("Run now: starts the job"), "Run now");
  assert.equal(shortTitle("Version 1.2 of it"), "Version 1.2 of it", "a dot inside a number or name is not the end of a sentence");
});
test("a long first sentence is cut at a word and never over the limit", () => {
  const t = shortTitle("Create a brand new dashboard from a template with every variable the template asks for and then share it");
  assert.ok(t.length <= SHORT_TITLE_MAX && t.endsWith("…") && !/\s…$/.test(t), t);
  assert.equal(shortTitle("  spaced \n out  "), "spaced out");
});
