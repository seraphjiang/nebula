// Conformance of every visualization type in nebula.json (@nebula/testkit/viz). Adding a type needs no change here.
import { test } from "node:test";
import { readFileSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { build } from "esbuild";
import { assertConformViz, loadVizFixtures } from "@nebula/testkit/viz";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const manifest = JSON.parse(readFileSync(join(root, "nebula.json"), "utf8"));
const budgetGz = JSON.parse(readFileSync(join(root, "package.json"), "utf8")).nebula?.budgetGz;
const out = mkdtempSync(join(tmpdir(), "viz-pack-"));

for (const declaration of manifest.contributes?.visualizations ?? []) {
  test(`${declaration.id} conforms`, async () => {
    const dir = declaration.id.slice(declaration.id.lastIndexOf(".") + 1);
    const file = join(out, `${dir}.mjs`);
    await build({ entryPoints: [join(root, "src", dir, "index.ts")], outfile: file, bundle: true, format: "esm", minify: true, external: ["@nebula/sdk"], logLevel: "silent" });
    const impl = (await import(pathToFileURL(file).href)).default;
    await assertConformViz(declaration.id, { declaration, impl, fixtures: loadVizFixtures(join(root, "fixtures"), declaration.id), bundle: { file }, budgetGz });
  });
}
