// Unit tests of the Jobs extension (X35.4b): plain words for states and reasons, schedules as sentences, the needs-a-person queue, the pause form
// check, the workflow run link, the API wrapper (paths, idempotency, hash of the approved version) and source and manifest rules.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "jobs-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] });
  return import(pathToFileURL(outfile).href);
};
const M = await load("extensions/jobs/web/src/model.ts", "model");
const S = await load("extensions/jobs/web/src/store.ts", "store");

test("every state has a plain label and unknown ones are still readable", () => {
  for (const s of ["active", "paused", "pending_review", "expired", "disabled"]) assert.ok(M.jobState(s).label && !M.jobState(s).label.includes("_"));
  for (const s of ["queued", "running", "succeeded", "failed", "denied", "skipped", "timed_out", "cancelled", "missed"]) assert.ok(M.runState(s).label && !M.runState(s).label.includes("_"));
  assert.equal(M.jobState("odd_state").label, "odd state");
  assert.equal(M.jobState(undefined).label, "Unknown");
});

test("reasons are sentences a person can act on, never a bare code", () => {
  for (const c of ["binding_not_approved", "binding_changed", "level_raised", "kind_missing", "timeout", "executor_lost", "workflow_changed", "delegation_invalid"]) assert.match(M.reasonText(c), /^[A-Z].*\.$/, c);
  assert.equal(M.reasonText(""), "");
  assert.match(M.reasonText("workflow_cancelled"), /cancelled/);
  assert.match(M.reasonText("something_new"), /^Something new\.$/);
});

test("schedules read as sentences", () => {
  assert.equal(M.scheduleText({ type: "interval", everySec: 3600 }), "Every hour");
  assert.equal(M.scheduleText({ type: "interval", everySec: 900 }), "Every 15 minutes");
  assert.match(M.scheduleText({ type: "cron", expr: "30 9 * * *", tz: "UTC" }), /09:30/);
  assert.equal(M.schedulesText({ schedules: [] }), "No schedule");
});

test("time limits and the stopped-by-shutdown reason read plainly", () => {
  assert.equal(M.limitText(30000), "30 s");
  assert.equal(M.limitText(1830000), "31 min");
  assert.equal(M.limitText(9000000), "2 h 30 min");
  assert.equal(M.limitText(0), "");
  assert.match(M.reasonText("server_stopped"), /not started again/);
});

test("time words", () => {
  const now = Date.parse("2026-12-28T10:00:00Z");
  assert.equal(M.until("2026-12-28T10:00:20Z", now), "in under a minute");
  assert.equal(M.until("2026-12-28T10:05:00Z", now), "in 5 min");
  assert.equal(M.until("2026-12-28T13:00:00Z", now), "in 3 h");
  assert.equal(M.until("2026-12-29T10:00:00Z", now), "tomorrow");
  assert.equal(M.until("", now), "");
  assert.equal(M.stamp("2026-12-28T10:05:59Z"), "2026-12-28 10:05 UTC");
  assert.equal(M.took({ startedAt: "2026-12-28T10:00:00Z", finishedAt: "2026-12-28T10:01:05Z" }), "1 min 5 s");
  assert.equal(M.took({ startedAt: "2026-12-28T10:00:00Z" }), "");
});

test("P11-03: the zero time is never printed; a manual run shows when it started; no expiry reads as none", () => {
  const zero = "0001-01-01T00:00:00Z";
  assert.equal(M.stamp(zero), "");
  assert.equal(M.isSet(zero), false);
  assert.equal(M.until(zero), "");
  assert.equal(M.runWhen({ scheduledFor: zero, startedAt: "2026-12-28T10:05:59Z", createdAt: "2026-12-28T10:05:00Z" }), "2026-12-28 10:05 UTC");
  assert.equal(M.runWhen({ scheduledFor: zero, createdAt: "2026-12-28T10:05:00Z" }), "2026-12-28 10:05 UTC");
  assert.equal(M.runWhen({ scheduledFor: zero }), "");
});

