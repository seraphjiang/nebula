// The node wrapper of the static scanner (scripts/security-scan.mjs) and the repository gate: the repository and every
// extension in it must scan with no active finding at or above high (docs/SECURITY-SCANNING.md).
import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { extensionDirs, main, parseArgs } from "../../scripts/security-scan.mjs";

test("parseArgs validates and defaults", () => {
  assert.deepEqual(parseArgs([]), { failOn: "high", format: "text", outDir: "", only: "", exts: [] });
  assert.equal(parseArgs(["--fail-on", "medium", "--ext", "a", "--ext", "b"]).exts.length, 2);
  assert.throws(() => parseArgs(["--format", "xml"]), /text, json or sarif/);
  assert.throws(() => parseArgs(["--format", "sarif"]), /--out-dir/);
  assert.throws(() => parseArgs(["--only", "x"]), /repo or ext/);
  assert.throws(() => parseArgs(["--nope"]), /unknown argument/);
  assert.throws(() => parseArgs(["--fail-on"]), /needs a value/);
});

test("extensionDirs lists every extension with a manifest and skips _shared", () => {
  const dirs = extensionDirs().map((d) => d.split("/").pop());
  assert.ok(dirs.includes("explorer") && dirs.includes("hello-ext"));
  assert.ok(!dirs.some((d) => d.startsWith("_")));
});

function fixture(code) {
  const d = mkdtempSync(join(tmpdir(), "secscan-fx-"));
  mkdirSync(join(d, "web"));
  writeFileSync(join(d, "nebula.json"), JSON.stringify({ id: "fx.demo", version: "1.0.0", engines: { nebula: "*" }, web: { entry: "web/index.js" } }));
  writeFileSync(join(d, "web", "index.js"), code);
  return d;
}

test("the wrapper fails a bundle with eval and passes a clean one, and writes SARIF", () => {
  const bad = fixture('export default { run(x) { return eval(x) } }'), good = fixture("export default {}"), out = mkdtempSync(join(tmpdir(), "secscan-out-"));
  try {
    assert.equal(main(["--only", "ext", "--ext", bad]), 1);
    assert.equal(main(["--only", "ext", "--ext", good]), 0);
    assert.equal(main(["--only", "ext", "--ext", bad, "--fail-on", "critical"]), 0, "threshold is honoured");
    assert.equal(main(["--only", "ext", "--ext", bad, "--format", "sarif", "--out-dir", out]), 1);
    const name = bad.split("/").pop();
    const sarif = JSON.parse(readFileSync(join(out, `ext-${name}.sarif`), "utf8"));
    assert.equal(sarif.version, "2.1.0");
    assert.ok(sarif.runs[0].results.some((r) => r.ruleId === "JS-EVAL" && r.level === "error"));
  } finally { for (const d of [bad, good, out]) rmSync(d, { recursive: true, force: true }); }
});

test("the repository and its extensions have no active finding at high or above", () => {
  assert.equal(main(["--only", "repo"]), 0, "run `node scripts/security-scan.mjs --only repo` to see the findings; fix them or add a justified entry to security/scan-allowlist.json");
  assert.equal(main(["--only", "ext"]), 0, "run `node scripts/security-scan.mjs --only ext` (build the extensions first)");
});
