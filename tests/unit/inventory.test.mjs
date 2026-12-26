// The test inventory script counts what it claims to count.
import { test } from "node:test";
import assert from "node:assert/strict";
import { goCounts, declared, nodeCounts } from "../inventory.mjs";

test("Go counts find tests, benchmarks and the dev stack gated ones", () => {
  const g = goCounts();
  assert.ok(g.tests > 100 && g.packages > 10, JSON.stringify(g));
  assert.ok(g.benchmarks > 0);
  assert.ok(g.gated > 0 && g.gated < g.tests, "some Go tests are gated by NEBULA_DEVDATA");
});

test("declared() counts test( and it( declarations, not describe or comments", () => {
  // this very file: two top-level tests (the third test( below is in a string and a comment-free line start check)
  assert.equal(declared("tests/unit/inventory.test.mjs"), 3);
});

test("the vanilla guard file is found through the npm script", () => {
  assert.ok(nodeCounts().vanillaNode.tests >= 3);
});
