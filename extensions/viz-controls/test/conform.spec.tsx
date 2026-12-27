// X28 gate G2: the conformance kit (@nebula/testkit/viz conformViz) run against every type of this pack, with the pack's own fixtures.
// Adding a type needs no change here: it reads the generated manifest and the TYPES map of the pack entry.
import { test } from "node:test";
import { readFileSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { build } from "esbuild";
import { assertConformViz, loadVizFixtures } from "@nebula/testkit/viz";
import { TYPES } from "../web/src/index";

const dir = process.env.VIZ_PACK_DIR!;
const manifest = JSON.parse(readFileSync(join(dir, "nebula.json"), "utf8"));
const out = mkdtempSync(join(tmpdir(), "viz-conform-"));

for (const declaration of manifest.contributes.visualizations) {
  test(`${declaration.id} conforms (conformViz)`, async () => {
    const name = declaration.id.slice(declaration.id.lastIndexOf(".") + 1);
    const file = join(out, name + ".mjs");
    // the size budget is checked on the type's own chunk, with the SDK, the kit and Preact external as in `nebula ext build`
    await build({ entryPoints: [join(dir, "web/src", name, "index.tsx")], outfile: file, bundle: true, format: "esm", minify: true, jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
      external: ["@nebula/sdk", "@nebula/ui", "@nebula/ui/*", "preact", "preact/*"], logLevel: "silent" });
    await assertConformViz(declaration.id, { declaration, impl: TYPES[declaration.id]!, fixtures: loadVizFixtures(join(dir, "fixtures"), name), bundle: { file },
      perfBudgetMs: 2500 }); // kit default 1500 ms; typical here 300 to 700 ms, the margin is for a loaded CI machine
  });
}
