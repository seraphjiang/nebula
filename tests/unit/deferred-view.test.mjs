// X25.p39-3: the failed-load sentence says what happened and mentions the connection only for a network failure.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "defview-")), "d.mjs");
await build({ entryPoints: [join(root, "shell/deferred-view.ts")], outfile: out, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const { failedText, isNetworkFailure } = await import(pathToFileURL(out).href);

test("a network failure mentions the connection, a code error does not", () => {
  for (const e of [new TypeError("Failed to fetch dynamically imported module: https://x/ext/a.js"), new TypeError("Failed to fetch"), new Error("error loading dynamically imported module")]) {
    assert.equal(isNetworkFailure(e), true, String(e));
    assert.match(failedText("Reports", e), /^Reports could not be loaded\..*check your connection/);
  }
  for (const e of [new Error("entry has no default export with activate()"), new TypeError("x is not a function"), "boom", undefined]) {
    assert.equal(isNetworkFailure(e), false, String(e));
    const t = failedText("Reports", e);
    assert.match(t, /^Reports could not be loaded because it failed to start\./);
    assert.doesNotMatch(t, /connection/);
  }
});
