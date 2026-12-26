// Build driver (esbuild, pure Node). Usage:
//   node scripts/build.mjs shell            -> dist/shell/** (and the copy the Go binary embeds)
//   node scripts/build.mjs package sdk|ui   -> dist/<name>/index.js
//   node scripts/build.mjs ext <dir>        -> <dir>/web/index.js (+ type check is separate: tsc-ext)
import { build } from "esbuild";
import { writeFileSync, cpSync, mkdirSync, readdirSync, rmSync, statSync, existsSync, copyFileSync } from "node:fs";
import { join, dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import { readFileSync } from "node:fs";

export const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const common = { bundle: true, format: "esm", target: "es2022", minify: true, legalComments: "none", logLevel: "silent" };

export function sizes(dir) {
  const out = [];
  const walk = (d) => { for (const n of readdirSync(d)) { const p = join(d, n); statSync(p).isDirectory() ? walk(p) : out.push(p); } };
  walk(dir);
  return out.map((p) => ({ file: p.slice(dir.length + 1), bytes: statSync(p).size, gzip: gzipSync(readFileSync(p)).length }));
}

export async function buildShell(rootDir = root) {
  const out = join(rootDir, "dist/shell");
  rmSync(out, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });
  // @nebula/sdk is supplied through the import map: one instance for the shell and every extension.
  // app, login and the lazily loaded agent panel share Preact and the UI kit through code splitting; the admin and "my extensions" screens are lazy chunks.
  await build({ ...common, entryPoints: { app: join(rootDir, "shell/app.ts"), login: join(rootDir, "shell/login.ts"), agent: join(rootDir, "shell/agent/index.tsx") }, outdir: out, splitting: true, chunkNames: "chunk-[hash]",
    external: ["@nebula/sdk", "@ext/*"], supported: { "top-level-await": true }, sourcemap: false,
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, alias: { "@nebula/ui/palette": join(rootDir, "packages/ui/src/palette.tsx"), "@nebula/ui/charts": join(rootDir, "packages/ui/src/charts.ts"), "@nebula/ui/data": join(rootDir, "packages/ui/src/data.ts"), "@nebula/ui": join(rootDir, "packages/ui/src/index.ts") }, nodePaths: [join(rootDir, "node_modules")] });
  await build({ ...common, entryPoints: { sdk: join(rootDir, "packages/sdk/src/index.ts") }, outdir: out });
  for (const f of ["boot.js", "index.html"]) copyFileSync(join(rootDir, "shell", f), join(out, f));
  // shell.css = the design system's stylesheet (tokens + every .nb- component, so the light-DOM chrome and the shadow-DOM
  // views share one source of truth) followed by the few shell-only rules.
  writeFileSync(join(out, "shell.css"), readFileSync(join(rootDir, "packages/ui/src/styles.css"), "utf8") + "\n" + readFileSync(join(rootDir, "shell/shell.css"), "utf8"));
  // The bundled UI font (Inter, SIL OFL, latin subset, 48 KB woff2): same origin, referenced from shell.css with a relative URL.
  mkdirSync(join(out, "fonts"), { recursive: true });
  for (const f of readdirSync(join(rootDir, "shell/fonts"))) copyFileSync(join(rootDir, "shell/fonts", f), join(out, "fonts", f));
  // Themes: every shell/theme/*.css is served as /_shell/themes/<id>.css; index.json lists them (plus the built-in default, which is the kit's own tokens).
  const themes = [{ id: "nebula", label: "Nebula" }];
  mkdirSync(join(out, "themes"), { recursive: true });
  for (const f of readdirSync(join(rootDir, "shell/theme")).filter((n) => n.endsWith(".css")).sort()) {
    const css = readFileSync(join(rootDir, "shell/theme", f), "utf8");
    const m = /@theme\s+([a-z][a-z0-9-]*)\s+"([^"]{1,40})"/.exec(css);
    if (!m || m[1] + ".css" !== f) throw new Error(`shell/theme/${f}: the first comment must declare /* @theme ${f.replace(/\.css$/, "")} "Label" */`);
    copyFileSync(join(rootDir, "shell/theme", f), join(out, "themes", f));
    themes.push({ id: m[1], label: m[2] });
  }
  writeFileSync(join(out, "themes/index.json"), JSON.stringify({ themes }));
  // Go embeds this copy (go:embed cannot reach outside the package directory).
  const emb = join(rootDir, "core/server/shellassets/dist");
  rmSync(emb, { recursive: true, force: true });
  cpSync(out, emb, { recursive: true });
  writeFileSync(join(emb, ".gitkeep"), ""); // keeps go:embed valid on a fresh checkout
  return sizes(out);
}

export async function buildPackage(name, rootDir = root) {
  const entry = join(rootDir, "packages", name, "src/index.ts");
  if (!existsSync(entry)) throw new Error(`packages/${name}/src/index.ts does not exist`);
  const out = join(rootDir, "dist", name);
  rmSync(out, { recursive: true, force: true });
  // @nebula/ui is Preact + CSS-as-text; preact stays a peer dependency (the shell supplies one copy).
  const ui = name === "ui" ? { jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" } } : {};
  await build({ ...common, ...ui, entryPoints: { index: entry }, outdir: out, external: name === "ui" ? ["@nebula/sdk", "preact", "preact/*"] : ["@nebula/sdk"] });
  return sizes(out);
}

/** Bundles extensions/<x>/web/src/index.ts to web/index.js. @nebula/sdk stays external (import map at runtime). */
export async function buildExt(dir, rootDir = root) {
  const d = resolve(rootDir, dir);
  const entry = join(d, "web/src/index.ts");
  if (!existsSync(entry)) throw new Error(`${dir}/web/src/index.ts does not exist`);
  // The runtime import map only supplies @nebula/sdk. @nebula/ui and preact are bundled into the extension that
  // imports them (esbuild tree-shakes what it does not use), so each extension is self contained.
  await build({
    ...common, entryPoints: [entry], outfile: join(d, "web/index.js"), external: ["@nebula/sdk"],
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui/palette": join(rootDir, "packages/ui/src/palette.tsx"), "@nebula/ui/charts": join(rootDir, "packages/ui/src/charts.ts"), "@nebula/ui/data": join(rootDir, "packages/ui/src/data.ts"), "@nebula/ui": join(rootDir, "packages/ui/src/index.ts") },
  });
  // Own stylesheet: web/src/style.css (if present) -> web/index.css after the shared chart and form styles.
  const own = join(d, "web/src/style.css");
  if (existsSync(own)) writeFileSync(join(d, "web/index.css"), readFileSync(join(rootDir, "extensions/_shared/viz.css"), "utf8") + "\n" + readFileSync(own, "utf8"));
  return sizes(join(d, "web")).filter((s) => s.file === "index.js" || (existsSync(own) && s.file === "index.css"));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [cmd, arg] = process.argv.slice(2);
  try {
    const r = cmd === "shell" ? await buildShell() : cmd === "package" ? await buildPackage(arg) : cmd === "ext" ? await buildExt(arg) : null;
    if (!r) throw new Error("usage: build.mjs shell | package <name> | ext <dir>");
    for (const s of r) console.log(`${s.file.padEnd(14)} ${String(s.bytes).padStart(7)} B  ${String(s.gzip).padStart(6)} B gzip`);
  } catch (e) {
    console.error(e.message ?? e);
    process.exit(1);
  }
}
