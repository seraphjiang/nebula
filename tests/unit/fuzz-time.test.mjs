// R77-02: FUZZ_TIME in minutes or hours must give a matching wall clock cap, and importing scripts/fuzz.mjs must not start a fuzz run.
import test from "node:test";
import assert from "node:assert/strict";
import { fuzzSeconds, capMs, TARGETS, MAX_SECONDS } from "../../scripts/fuzz.mjs";

test("FUZZ_TIME parsing and the cap", () => {
  assert.equal(fuzzSeconds("10s"), 10);
  assert.equal(fuzzSeconds("10m"), 600);
  assert.equal(fuzzSeconds("1h30m"), 5400);
  for (const bad of ["", "10", "5000x", "10 m", "-1s", "abc", "1d"]) assert.equal(fuzzSeconds(bad), null, bad);
  assert.equal(capMs(600), 720_000); // 10m fuzz is not killed at 130 s
  assert.equal(capMs(10 ** 9), (MAX_SECONDS + 120) * 1000);
  assert.ok(TARGETS.length >= 2); // reaching here means the import did not run the fuzz
});
