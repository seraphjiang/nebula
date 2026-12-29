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
const mk = (groups, rules = [], inst = {}) => async (p) => { if (p === "/v1/alerting/groups") return { items: groups }; if (p === "/v1/alerting/rules") return { items: rules }; const m = /rules\/([^/]+)\/instances/.exec(p); return { items: inst[m[1]] ?? [] }; };
const ok = { id: "g1", state: "active", hash: "h", approvedHash: "h", rules: ["r1"], schedule: { state: "scheduled" } };
test("an unapproved group is not an all-clear", async () => {
  const s = await F.alertState(mk([{ id: "g", state: "pending_review", hash: "h", rules: ["r"] }], [{ id: "r" }]));
  assert.deepEqual([s.waiting, s.checked, s.firing], [1, 0, 0]);
  const l = F.alertLine(s); assert.match(l.text, /^Nothing is being checked yet: 1 group waits for approval$/); assert.equal(l.link, "approvals"); assert.equal(l.tone, "warning");
});
test("the all-clear is said only when every group is scheduled", async () => {
  assert.equal(F.alertLine(await F.alertState(mk([ok], [{ id: "r1" }]))).text, "No alerts are firing");
  const l = F.alertLine(await F.alertState(mk([ok, { ...ok, id: "g2", schedule: { state: "not_scheduled" } }], [{ id: "r1" }])));
  assert.match(l.text, /^No alerts are firing in what is checked; 1 group paused or without a job$/);
  assert.match(F.alertLine(await F.alertState(mk([ok, { id: "g3", state: "pending_review", hash: "h2" }], [{ id: "r1" }]))).text, /1 group waits for approval/);
  assert.match(F.alertLine(await F.alertState(mk([]))).text, /no alert group yet/);
  assert.match(F.alertLine(await F.alertState(mk([{ ...ok, state: "paused" }]))).text, /paused or have no job/);
});
test("firing is said first, with what is not checked", async () => {
  const s = await F.alertState(mk([ok, { id: "g3", state: "pending_review", hash: "h2" }], [{ id: "r1" }], { r1: [{ state: "firing" }, { state: "pending" }] }));
  assert.match(F.alertLine(s).text, /^1 alert is firing; 1 group waits for approval$/);
});
test("no answer shows nothing", async () => { assert.equal(await F.alertState(async () => { throw new Error("403"); }), null); });

test("R101-05: more rules than are asked, or a list that fails, is never an all-clear", async () => {
  const rules = Array.from({ length: 150 }, (_, i) => ({ id: "r" + i }));
  const many = F.alertLine(await F.alertState(mk([ok], rules)));
  assert.equal(many.tone, "warning"); assert.match(many.text, /^No alerts are firing in the first \d+ of 150 rules$/);
  const few = await F.alertState(mk([ok], rules.slice(0, 5)));
  assert.equal(F.alertLine(few).tone, "ok");
  const failing = (g) => async (p) => { if (/instances/.test(p)) throw Object.assign(new Error("the data source is down"), { status: 502 }); return mk([ok], [{ id: "r1" }, { id: "r2" }])(p); };
  const bad = F.alertLine(await F.alertState(failing()));
  assert.equal(bad.tone, "warning"); assert.match(bad.text, /^Could not check what is firing: the data source is down$/);
  // something firing, and part not read: "at least"
  const part = async (p) => { if (/r2\/instances/.test(p)) throw new Error("boom"); if (/r1\/instances/.test(p)) return { items: [{ state: "firing" }] }; return mk([ok], [{ id: "r1" }, { id: "r2" }])(p); };
  const l = F.alertLine(await F.alertState(part));
  assert.equal(l.tone, "danger"); assert.match(l.text, /^At least 1 alert is firing; some rules could not be read/);
  const s = await F.alertState(mk([ok], rules.slice(0, 3), { r0: [{ state: "firing" }] }));
  assert.equal(s.partial, 0); assert.equal(s.failed, 0);
});
