// Runs the pack's specs: bundles test/*.spec.tsx with esbuild (TSX, css and json as text/data) and runs them under node:test.
import { build } from "esbuild";
import { spawnSync } from "node:child_process";
import { readdirSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "../../..");
const only = process.argv.slice(2);
const out = join(here, ".build");
rmSync(out, { recursive: true, force: true });
const entries = readdirSync(here).filter((f) => /\.spec\.tsx?$/.test(f) && (!only.length || only.some((o) => f.includes(o)))).map((f) => join(here, f));
await build({
  entryPoints: entries, outdir: out, bundle: true, format: "esm", platform: "node", target: "node22", jsx: "automatic", jsxImportSource: "preact",
  loader: { ".css": "text" }, outExtension: { ".js": ".mjs" }, external: ["happy-dom", "node:*", "ajv", "ajv/*", "esbuild", "@nebula/testkit/*"], logLevel: "warning",
  alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts"), "@nebula/ui/charts": join(root, "packages/ui/src/charts.ts") },
  nodePaths: [join(root, "node_modules")],
});
const r = spawnSync(process.execPath, ["--test", ...readdirSync(out).filter((f) => f.endsWith(".mjs")).map((f) => join(out, f))], { stdio: "inherit", cwd: here, env: { ...process.env, VIZ_PACK_DIR: resolve(here, "..") } });
rmSync(out, { recursive: true, force: true });
process.exit(r.status ?? 1);
