// Visualization contract skeleton (ADR 0002): constants and the manifest entry.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-viz-")), "viz.mjs");
await build({ stdin: { contents: 'export * from "./viz";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const V = await import(pathToFileURL(out).href);

const schema = JSON.parse(readFileSync(resolve(here, "../../../schema/extension.manifest.schema.json"), "utf8"));
const ajv = new Ajv2020({ strict: false, allErrors: true });
const validate = ajv.compile(schema);
const manifest = (viz) => ({ id: "x.viz-pack", version: "1.0.0", engines: { nebula: "^0.1.0", viz: "^1.0.0" }, contributes: { visualizations: viz } });
const pie = { id: "nebula.viz.pie", version: "1.0.0", title: "Pie", category: "basic", aliases: ["osd:pie"], accepts: [{ shape: "table", min: { string: 1, number: 1 }, max: { frames: 1 } }], optionsSchema: { type: "object" }, capabilities: ["export-png"], interactions: ["filter"], sizeHint: { minW: 3, minH: 3 } };

test("VIZ_API_VERSION is a semver string", () => assert.match(V.VIZ_API_VERSION, /^\d+\.\d+\.\d+$/));
test("manifest accepts a visualization contribution and engines.viz", () => assert.equal(validate(manifest([pie])), true, JSON.stringify(validate.errors)));
test("manifest rejects bad id, unknown field, unknown category", () => {
  assert.equal(validate(manifest([{ ...pie, id: "Pie" }])), false);
  assert.equal(validate(manifest([{ ...pie, code: "x" }])), false);
  assert.equal(validate(manifest([{ ...pie, category: "weird" }])), false);
  assert.equal(validate(manifest([{ id: "nebula.viz.pie", version: "1.0.0" }])), false);
});