test("P11-08: a heartbeat runs as nothing, not as a person who approved it", () => {
  assert.match(M.runsAs({ kind: "heartbeat" }), /Nothing/);
  assert.equal(M.runsAs({ kind: "workflow.run" }), "The person who approved it");
  assert.equal(M.runsAs({ kind: "workflow.run" }, true), "The person who approves it");
  assert.equal(M.runsAs({ kind: "workflow.run", identity: { type: "service", id: "si_x" } }), "A service identity", "X25.p14-3: a raw si_ id is never shown");
  assert.equal(M.runsAs({ kind: "workflow.run", identity: { type: "service", id: "si_x" } }, false, "alert-eval"), "service alert-eval");
});

test("the needs-a-person queue lists what will not run by itself, and only that", () => {
  const jobs = [
    { id: "a", name: "A", state: "active", kind: "heartbeat" },
    { id: "b", name: "B", state: "pending_review", stateReason: "binding_not_approved" },
    { id: "c", name: "C", state: "pending_review", stateReason: "binding_changed" },
    { id: "d", name: "D", state: "expired" },
    { id: "e", name: "E", state: "paused", stateReason: "kind_missing" },
    { id: "f", name: "F", state: "paused", stateReason: "user" },
    { id: "g", name: "G", state: "active", notScheduled: true },
  ];
  const q = M.attention(jobs);
  assert.deepEqual(q.map((x) => x.job.id), ["b", "c", "d", "e", "g"]);
  assert.equal(q[0].action, "approve");
  assert.equal(q[1].action, "open", "a changed job is looked at before it is approved again");
  assert.ok(q.every((x) => x.why.length > 10));
});

test("the pause form needs a reason and a sane time", () => {
  assert.equal(M.checkPause("  ", 24, 720).field, "reason");
  assert.equal(M.checkPause("x".repeat(201), 24, 720).field, "reason");
  assert.equal(M.checkPause("deploy freeze", 0, 720).field, "until");
  assert.match(M.checkPause("deploy freeze", 800, 720).error, /30 days/);
  assert.deepEqual(M.checkPause("deploy freeze", 24, 720), {});
  assert.deepEqual(M.PAUSE_PRESETS.map((p) => p.hours), [1, 24, 168]);
});

test("a workflow job run links to its workflow run, and nothing else becomes a link", () => {
  const r = { resultSummary: JSON.stringify({ workflowRun: "r 1", workflow: "nightly/x" }) };
  assert.equal(M.workflowRunPath(M.workflowRunOf(r)), "/workflows/nightly%2Fx/runs/r%201");
  assert.equal(M.workflowRunOf({ resultSummary: "not json" }), null);
  assert.equal(M.workflowRunOf({ resultSummary: JSON.stringify({ workflowRun: 5, workflow: "x" }) }), null);
  assert.equal(M.workflowRunOf({}), null);
});

