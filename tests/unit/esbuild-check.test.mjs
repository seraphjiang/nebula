// X25.incident-esbuild (1): the preflight that stops `npm test`, `test:quick`, `test:group` and the build, fast and plain, when esbuild's native binary is missing,
// does not run, or is not the version package-lock.json pins. It never touches node_modules: every case here points ESBUILD_BINARY_PATH at a file in a directory this
// test made, and the real binary is never moved, removed or replaced.
import { test, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, chmodSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { checkEsbuild, esbuildMessage, expectedEsbuildVersion } from "../../scripts/lib/esbuild-check.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const own = mkdtempSync(join(tmpdir(), "nebula-esbuild-check-")); // removed below, the only thing this test deletes
after(() => rmSync(own, { recursive: true, force: true }));
const fake = (name, body) => { const p = join(own, name); writeFileSync(p, `#!/bin/sh\n${body}\n`); chmodSync(p, 0o755); return p; };
const want = expectedEsbuildVersion(root);

test("the expected version is the one package-lock.json pins", () => {
  assert.match(want, /^\d+\.\d+\.\d+$/);
});

test("the real binary passes", () => {
  const r = checkEsbuild({ root });
  assert.ok(r.ok && r.found === want, JSON.stringify(r));
});

test("a missing, wrong, broken or non executable binary fails the check", () => {
  const env = (p) => ({ PATH: process.env.PATH, ESBUILD_BINARY_PATH: p });
  assert.equal(checkEsbuild({ root, env: env(join(own, "missing")) }).ok, false);
  assert.equal(checkEsbuild({ root, env: env(fake("old", "echo 0.1.0")) }).ok, false, "the wrong version");
  assert.equal(checkEsbuild({ root, env: env(fake("broken", "exit 3")) }).ok, false, "a binary that does not run");
  assert.equal(checkEsbuild({ root, env: env(fake("silent", "exit 0")) }).ok, false, "a binary that prints no version");
  const plain = join(own, "plain"); writeFileSync(plain, "echo " + want); chmodSync(plain, 0o644);
  assert.equal(checkEsbuild({ root, env: env(plain) }).ok, false, "not executable");
  assert.equal(checkEsbuild({ root, env: env(fake("good", "echo " + want)) }).ok, true, "the right version");
  assert.equal(checkEsbuild({ root, env: env(fake("good", "echo " + want)), expected: "" }).ok, false, "a lockfile that names no version");
});

test("the message is plain and names the fix", () => {
  assert.equal(esbuildMessage("0.28.2"), "esbuild's native binary is missing or the wrong version (expected 0.28.2). Run npm ci.");
});

// the entry points: each stops before doing any work, exits 1, prints the plain message, and is quick
for (const [name, args] of [["the build", ["scripts/build.mjs", "shell"]], ["npm run test:quick", ["scripts/test.mjs", "--quick"]], ["npm run test:group", ["scripts/test.mjs", "unit"]], ["npm test", ["scripts/test.mjs"]]]) {
  test(`${name} stops at once when the binary is missing`, () => {
    const t = Date.now();
    const r = spawnSync(process.execPath, args, { cwd: root, encoding: "utf8", timeout: 20000, env: { ...process.env, ESBUILD_BINARY_PATH: join(own, "missing") } });
    assert.equal(r.status, 1, r.stdout + r.stderr);
    assert.equal(r.stderr.trim(), esbuildMessage(want));
    assert.ok(Date.now() - t < 10000, "fast");
    assert.equal(r.stdout.trim(), "", "no work was started");
  });
}

test("--list does not need the binary", () => {
  const r = spawnSync(process.execPath, ["scripts/test.mjs", "--list"], { cwd: root, encoding: "utf8", timeout: 20000, env: { ...process.env, ESBUILD_BINARY_PATH: join(own, "missing") } });
  assert.equal(r.status, 0);
});
