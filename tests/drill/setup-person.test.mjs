// X25.p16-4: the setup-person drill on the real binary, test mode OFF, a first administrator with only `admin`. It fails if the admin-only path of a real server breaks
// (the job that is created "Needs approval", an identity that cannot query, a lost author right, a refusal that is not explained).
import { test } from "node:test";
import assert from "node:assert/strict";
import { runSetupPerson } from "../../scripts/drill/setup-person.mjs";

test("a first administrator with only admin gets an alert checked on a real server (level open)", async () => {
  const r = await runSetupPerson({ level: "open" });
  assert.equal(r.outcome, "checked");
  assert.deepEqual(r.roles, ["admin"]);
  assert.equal(r.jobState, "active");
  assert.ok(r.instanceStates.includes("firing"));
  assert.ok(r.steps.length >= 14 && r.steps.every((s) => s.ok), JSON.stringify(r.steps.filter((s) => !s.ok)));
});

test("at the default level (standard) the same person is told up front why nothing can be approved yet", async () => {
  const r = await runSetupPerson({ level: "standard" });
  assert.equal(r.outcome, "refused-up-front");
  assert.ok(r.steps.at(-1).ok && /step_up_required/.test(r.steps.at(-1).note));
});
