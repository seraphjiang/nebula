// Builds nebula.json from pack.json (the pack's identity) and web/src/<type>/{type,options.schema,editor.schema}.json, so each type's
// contract lives in its own folder and the manifest cannot drift from it. `node gen-manifest.mjs` writes, `--check` fails when out of date
// (the pack's test runs the check). A pack is relocatable: this file has no dependency on the rest of the repository.
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const dir = dirname(fileURLToPath(import.meta.url));
const rd = (p) => JSON.parse(readFileSync(join(dir, p), "utf8"));
export function manifest() {
  const pack = rd("pack.json");
  const visualizations = pack.types.map((t) => ({ ...rd(`web/src/${t}/type.json`), optionsSchema: rd(`web/src/${t}/options.schema.json`), editorSchema: rd(`web/src/${t}/editor.schema.json`) }));
  const { types, ...head } = pack;
  return { ...head, engines: { nebula: "^0.1.0", sdk: "^0.1.0", viz: "^1.0.0" }, web: { entry: "web/index.js", isolation: "shadow" }, contributes: { visualizations }, permissions: ["viz:render"] };
}
const text = JSON.stringify(manifest(), null, 2) + "\n";
if (process.argv.includes("--check")) {
  if (readFileSync(join(dir, "nebula.json"), "utf8") !== text) { console.error("nebula.json is out of date: run node gen-manifest.mjs"); process.exit(1); }
} else if (process.argv[1] === fileURLToPath(import.meta.url)) writeFileSync(join(dir, "nebula.json"), text);
