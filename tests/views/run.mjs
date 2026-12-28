// Unit tests for shell/views: bundles *.spec.ts(x) with esbuild (TSX, css as text, @nebula/ui from source), runs node:test on happy-dom.
import { build } from "esbuild";
import { spawnSync } from "node:child_process";
import { readdirSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "../..");
// A private output directory per process (inside the repository so the bundles resolve node_modules): views runs never collide (docs/TEST-RUNNER.md).
const out = join(root, "dist", `views-${process.pid}`);
rmSync(out, { recursive: true, force: true });
const only = process.env.NEBULA_VIEWS_ONLY; // e.g. NEBULA_VIEWS_ONLY=migrate runs tests/views/migrate.spec.tsx alone
const entries = readdirSync(here).filter((f) => /\.spec\.tsx?$/.test(f) && (!only || f.startsWith(only))).map((f) => join(here, f));
await build({
  entryPoints: entries, outdir: out, bundle: true, format: "esm", platform: "node", target: "node22",
  jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, outExtension: { ".js": ".mjs" },
  alias: { "@nebula/ui/viz": join(root, "packages/ui/src/viz.ts"), "@nebula/ui/data": join(root, "packages/ui/src/data.ts"), "@nebula/ui": join(root, "packages/ui/src/index.ts") }, nodePaths: [join(root, "node_modules")],
  external: ["happy-dom", "node:*"], logLevel: "warning",
});
const files = readdirSync(out).filter((f) => f.endsWith(".mjs")).map((f) => join(out, f));
const junit = process.env.NEBULA_JUNIT_FILE;
const rep = junit ? ["--test-reporter=spec", "--test-reporter-destination=stdout", "--test-reporter=junit", `--test-reporter-destination=${junit.replace(/\.xml$/, "-views.xml")}`] : [];
const r = spawnSync(process.execPath, ["--test", ...rep, ...files], { stdio: "inherit", cwd: root });
rmSync(out, { recursive: true, force: true });
process.exit(r.status ?? 1);
