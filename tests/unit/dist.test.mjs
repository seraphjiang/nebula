// DIST-1: the list of extensions that ship, the SBOM script and the workflow shape of the three distributions.
import test from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { list, problems } from "../../scripts/dist/extensions.mjs";

const root = new URL("../..", import.meta.url).pathname;

test("every extension directory is classified once, as shipped or skipped with a reason", () => {
  assert.deepEqual(problems(), []);
  for (const d of list.ship) assert.ok(existsSync(join(root, "extensions", d, "nebula.json")), d);
  assert.ok(Object.keys(list.skip).length >= 1 && Object.values(list.skip).every((r) => r.length > 10));
});

test("the sbom script writes a valid SPDX document naming the extensions of a tree", () => {
  const dir = mkdtempSync(join(tmpdir(), "dist-sbom-"));
  writeFileSync(join(dir, "index.json"), JSON.stringify({ extensions: [{ id: "acme.a", versions: [{ version: "1.0.0", sha256: "a".repeat(64) }] }] }));
  const out = join(dir, "x.spdx.json");
  execFileSync("node", [join(root, "scripts/dist/sbom.mjs"), "--name", "nebula-extensions", "--version", "1.2.3", "--out", out, "--tree", dir], { encoding: "utf8" });
  const doc = JSON.parse(readFileSync(out, "utf8"));
  assert.equal(doc.spdxVersion, "SPDX-2.3");
  assert.ok(doc.packages.some((p) => p.name === "acme.a" && p.versionInfo === "1.0.0" && p.checksums[0].checksumValue === "a".repeat(64)));
  assert.ok(doc.relationships.some((r) => r.relationshipType === "DESCRIBES"));
});

test("ci.yml: the build job uploads one artifact per distribution, the release job signs with the secret and publishes every file", () => {
  const wf = readFileSync(join(root, ".github/workflows/ci.yml"), "utf8");
  for (const name of ["dist-core", "dist-allinone", "dist-center"]) assert.ok(wf.includes(`name: ${name}`), name);
  const build = wf.slice(wf.indexOf("\n  build:"), wf.indexOf("\n  docker:"));
  assert.ok(!build.includes("NEBULA_RELEASE_SIGNING_KEY") && !build.includes("secrets."), "the build job never reads a secret");
  const release = wf.slice(wf.indexOf("\n  release:"));
  assert.ok(release.includes("secrets.NEBULA_RELEASE_SIGNING_KEY") && release.includes("RELEASE=1"));
  for (const f of ["nebula-core-*", "nebula-allinone-*", "nebula-extensions-*.tgz", "nebula-extensions.pub", "nebula-core.spdx.json", "nebula-allinone.spdx.json", "nebula-extensions.spdx.json", "SHA256SUMS"]) {
    assert.ok(release.includes(`dist/${f}`), `release attaches ${f}`);
  }
  assert.equal((wf.match(/secrets\.NEBULA_RELEASE_SIGNING_KEY/g) || []).length, 2, "the secret is read twice, both in the release job");
  assert.ok(!/echo[^\n]*NEBULA_RELEASE_SIGNING_KEY/.test(wf.replace(/echo "the repository secret NEBULA_RELEASE_SIGNING_KEY[^"]*"/, "")), "the key is never echoed");
});
