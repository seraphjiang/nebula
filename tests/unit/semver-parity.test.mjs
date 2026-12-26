// The Go matcher (core/server/semver) and the TypeScript twin (packages/sdk/src/semver.ts) share one case table.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { build } from "esbuild";

const cases = JSON.parse(readFileSync(new URL("./fixtures/semver-cases.json", import.meta.url), "utf8"));
const out = await build({ entryPoints: [new URL("../../packages/sdk/src/semver.ts", import.meta.url).pathname], bundle: true, format: "esm", write: false });
const url = "data:text/javascript;base64," + Buffer.from(out.outputFiles[0].text).toString("base64");
const sv = await import(url);

test("satisfies table", () => {
  for (const [v, r, want] of cases.satisfies) assert.equal(sv.satisfies(v, r), want, `${v} satisfies ${r}`);
});
test("compare table", () => {
  for (const [a, b, want] of cases.compare) assert.equal(sv.compareStrings(a, b), want, `${a} vs ${b}`);
});
test("malformed input throws", () => {
  for (const v of cases.badVersions) assert.throws(() => sv.parseVersion(v), undefined, v);
  for (const r of cases.badRanges) assert.throws(() => sv.parseRange(r), undefined, r);
});
