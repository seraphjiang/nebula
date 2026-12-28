// X25.72 (P8-03): scattered letters of a long description never outrank or equal a whole-word match on a title.
import { test } from "node:test";
import assert from "node:assert/strict";
import { fuzzy } from "../src/palette";

test("'sign out' does not match scattered letters of a long description", () => {
  assert.equal(fuzzy("sign out", "Set the time range (shared with other pages while linked), for example now-15m to now"), null);
  assert.equal(fuzzy("sign out", "Start the open migration with the given settings"), null);
});
test("a title match ranks above any scattered match", () => {
  const title = fuzzy("sign out", "Sign out")!, scattered = fuzzy("sgo", "Set the go of it")!;
  assert.ok(title.score >= 1000 && scattered.score < 900);
  assert.ok(fuzzy("dsh", "Dashboards") !== null, "close subsequence still matches");
});
