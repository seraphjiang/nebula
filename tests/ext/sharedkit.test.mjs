// X23: preact and the @nebula/ui kit are built once into the shell (hashed ES modules, named in boot.js) and extensions import them through the import map.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, existsSync, rmSync, mkdirSync, mkdtempSync } from "node:fs";
import { join } from "node:path";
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
