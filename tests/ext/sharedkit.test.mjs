// X23: preact and the @nebula/ui kit are built once into the shell (hashed ES modules, named in boot.js) and extensions import them through the import map.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, existsSync, rmSync, mkdirSync, mkdtempSync } from "node:fs";
import { join, relative, sep } from "node:path";
import { buildShell, buildExt, root, KIT_SPECIFIERS } from "../../scripts/build.mjs";

// Own build outputs (shell and extension variants): nothing here rewrites dist/shell or extensions/*/web that other groups read (docs/TEST-RUNNER.md).
mkdirSync(join(root, "dist"), { recursive: true });
const dist = mkdtempSync(join(root, "dist/sharedkit-"));
after(() => rmSync(dist, { recursive: true, force: true }));
await buildShell(root, { out: join(dist, "shell") });
const shellDir = join(dist, "shell");
const read = (f) => readFileSync(join(shellDir, f), "utf8");
const kit = JSON.parse(read("kit.json"));

test("every kit specifier has a content hashed file that exists, and boot.js carries the same names", () => {
  assert.deepEqual(Object.keys(kit.files).sort(), [...KIT_SPECIFIERS].sort());
  const boot = read("boot.js");
  for (const [spec, f] of Object.entries(kit.files)) {
    assert.match(f, /^kit-[a-z-]+-[A-Za-z0-9_-]{6,}\.js$/, spec); // served as immutable (hashedChunk in core/server/httpapi/assets.go)
    assert.ok(existsSync(join(shellDir, f)), f);
    assert.ok(boot.includes(f), `boot.js lists ${f}`);
  }
  assert.ok(!boot.includes("__NEBULA_KIT__"));
  assert.match(kit.version, /^\d+\.\d+\.\d+/);
  assert.equal(kit.version, JSON.parse(readFileSync(join(root, "packages/ui/package.json"), "utf8")).version);
});

test("kit files only import each other, and Preact exists once in them (one instance for every extension)", () => {
  const files = readdirSync(shellDir).filter((f) => f.startsWith("kit-") && f.endsWith(".js"));
  let preactCopies = 0;
  for (const f of files) {
    const src = read(f);
    for (const m of src.matchAll(/(?:^|[;}])\s*(?:import|export)\s*(?:[^"'`;]*?from)?\s*"([^"]+)"/g)) assert.match(m[1], /^\.\/kit-[\w-]+\.js$/, `${f} imports ${m[1]}`);
    if (src.includes("debounceRendering")) preactCopies++;
  }
  assert.equal(preactCopies, 1, "preact core is in exactly one kit file");
});

test("the shell does not import the shared copies: its Preact is private and sealed", () => {
  for (const f of readdirSync(shellDir).filter((f) => /^(app|login|agent|chunk-.*)\.js$/.test(f))) {
    const src = read(f);
    for (const m of src.matchAll(/from\s*"(preact[^"]*|@nebula\/ui[^"]*)"/g)) assert.fail(`${f} imports the shared ${m[1]}`);
  }
});

test("extension builds externalise preact and the kit; --bundle-kit inlines them", async () => {
  const dir = "extensions/explore";
  const o = join(dist, "ext");
  await buildExt(dir, root, { outDir: o });
  const shared = readFileSync(join(o, "index.js"), "utf8");
  assert.match(shared, /from\s*"preact\/hooks"/);
  assert.match(shared, /from\s*"@nebula\/ui"/);
  assert.ok(!shared.includes("debounceRendering"), "no preact core inside a shared-kit extension");
  const sharedSize = shared.length;
  await buildExt(dir, root, { bundleKit: true, outDir: o });
  const own = readFileSync(join(o, "index.js"), "utf8");
  assert.ok(!/from\s*"(preact|@nebula\/ui)/.test(own), "self contained");
  assert.ok(own.includes("debounceRendering"));
  assert.ok(own.length > sharedSize + 30000, `bundled ${own.length} vs shared ${sharedSize}`);
  await buildExt(dir, root, { withFallback: true, outDir: o });
  const twin = join(o, "index.bundled.js");
  assert.ok(existsSync(twin) && readFileSync(twin, "utf8").includes("debounceRendering"));
});

// M7.4b: not only the sample: every first party extension builds against the shared copies. A bundle that again carries its own Preact or kit fails here
// (a new import path that bypasses the aliases, a dependency that bundles preact, a copied kit file).
test("no first party extension bundle carries its own preact or kit copy", async () => {
  const exts = readdirSync(join(root, "extensions")).filter((d) => existsSync(join(root, "extensions", d, "web/src/index.ts")));
  assert.ok(exts.length >= 20, "found the extensions: " + exts.length);
  const allowed = new Set(["@nebula/sdk", ...KIT_SPECIFIERS]);
  const o = join(dist, "all");
  for (const d of exts) {
    const out = join(o, d);
    const built = await buildExt("extensions/" + d, root, { outDir: out, metafile: true });
    // what the bundle was made from: nothing of the kit, the shell's kit sources or Preact may be among the inputs (a relative import of packages/ui/src, a copied kit file,
    // a dependency that brings its own preact). Inputs are read from esbuild's metafile, not guessed from strings in the output.
    assert.ok(built.inputs.some((p) => p.startsWith(join(root, "extensions", d) + sep)), `${d}: the metafile lists the extension's own files`);
    for (const p of built.inputs) {
      const rel = relative(root, p).split(sep).join("/");
      assert.ok(!(rel.startsWith("packages/ui/") || rel.startsWith("shell/kit/") || /(^|\/)node_modules\/preact(\/|$)/.test(rel)), `${d} bundles ${rel}; it must import preact and @nebula/ui through the import map`);
    }
    const js = readFileSync(join(out, "index.js"), "utf8");
    const bare = [...js.matchAll(/^(?:import|export)\s*(?:[^"'`;\n]*?from\s*)?"([^"]+)"/gm)].map((m) => m[1]);
    for (const b of bare) assert.ok(allowed.has(b), `${d} imports ${b}, which the import map does not supply`);
  }
});
