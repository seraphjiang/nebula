import test from "node:test";
import assert from "node:assert/strict";
import { next, problems, readVersion } from "../../scripts/version.mjs";

test("next: patch, minor, major and an explicit x.y.z", () => {
  assert.equal(next("1.2.3", "patch"), "1.2.4");
  assert.equal(next("1.2.3", "minor"), "1.3.0");
  assert.equal(next("1.2.3", "major"), "2.0.0");
  assert.equal(next("1.2.3", "2.0.1"), "2.0.1");
});
test("next: refuses anything that is not x.y.z", () => {
  assert.throws(() => next("1.2.3", "banana"));
  assert.throws(() => next("1.2", "patch"));
});
test("VERSION, package.json and the OpenAPI version agree", () => {
  assert.match(readVersion(), /^\d+\.\d+\.\d+$/);
  assert.deepEqual(problems(), []);
});
