// ui: test. Bundles test files with esbuild (TSX + css-as-text), then runs them under node:test.
import { build } from "esbuild";
import { spawnSync } from "node:child_process";
import { readdirSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const out = join(root, ".test-build");
rmSync(out, { recursive: true, force: true });
const entries = readdirSync(join(root, "test")).filter((f) => /\.spec\.tsx?$/.test(f)).map((f) => join(root, "test", f));
await build({
  entryPoints: entries, outdir: out, bundle: true, format: "esm", platform: "node", target: "node22",
  jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, outExtension: { ".js": ".mjs" },
  external: ["happy-dom", "node:*"], logLevel: "warning",
});
// size test reads dist/, so make sure it exists
const b = spawnSync(process.execPath, [join(root, "scripts/build.mjs")], { stdio: "inherit" });
if (b.status) process.exit(b.status);
const files = readdirSync(out).filter((f) => f.endsWith(".mjs")).map((f) => join(out, f));
const r = spawnSync(process.execPath, ["--test", ...files], { stdio: "inherit", cwd: root });
rmSync(out, { recursive: true, force: true });
process.exit(r.status ?? 1);
