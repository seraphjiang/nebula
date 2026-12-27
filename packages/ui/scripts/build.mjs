// ui: build. ESM bundle (preact external), one stylesheet, and .d.ts.
import { build } from "esbuild";
import { execFileSync } from "node:child_process";
import { cpSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const dist = join(root, "dist");
rmSync(dist, { recursive: true, force: true });
mkdirSync(dist, { recursive: true });

await build({
  entryPoints: { index: join(root, "src/index.ts"), charts: join(root, "src/charts.ts"), viz: join(root, "src/viz.ts"), palette: join(root, "src/palette.tsx"), data: join(root, "src/data.ts") }, outdir: dist,
  bundle: true, format: "esm", target: "es2022", minify: true, sourcemap: true,
  external: ["preact", "preact/*"], jsx: "automatic", jsxImportSource: "preact",
  loader: { ".css": "text" }, legalComments: "none",
});
// The standalone stylesheet is the exact text the JS adopts.
writeFileSync(join(dist, "ui.css"), readFileSync(join(root, "src/styles.css")));
// Declarations (tsc binary from the workspace root).
const tsc = join(root, "../../node_modules/.bin/tsc");
execFileSync(tsc, ["-p", join(root, "tsconfig.build.json")], { stdio: "inherit" });
cpSync(join(root, "src/env.d.ts"), join(dist, "env.d.ts"));
console.log("ui: build ok ->", dist);
