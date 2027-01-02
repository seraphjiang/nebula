// Build driver (esbuild, pure Node). Usage:
//   node scripts/build.mjs shell            -> dist/shell/** (and the copy the Go binary embeds)
//   node scripts/build.mjs package sdk|ui   -> dist/<name>/index.js
//   node scripts/build.mjs ext <dir> [--bundle-kit] -> <dir>/web/index.js (+ type check is separate: tsc-ext); the kit is shared unless --bundle-kit;
//                                             --with-fallback also writes web/index.bundled.js (self contained, for manifest web.bundledEntry)
import { build, transform } from "esbuild";
import { requireEsbuild } from "./lib/esbuild-check.mjs";
import { writeFileSync, cpSync, mkdirSync, readdirSync, rmSync, statSync, existsSync, copyFileSync } from "node:fs";
import { join, dirname, resolve, basename } from "node:path";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import { readFileSync } from "node:fs";

export const root = resolve(dirname(fileURLToPath(import.meta.url)), "..");

// The shared kit (X23): preact and the @nebula/ui entries are built once into the shell as content hashed ES modules and
// reached through the import map by the shell and by every extension, so there is one Preact instance and one copy of the kit.
// key = bare specifier, value = entry file (relative to the repository root).
export const KIT_ENTRIES = {
  "preact": "shell/kit/preact.ts",
  "preact/hooks": "shell/kit/preact-hooks.ts",
  "preact/jsx-runtime": "shell/kit/preact-jsx-runtime.ts",
  "@nebula/ui": "packages/ui/src/index.ts",
  "@nebula/ui/data": "packages/ui/src/data.ts",
  "@nebula/ui/charts": "packages/ui/src/charts.ts",
  "@nebula/ui/viz": "packages/ui/src/viz.ts",
  "@nebula/ui/palette": "packages/ui/src/palette.tsx",
};
export const KIT_SPECIFIERS = Object.keys(KIT_ENTRIES);
const kitAlias = (rootDir) => ({ "@nebula/ui/palette": join(rootDir, "packages/ui/src/palette.tsx"), "@nebula/ui/charts": join(rootDir, "packages/ui/src/charts.ts"), "@nebula/ui/viz": join(rootDir, "packages/ui/src/viz.ts"), "@nebula/ui/data": join(rootDir, "packages/ui/src/data.ts"), "@nebula/ui": join(rootDir, "packages/ui/src/index.ts") });
const kitName = (spec) => spec.replace(/^@nebula\//, "").replace(/\//g, "-");
/** The shell bundles the kit's stylesheet text once, as the page's own shell.css (shell/kit/pagecss.ts), instead of a second 59 KB copy (X48.1). */
const shellKitCss = (rootDir) => ({ name: "shell-kit-css", setup(b) { b.onResolve({ filter: /(^|\/)styles\.css$/ }, (a) => (a.importer.endsWith("packages/ui/src/styles.ts") ? { path: join(rootDir, "shell/kit/pagecss.ts") } : undefined));
  b.onResolve({ filter: /(^|\/)data\.css$/ }, (a) => (a.importer.endsWith("packages/ui/src/data/styles.ts") ? { path: join(rootDir, "shell/kit/datacss.ts") } : undefined)); } });
/** p130a (shell-gzip-diet): a stylesheet the shell or the kit embeds as text is minified first (comments and white space out, same rules); the bundler's text loader keeps it byte for byte otherwise. */
const minifyCss = async (css) => (await transform(css, { loader: "css", minify: true, legalComments: "none" })).code;
const cssMin = { name: "css-min", setup(b) { b.onLoad({ filter: /\.css$/ }, async (a) => ({ contents: await minifyCss(readFileSync(a.path, "utf8")), loader: "text" })); } };
const common = { bundle: true, format: "esm", target: "es2022", minify: true, legalComments: "none", logLevel: "silent" };

export function sizes(dir) {
  const out = [];
  const walk = (d) => { for (const n of readdirSync(d)) { const p = join(d, n); statSync(p).isDirectory() ? walk(p) : out.push(p); } };
  walk(dir);
  return out.map((p) => ({ file: p.slice(dir.length + 1), bytes: statSync(p).size, gzip: gzipSync(readFileSync(p)).length }));
}

/**
 * True when the test runner (scripts/test.mjs, docs/TEST-RUNNER.md) built the shared artifacts of THIS checkout once for the whole run and exported
 * NEBULA_PREBUILT=<its absolute path>: consumers must then read them instead of rebuilding in the source tree, which would race with the groups
 * running at the same time. The value is a path, not a flag, so a scratch copy of the repository (dev and parity tests) still builds for real.
 */
export const prebuilt = (rootDir = root) => process.env.NEBULA_PREBUILT === resolve(rootDir);

/**
 * Builds the shell. `opts.out` writes into that directory instead of dist/shell and does not touch the copy the Go binary embeds
 * (tests of the build itself use it, so they never wipe what other groups read). Without `opts.out`, NEBULA_PREBUILT=<this checkout> reuses the existing dist/shell.
 */
export async function buildShell(rootDir = root, opts = {}) {
  const out = opts.out ? resolve(opts.out) : join(rootDir, "dist/shell");
  if (!opts.out && prebuilt(rootDir) && existsSync(join(out, "kit.json")) && existsSync(join(rootDir, "core/server/shellassets/dist/kit.json"))) return sizes(out);
  rmSync(out, { recursive: true, force: true });
  mkdirSync(out, { recursive: true });
  // 1. The shared kit: preact and the @nebula/ui entries, split so common code lives in kit-chunk-*.js files. File names carry
  //    a content hash (kit-<name>-<hash>.js), so the server can cache them as immutable and a kit change renames exactly what changed.
  const kit = await build({ ...common, entryPoints: Object.fromEntries(Object.entries(KIT_ENTRIES).map(([spec, p]) => ["kit-" + kitName(spec), join(rootDir, p)])), outdir: out, splitting: true,
    entryNames: "[name]-[hash]", chunkNames: "kit-chunk-[hash]", metafile: true, jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: kitAlias(rootDir), nodePaths: [join(rootDir, "node_modules")], plugins: [cssMin] });
  const kitMap = {};
  for (const [file, m] of Object.entries(kit.metafile.outputs)) {
    if (!m.entryPoint) continue;
    const spec = KIT_SPECIFIERS.find((sp) => resolve(rootDir, KIT_ENTRIES[sp]) === resolve(rootDir, m.entryPoint));
    kitMap[spec] = basename(file);
  }
  for (const sp of KIT_SPECIFIERS) if (!kitMap[sp]) throw new Error("kit entry " + sp + " was not built");
  const uiVersion = JSON.parse(readFileSync(join(rootDir, "packages/ui/package.json"), "utf8")).version;
  // 2. The shell. @nebula/sdk is supplied through the import map. preact and the kit are NOT shared with extensions: the shell bundles a private copy
  //    (shell/kit/private.ts seals it), so no extension can hook the rendering of sign-in, token, confirm and settings views (docs/ISOLATION.md, "Shared kit").
  //    app, login and the lazily loaded agent panel share their code through chunk-*.js; the admin and "my extensions" screens are lazy chunks.
  await build({ ...common, entryPoints: { app: join(rootDir, "shell/app.ts"), login: join(rootDir, "shell/login.ts"), agent: join(rootDir, "shell/agent/index.tsx") }, outdir: out, splitting: true, chunkNames: "chunk-[hash]", plugins: [shellKitCss(rootDir), cssMin],
    external: ["@nebula/sdk", "@ext/*"], supported: { "top-level-await": true }, sourcemap: false,
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, alias: kitAlias(rootDir), nodePaths: [join(rootDir, "node_modules")] });
  // 3. sdk.js is the module extensions import. It is its OWN esbuild run (R201-02, p155a): sharing chunks with the shell would give an extension the shell's
  //    trace state (runInAction could set the id the shell's fetch sends) and the shell's VizRegistry prototype. No chunk is shared; docs/ISOLATION.md, tests/unit/sdk-separate.test.mjs.
  await build({ ...common, entryPoints: { sdk: join(rootDir, "packages/sdk/src/index.ts") }, outdir: out });
  // boot.js carries the kit's file names (no extra request before the import map can be installed) and preloads the entries a page with extensions needs.
  const kitInfo = { version: uiVersion, files: kitMap };
  writeFileSync(join(out, "kit.json"), JSON.stringify(kitInfo));
  const bootSrc = readFileSync(join(rootDir, "shell/boot.js"), "utf8");
  if (!bootSrc.includes('"__NEBULA_KIT__"')) throw new Error("shell/boot.js lost its __NEBULA_KIT__ placeholder");
  // p153a (shell-gzip-diet): the classic script is minified like the other shell scripts (same code; top level names of a script are kept by the transform), the kit names are put in first.
  writeFileSync(join(out, "boot.js"), (await transform(bootSrc.replace('"__NEBULA_KIT__"', JSON.stringify(kitInfo)), { minify: true, legalComments: "none", target: "es2022" })).code);
  copyFileSync(join(rootDir, "shell/index.html"), join(out, "index.html"));
  // shell.css = the design system's stylesheet (tokens + every .nb- component, so the light-DOM chrome and the shadow-DOM
  // views share one source of truth) followed by the few shell-only rules.
  const kitSheet = readFileSync(join(rootDir, "packages/ui/src/styles.css"), "utf8"), shellSheet = readFileSync(join(rootDir, "shell/shell.css"), "utf8");
  if (!kitSheet.trim() || !shellSheet.trim()) throw new Error("the build would ship unstyled views: packages/ui/src/styles.css or shell/shell.css is empty or missing (the Go check core/server/shellassets.Check needs both sides of .nb-shell-rules{})");
  writeFileSync(join(out, "shell.css"), (await minifyCss(kitSheet)) + "\n.nb-shell-rules{}\n" + (await minifyCss(shellSheet)));
  // The bundled UI font (Inter, SIL OFL, latin subset, about 28 KB woff2): same origin, referenced from shell.css with a relative URL.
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
  if (opts.out) return sizes(out);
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

/**
 * Bundles extensions/<x>/web/src/index.ts to web/index.js. @nebula/sdk, preact and the @nebula/ui entries stay external: the import map
 * maps them to the one copy the shell serves (X23). `bundleKit: true` (CLI: --bundle-kit) inlines preact and the kit instead, for an
 * extension that must be self contained (it then carries its own Preact instance and kit, about 25 KB gzip more).
 * `withFallback: true` (--with-fallback) also writes web/index.bundled.js. `outDir` writes index.js, index.bundled.js and index.css there instead of
 * web/ (tests of the build use it, so the artifacts other groups read never change). NEBULA_PREBUILT=<this checkout> without `outDir` reuses an existing web/index.js.
 */
export async function buildExt(dir, rootDir = root, opts = {}) {
  const d = resolve(rootDir, dir);
  const entry = join(d, "web/src/index.ts");
  if (!existsSync(entry)) throw new Error(`${dir}/web/src/index.ts does not exist`);
  const bundleKit = opts.bundleKit === true;
  const wd = opts.outDir ? resolve(opts.outDir) : join(d, "web");
  const own = join(d, "web/src/style.css");
  if (!opts.outDir && prebuilt(rootDir) && existsSync(join(wd, "index.js")) && (!existsSync(own) || existsSync(join(wd, "index.css")))) return sizes(wd).filter((s) => s.file === "index.js" || (existsSync(own) && s.file === "index.css"));
  mkdirSync(wd, { recursive: true });
  const built = await build({
    ...common, entryPoints: [entry], outfile: join(wd, "index.js"), external: bundleKit ? ["@nebula/sdk"] : ["@nebula/sdk", ...KIT_SPECIFIERS],
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    metafile: opts.metafile === true,
    ...(bundleKit ? { alias: kitAlias(rootDir) } : {}),
  });
  // A self contained twin the shell falls back to when the shared kit is out of the manifest's engines.ui range (manifest web.bundledEntry).
  if (opts.withFallback && !bundleKit) {
    await build({ ...common, entryPoints: [entry], outfile: join(wd, "index.bundled.js"), external: ["@nebula/sdk"], jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" }, alias: kitAlias(rootDir) });
  }
  // Own stylesheet: web/src/style.css (if present) -> web/index.css after the shared chart and form styles.
  // A first line `@shared scope.css` (any number of such lines) adds extensions/_shared/<file> between the shared chart styles and the own ones.
  if (existsSync(own)) {
    const ownCss = readFileSync(own, "utf8"), shared = [...ownCss.matchAll(/^\/?\*?\s*@shared\s+([\w.-]+\.css)\s*\*?\/?\s*$/gm)].map((m) => readFileSync(join(rootDir, "extensions/_shared", m[1]), "utf8"));
    writeFileSync(join(wd, "index.css"), [readFileSync(join(rootDir, "extensions/_shared/viz.css"), "utf8"), ...shared, ownCss].join("\n"));
  }
  const out = sizes(wd).filter((s) => s.file === "index.js" || (existsSync(own) && s.file === "index.css"));
  if (opts.metafile) out.inputs = Object.keys(built.metafile.inputs).map((p) => resolve(p)); // every file esbuild read for the bundle, absolute (opts.metafile, for the shared kit test)
  return out;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [cmd, arg, ...flags] = process.argv.slice(2);
  requireEsbuild(); // X25.incident-esbuild: before any work, a missing or wrong native binary stops here with the plain message
  try {
    const r = cmd === "shell" ? await buildShell() : cmd === "package" ? await buildPackage(arg) : cmd === "ext" ? await buildExt(arg, root, { bundleKit: flags.includes("--bundle-kit"), withFallback: flags.includes("--with-fallback") }) : null;
    if (!r) throw new Error("usage: build.mjs shell | package <name> | ext <dir> [--bundle-kit | --with-fallback]");
    for (const s of r) console.log(`${s.file.padEnd(14)} ${String(s.bytes).padStart(7)} B  ${String(s.gzip).padStart(6)} B gzip`);
  } catch (e) {
    console.error(e.message ?? e);
    process.exit(1);
  }
}
