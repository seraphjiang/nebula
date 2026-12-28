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
// size test reads dist/, so make sure it exists. The parallel test runner (docs/TEST-RUNNER.md) builds it once in its own group and sets
// NEBULA_UI_PREBUILT=1: rebuilding in place would delete dist/ under the type checks that read it at the same time.
if (!process.env.NEBULA_UI_PREBUILT) {
  const b = spawnSync(process.execPath, [join(root, "scripts/build.mjs")], { stdio: "inherit" });
  if (b.status) process.exit(b.status);
}
const files = readdirSync(out).filter((f) => f.endsWith(".mjs")).map((f) => join(out, f));
// CI sets NEBULA_JUNIT_FILE to also get a machine-readable report next to the normal console output.
const junit = process.env.NEBULA_JUNIT_FILE;
const reporters = junit ? ["--test-reporter=spec", "--test-reporter-destination=stdout", "--test-reporter=junit", `--test-reporter-destination=${junit}`] : [];
const r = spawnSync(process.execPath, ["--test", ...reporters, ...files], { stdio: "inherit", cwd: root });
rmSync(out, { recursive: true, force: true });
process.exit(r.status ?? 1);
