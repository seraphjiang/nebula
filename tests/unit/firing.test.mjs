// X25.p14-1: Home and the nav badge never say "No alerts are firing" when nothing is being checked.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "firing-")), "firing.mjs");
await build({ entryPoints: [join(root, "shell/firing.ts")], outfile: out, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const F = await import(pathToFileURL(out).href);
// R102-01: one aggregate read; `calls` records every path so a test can assert there is no per-rule fan-out
const mk = (groups, firing = [], extra = {}, calls = []) => async (p) => { calls.push(p); if (p === "/v1/alerting/groups") return { items: groups }; if (p.startsWith("/v1/alerting/instances")) { if (extra.fail) throw Object.assign(new Error(extra.fail), { status: 502 }); return { items: firing.map((r) => ({ rule: r, fingerprint: "f", state: "firing" })), truncated: !!extra.truncated }; } throw new Error("unexpected " + p); };
const ok = { id: "g1", state: "active", hash: "h", approvedHash: "h", rules: ["r1"], schedule: { state: "scheduled" } };
test("an unapproved group is not an all-clear", async () => {
  const s = await F.alertState(mk([{ id: "g", state: "pending_review", hash: "h", rules: ["r"] }], []));
  assert.deepEqual([s.waiting, s.checked, s.firing], [1, 0, 0]);
  const l = F.alertLine(s); assert.match(l.text, /^Nothing is being checked yet: 1 group waits for approval$/); assert.equal(l.link, "approvals"); assert.equal(l.tone, "warning");
});
test("the all-clear is said only when every group is scheduled", async () => {
  assert.equal(F.alertLine(await F.alertState(mk([ok], []))).text, "No alerts are firing");
  const l = F.alertLine(await F.alertState(mk([ok, { ...ok, id: "g2", schedule: { state: "not_scheduled" } }], [])));
  assert.match(l.text, /^No alerts are firing in what is checked; 1 group paused or without a job$/);
  assert.match(F.alertLine(await F.alertState(mk([ok, { id: "g3", state: "pending_review", hash: "h2" }], []))).text, /1 group waits for approval/);
  assert.match(F.alertLine(await F.alertState(mk([]))).text, /no alert group yet/);
  assert.match(F.alertLine(await F.alertState(mk([{ ...ok, state: "paused" }]))).text, /paused or have no job/);
});
test("firing is said first, with what is not checked", async () => {
  const s = await F.alertState(mk([ok, { id: "g3", state: "pending_review", hash: "h2" }], ["r1"]));
  assert.match(F.alertLine(s).text, /^1 alert is firing; 1 group waits for approval$/);
});
test("no answer shows nothing", async () => { assert.equal(await F.alertState(async () => { throw new Error("403"); }), null); });

test("R102-01: one request for what is firing, never one per rule", async () => {
  const calls = [];
  await F.alertState(mk([ok], ["r1"], {}, calls));
  assert.deepEqual(calls.sort(), ["/v1/alerting/groups", "/v1/alerting/instances?state=firing"]);
});
test("R101-05 and R102-01: a truncated or failed read is never an all-clear", async () => {
  const cut = F.alertLine(await F.alertState(mk([ok], [], { truncated: true })));
  assert.equal(cut.tone, "warning"); assert.match(cut.text, /^Not all firing alerts could be listed$/);
  const bad = F.alertLine(await F.alertState(mk([ok], [], { fail: "the data source is down." })));
  assert.equal(bad.tone, "warning"); assert.match(bad.text, /^Could not check what is firing: the data source is down$/);
  const part = F.alertLine(await F.alertState(mk([ok], ["r1"], { truncated: true })));
  assert.equal(part.tone, "danger"); assert.match(part.text, /^At least 1 alert is firing; the list was cut short/);
  const s = await F.alertState(mk([ok], ["r0"]));
  assert.equal(s.truncated, false); assert.equal(s.failed, false); assert.equal(F.alertLine(await F.alertState(mk([ok]))).tone, "ok");
});
