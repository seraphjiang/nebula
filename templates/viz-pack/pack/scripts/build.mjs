// Build the pack: merge each type's schemas into nebula.json, bundle web/index.js (SDK and kit stay external: the shell
// serves one copy), and measure every type on its own against the gzip budget in package.json ("nebula.budgetGz").
// Exit code 1 when a type is over budget. Raise a budget only with the measured number and the reason in a comment.
import { build } from "esbuild";
import { readFileSync, writeFileSync, copyFileSync, mkdirSync, existsSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const read = (p) => JSON.parse(readFileSync(join(root, p), "utf8"));
const manifest = read("nebula.json");
const budget = read("package.json").nebula?.budgetGz ?? 25600;
const common = { bundle: true, format: "esm", target: "es2022", minify: true, external: ["@nebula/sdk", "@nebula/ui", "@nebula/ui/*", "preact", "preact/*"], write: false, logLevel: "warning" };

export const typeDir = (id) => id.slice(id.lastIndexOf(".") + 1);

const decls = manifest.contributes?.visualizations ?? [];
mkdirSync(join(root, "web"), { recursive: true });
for (const d of decls) {
  const dir = `src/${typeDir(d.id)}`;
  if (existsSync(join(root, dir, "options.schema.json"))) d.optionsSchema = read(`${dir}/options.schema.json`);
  if (existsSync(join(root, dir, "editor.schema.json"))) d.editorSchema = read(`${dir}/editor.schema.json`);
  if (existsSync(join(root, dir, "preview.png"))) { copyFileSync(join(root, dir, "preview.png"), join(root, `web/${typeDir(d.id)}.preview.png`)); d.preview = `web/${typeDir(d.id)}.preview.png`; }
}
writeFileSync(join(root, "nebula.json"), JSON.stringify(manifest, null, 2) + "\n");

const main = await build({ ...common, entryPoints: [join(root, "src/index.ts")], outfile: join(root, "web/index.js") });
writeFileSync(join(root, "web/index.js"), main.outputFiles[0].contents);

let over = 0;
for (const d of decls) {
  const r = await build({ ...common, entryPoints: [join(root, `src/${typeDir(d.id)}/index.ts`)], outfile: "type.js" });
  const gz = gzipSync(r.outputFiles[0].contents, { level: 6 }).length;
  const ok = gz <= budget;
  if (!ok) over++;
  console.log(`${ok ? "ok  " : "OVER"} ${d.id}  ${gz} B gzip of ${budget} B`);
}
console.log(`web/index.js ${gzipSync(readFileSync(join(root, "web/index.js")), { level: 6 }).length} B gzip (all types)`);
if (over) { console.error(`${over} type(s) over the size budget`); process.exit(1); }