test("server refusals become plain sentences without paths or codes", () => {
  assert.match(M.said({ code: "session_required", status: 403 }).text, /signed-in person/);
  assert.match(M.said({ code: "step_up_required", status: 403 }).text, /confirm your identity again/);
  assert.match(M.said({ code: "version_conflict", status: 409 }).text, /changed this job after you opened it/);
  assert.doesNotMatch(M.said({ message: "GET /v1/jobs {x}", status: 500 }).text, /\/v1\//);
});

const fakeCtx = (answer) => {
  const calls = [];
  return { calls, ctx: { api: { fetch: async (path, init = {}) => { calls.push({ path, method: init.method ?? "GET", headers: init.headers ?? {}, body: init.body }); const a = answer(path, init.method ?? "GET") ?? { status: 200, body: {} }; return { ok: a.status < 400, status: a.status, json: async () => a.body ?? {} }; } } } };
};

test("the API wrapper: paths, idempotency keys, the hash of what was shown, encoded ids", async () => {
  const { ctx, calls } = fakeCtx(() => ({ status: 200, body: { items: [{ id: "j" }], health: { state: "degraded" }, nextCursor: "c2" } }));
  const api = S.createApi(ctx);
  const l = await api.list();
  assert.equal(l.health.state, "degraded");
  await api.get("a/b");
  const r = await api.runs("a/b", "c 1");
  assert.equal(r.nextCursor, "c2");
  await api.runNow("a/b");
  await api.cancel("run:1");
  await api.pause("j", "2027-01-01T00:00:00Z", "freeze");
  await api.resume("j");
  await api.approve("j", "h123");
  assert.equal(calls[1].path, "/v1/jobs/a%2Fb");
  assert.equal(calls[2].path, "/v1/jobs/a%2Fb/runs?limit=25&cursor=c%201");
  assert.equal(calls[3].path, "/v1/jobs/a%2Fb/runs");
  assert.equal(calls[3].method, "POST");
  assert.equal(calls[4].path, "/v1/job-runs/run%3A1/cancel");
  assert.deepEqual(JSON.parse(calls[5].body), { until: "2027-01-01T00:00:00Z", reason: "freeze" });
  assert.deepEqual(JSON.parse(calls[7].body), { hash: "h123" });
  assert.ok(!calls[0].headers["Idempotency-Key"]);
  for (const c of calls.slice(3)) assert.ok(c.headers["Idempotency-Key"], c.method + " " + c.path);
});

test("the link page of a delivered report: metadata call, file sentence, download through ctx.api", async () => {
  assert.equal(M.reportFileText({ rows: 1204, bytes: 38912, format: "csv" }), "1,204 rows, 38 KB, CSV");
  assert.equal(M.reportFileText({ rows: 1, bytes: 12, format: "json", truncated: true }), "1 row, 12 bytes, JSON, cut at the size limit");
  const { ctx, calls } = fakeCtx(() => ({ status: 200, body: { reportName: "R", artifact: {} } }));
  const api = S.createApi(ctx);
  await api.reportRun("r_a/b");
  assert.equal(calls[0].path, "/v1/report-runs/r_a%2Fb");
  assert.equal(calls[0].method, "GET");
  const bad = fakeCtx(() => ({ status: 404, body: { error: { code: "not_found", message: "no such report" } } }));
  await assert.rejects(() => S.createApi(bad.ctx).downloadReport("r_1"), (e) => e.status === 404);
  assert.equal(bad.calls[0].path, "/v1/report-runs/r_1/artifact");
});

test("an error body becomes an Error with status and code", async () => {
  const { ctx } = fakeCtx(() => ({ status: 409, body: { error: { code: "version_conflict", message: "changed" } } }));
  await assert.rejects(() => S.createApi(ctx).approve("j", "h"), (e) => e.status === 409 && e.code === "version_conflict");
});

test("source and manifest rules", () => {
  const src = join(root, "extensions/jobs/web/src");
  for (const f of readdirSync(src)) {
    const t = readFileSync(join(src, f), "utf8");
    assert.doesNotMatch(t, /innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|\beval\(|new Function/, f);
    assert.doesNotMatch(t, /(^|[^.\w])fetch\(/, f + " calls the network only through ctx.api.fetch");
    assert.doesNotMatch(t, /localStorage|sessionStorage|document\.cookie/, f);
  }
  const m = JSON.parse(readFileSync(join(root, "extensions/jobs/nebula.json"), "utf8"));
  assert.equal(m.id, "nebula.jobs");
  assert.equal(m.contributes.nav[0].route, "/jobs");
  assert.deepEqual(m.permissions, ["help:viewer"]);
  const help = readFileSync(join(root, "extensions/jobs/web/help/jobs.md"), "utf8");
  for (const s of m.contributes.help[0].sections) assert.ok(help.includes(`{#${s.id}}`), "help has section " + s.id);
});
