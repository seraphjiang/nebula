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
const mk = (groups, firing = [], extra = {}, calls = []) => async (p) => { calls.push(p); if (p === "/v1/alerting/groups") return { items: groups }; if (p.startsWith("/v1/alerting/instances")) { if (extra.fail) throw Object.assign(new Error(extra.fail), { status: 502 }); return { items: firing.map((r) => ({ rule: r, fingerprint: "f", state: "firing" })), truncated: !!extra.truncated, unchecked: extra.unchecked ?? 0 }; } throw new Error("unexpected " + p); };
const ok = { id: "g1", state: "active", hash: "h", approvedHash: "h", rules: ["r1"], schedule: { state: "scheduled" } };
test("an unapproved group is not an all-clear", async () => {
  const s = await F.alertState(mk([{ id: "g", state: "pending_review", hash: "h", rules: ["r"] }], []));
  assert.deepEqual([s.waiting, s.checked, s.firing], [1, 0, 0]);
  const l = F.alertLine(s); assert.match(l.text, /^Not checked: this group waits for its first approval\. Approve it in Access\.$/); assert.equal(l.link, "approvals"); assert.equal(l.tone, "warning");
});
test("the all-clear is said only when every group is scheduled", async () => {
  assert.equal(F.alertLine(await F.alertState(mk([ok], []))).text, "No alerts are firing");
  const l = F.alertLine(await F.alertState(mk([ok, { ...ok, id: "g2", schedule: { state: "not_scheduled" } }], [])));
  assert.match(l.text, /^No alerts are firing in what is checked\. Not checked: no job runs this group\./);
  assert.match(F.alertLine(await F.alertState(mk([ok, { id: "g3", state: "pending_review", hash: "h2" }], []))).text, /waits for its first approval/);
  assert.match(F.alertLine(await F.alertState(mk([]))).text, /no alert group is shared with you yet/);
  assert.match(F.alertLine(await F.alertState(mk([])), true).text, /^Nothing is being checked yet: no alert group exists\. Create the first one in Alerting\.$/);
  assert.match(F.alertLine(await F.alertState(mk([{ ...ok, state: "paused" }]))).text, /^Paused: this group is not checked until the pause ends, and then it resumes by itself\.$/);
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

// X25.p15-2, p15-3: one answer for every group state. Home (shell/firing.ts) and the Alerting page (extensions/alerting model) agree on whether anything is checked,
// and neither says "No alerts are firing" / "the approved version keeps being checked" when it is not so.
const outM = join(mkdtempSync(join(tmpdir(), "alm-")), "model.mjs");
await build({ entryPoints: [join(root, "extensions/alerting/web/src/model.ts")], outfile: outM, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const M = await import(pathToFileURL(outM).href);
const base = { id: "ag_1", name: "G", interval: "1m", identity: "si", hash: "h", rules: ["ar_1"] };
const rule = { id: "ar_1", group: "ag_1", name: "R", state: "active" };
const MATRIX = [
  // name, group, instances, checks (anything is checked), keepsRunning (the banner may say the approved version keeps running)
  ["never approved", { state: "pending_review" }, [], false, false],
  ["in review after a bounce (same hash), job not scheduled", { state: "pending_review", approvedHash: "h" }, [], false, false],
  ["identity or interval changed (pending_review), the approved job is scheduled", { state: "pending_review", approvedHash: "old", schedule: { state: "scheduled" } }, [], true, true],
  ["pending_review and the job is waiting", { state: "pending_review", approvedHash: "old", schedule: { state: "waiting", reason: "The job waits for approval." } }, [], false, false],
  ["a rule edit leaves the group active but the job waits", { state: "active", approvedHash: "old", schedule: { state: "waiting" } }, [], false, false],
  ["a rule edit leaves the group active but the job is paused", { state: "active", approvedHash: "old", schedule: { state: "paused" } }, [], false, false],
  ["a change waits, the approved version runs", { state: "active", approvedHash: "old", schedule: { state: "scheduled" } }, [], true, true],
  ["approved and running", { state: "active", approvedHash: "h", schedule: { state: "scheduled" } }, [], true, false],
  ["could not check", { state: "active", approvedHash: "h", schedule: { state: "scheduled" } }, [{ rule: "ar_1", state: "error" }], false, false],
  ["a change waits and the rule could not be checked", { state: "active", approvedHash: "old", schedule: { state: "scheduled" } }, [{ rule: "ar_1", state: "error" }], false, false],
  ["paused", { state: "paused", approvedHash: "h" }, [], false, false],
  ["job paused", { state: "active", approvedHash: "h", schedule: { state: "paused" } }, [], false, false],
  ["ended", { state: "active", approvedHash: "h", schedule: { state: "not_scheduled", reason: "its job was ended" } }, [], false, false],
  ["replaced", { state: "active", approvedHash: "h", schedule: { state: "not_scheduled", reason: "a newer job replaced it" } }, [], false, false],
  ["denied", { state: "denied", approvedHash: "h" }, [], false, false],
];
for (const [name, g, inst, checks, keeps] of MATRIX) {
  test(`X25.p15-2/3 matrix: ${name}`, async () => {
    const group = { ...base, ...g };
    const cov = M.coverage([group], [rule], inst);
    assert.equal(cov.checked > 0, checks, "the page's idea of what is checked");
    assert.equal(M.keepsRunning([group].filter(M.needsApproval), cov.failingGroups), keeps, "keeps running");
    assert.equal(cov.kind === "ok", checks && !M.needsApproval(group), "the page says all is well only when it is");
    if (!checks) assert.ok(cov.kind !== "ok" && cov.kind !== "partial");
    // Home reads the aggregate answer, which counts the rules whose check failed (X25.p15-11)
    const failedRules = inst.filter((i) => i.state === "error").length;
    // Home: groups with `rules` listed; the same group, nothing firing
    const home = await F.alertState(mk([group], [], { unchecked: failedRules }));
    const line = F.alertLine(home);
    if (failedRules) { assert.notEqual(line.tone, "ok", "Home gives no all-clear for a rule that could not be checked"); assert.notEqual(line.text, "No alerts are firing"); assert.equal(home.unchecked, failedRules); return; }
    if (!checks || M.needsApproval(group)) { assert.notEqual(line.text, "No alerts are firing", "Home gives no all-clear"); assert.notEqual(line.tone, "ok"); }
    else assert.equal(line.text, "No alerts are firing");
    assert.equal(home.checked > 0, checks, "Home agrees with the page about what is checked");
    assert.equal(/keeps being checked/.test(line.text), keeps, "Home says the approved version keeps being checked only when it is true");
  });
}

// X25.p15-5, p15-9: sentences a person can read.
const outD = join(mkdtempSync(join(tmpdir(), "deps-")), "plain.mjs");
await build({ entryPoints: [join(root, "extensions/_shared/src/plain.ts")], outfile: outD, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
test("X25.p15-9: a rejected query never prints an empty field (': :')", async () => {
  const P = await import(pathToFileURL(outD).href);
  const t = P.humanError(new Error("bad_request: opensearch: : fake: unsupported PPL command")).summary;
  assert.ok(!/:\s*:/.test(t), t);
  assert.match(t, /^The data source did not accept this query: .*unsupported PPL command$/);
});
const outT = join(mkdtempSync(join(tmpdir(), "pt-")), "pt.mjs");
await build({ entryPoints: [join(root, "shell/views/problem-text.ts")], outfile: outT, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
test("X25.p15-5: an install problem has complete sentences and no operation name", async () => {
  const { problemText } = await import(pathToFileURL(outT).href);
  const t = problemText({ message: "acme.latency-pack is not in any registry", hint: "Use searchStore to find installable extensions." });
  assert.equal(t, "acme.latency-pack is not in any registry. Search the Store to find installable extensions.");
  assert.ok(!/searchStore|[a-z]+[A-Z]\w+\(?/.test(problemText({ message: "No.", hint: "Call getFooBar first" })), "another operation id drops the hint");
  assert.equal(problemText({}), "This extension cannot be installed.");
});

test("X25.p15-11: a rule that could not be checked is never an all-clear, with or without firing alerts", async () => {
  const quiet = F.alertLine(await F.alertState(mk([ok], [], { unchecked: 2 })));
  assert.equal(quiet.tone, "warning"); assert.match(quiet.text, /^2 rules could not be checked/);
  const loud = F.alertLine(await F.alertState(mk([ok], ["r1"], { unchecked: 1 })));
  assert.equal(loud.tone, "danger"); assert.match(loud.text, /^1 alert is firing; 1 rule could not be checked$/);
  assert.equal(F.alertLine(await F.alertState(mk([ok], [], { unchecked: 0 }))).text, "No alerts are firing");
});

// X25.p16-2: every group state, every screen. One sentence per state: the Rules row, Home, the Jobs list and the approval answer read it from the same table.
const outG = join(mkdtempSync(join(tmpdir(), "gs-")), "gs.mjs");
await build({ entryPoints: [join(root, "extensions/_shared/src/group-state.ts")], outfile: outG, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const outJ = join(mkdtempSync(join(tmpdir(), "jm-")), "jm.mjs");
await build({ entryPoints: [join(root, "extensions/jobs/web/src/model.ts")], outfile: outJ, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const outA = join(mkdtempSync(join(tmpdir(), "am-")), "am.mjs");
await build({ entryPoints: [join(root, "extensions/access/web/src/approvals-model.ts")], outfile: outA, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const STATES = {
  never: { state: "pending_review" },
  review: { state: "pending_review", approvedHash: "h", schedule: { state: "not_scheduled", reason: "No job runs it." } },
  changed: { state: "active", approvedHash: "old", schedule: { state: "scheduled" } },
  running: { state: "active", approvedHash: "h", schedule: { state: "scheduled" } },
  jobwaits: { state: "active", approvedHash: "h", schedule: { state: "waiting" } },
  jobpaused: { state: "active", approvedHash: "h", schedule: { state: "paused" } },
  unscheduled: { state: "active", approvedHash: "h", schedule: { state: "not_scheduled", reason: "The evaluation job is disabled, so nothing checks the rules." } },
  unknown: { state: "active", approvedHash: "h", schedule: { state: "unknown" } },
  paused: { state: "paused", approvedHash: "h" },
  denied: { state: "denied" },
};
for (const [kind, st] of Object.entries(STATES)) {
  test(`X25.p16-2: ${kind} reads the same on Rules, Home, Jobs and the approval answer`, async () => {
    const G = await import(pathToFileURL(outG).href), J = await import(pathToFileURL(outJ).href), A = await import(pathToFileURL(outA).href);
    const group = { ...base, name: "Service health", ...st };
    assert.equal(G.groupKind(group), kind);
    const line = G.groupLine(group, "Service health");
    // Rules (and the Alerts banner, which prints this sentence for the group a job does not check)
    assert.equal(M.groupState(group.state, group.schedule, group, "Service health").text, line.text);
    // Home, one group, nothing firing: the same sentence, never the all-clear for a group that checks nothing
    const home = F.alertLine(await F.alertState(mk([{ ...group, rules: ["r1"] }])));
    if (line.checks && kind === "running") assert.equal(home.text, "No alerts are firing");
    else if (kind === "changed") assert.match(home.text, /^No alerts are firing in what is checked\. 1 group has changes waiting for approval; the approved version keeps being checked\.$/); // R117-03: a checked group is not a "not checked" line
    else assert.ok(home.text.includes(line.text), `Home: ${home.text}`);
    if (!line.checks) assert.equal(home.tone === "ok", false);
    // The Rules row offers Pause only while something checks the group
    assert.equal(M.groupChecks(group), line.checks);
    // Approval answer: "being checked" only when the server says the job is scheduled
    const said = A.approvedText({ ...group, id: "ag_1", hash: "h", interval: "1m", identity: "si", rules: [], approvedHash: "h", ...(kind === "running" || kind === "changed" ? { schedule: { state: "scheduled" } } : { schedule: st.schedule }) });
    if (["running", "changed"].includes(kind)) assert.match(said, /is approved and is being checked\.$/); else if (st.schedule) assert.ok(!/being checked/.test(said) && said.includes("Not checked") || kind === "unknown", said);
  });
}
test("X25.p16-2: the Jobs list says the same thing for an alert job that waits", async () => {
  const G = await import(pathToFileURL(outG).href), J = await import(pathToFileURL(outJ).href);
  const a = J.attention([{ id: "job_1", name: "Alert rules", kind: "alert.evaluate", state: "pending_review", hash: "h" }]);
  assert.equal(a[0].why, G.groupLine({ state: "active", schedule: { state: "waiting" } }, undefined, { onJobs: true }).text);
  assert.doesNotMatch(a[0].why, /Open Jobs/, "R117-04: the Jobs page does not send a person to the Jobs page");
  assert.equal(a[0].action, "approve");
});

test("X25.p16-9: a query rate refusal reads plainly, with no token or header", async () => {
  const P = await import(pathToFileURL(outD).href);
  const t = P.humanError(new Error("this token exceeded its query rate of 120 per minute. Retry after the time in the Retry-After header.")).summary;
  assert.ok(!/header|Retry-After/i.test(t));
  // R117-05: each cause its own words, the generic line only for what has no known cause
  const say = (m) => P.humanError(new Error(m)).summary;
  assert.match(say("this token exceeded its query rate of 120 per minute"), /^Too many queries from you in the last minute/);
  assert.match(say("this tenant exceeded its query rate of 600 per minute"), /^Too many queries from this workspace/);
  assert.match(say("this tenant exceeded its query cost budget of 9 units per minute"), /^This workspace used up its query budget/);
  assert.match(say("upstream_rate_limited: AWS throttled the request (ThrottlingException)"), /^The service behind this data source is limiting requests/);
  assert.match(say("Datadog rate limit hit"), /^The service behind this data source is limiting requests/);
  assert.match(say("mcp_busy: too many MCP requests from you in the last minute"), /^You sent too many MCP requests/);
  assert.match(say("mcp_busy: too many MCP calls are running for this workspace"), /^Too many MCP calls are running/);
  assert.equal(say("429 Too Many Requests"), "Too many requests. Wait a few seconds and try again.");
  assert.equal(new Set(["this token exceeded its query rate", "this tenant exceeded its query rate", "Datadog rate limit hit", "too many MCP requests from you", "429"].map(say)).size, 5, "five causes, five sentences");
});

// X25.p16-2 follow-up (the evaluator runs only the approved version while the group is approved and its job scheduled, core/server/alerting/eval.go):
// a waiting change says the approved version keeps being checked only then; every other state says nothing keeps running and carries the job's own reason.
test("X25.p16-2: 'keeps being checked' is said only for an approved group with a scheduled job; the job's reason is used when nothing runs", async () => {
  const outG = join(mkdtempSync(join(tmpdir(), "gst-")), "gs.mjs");
  await build({ entryPoints: [join(root, "extensions/_shared/src/group-state.ts")], outfile: outG, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  const S = await import(pathToFileURL(outG).href);
  const t = (g) => S.groupLine(g, "Checkout").text;
  assert.match(t({ state: "active", hash: "b", approvedHash: "a", schedule: { state: "scheduled" } }), /keeps being checked.*not checked until approved/);
  assert.match(t({ state: "pending_review", hash: "b", approvedHash: "a", schedule: { state: "scheduled" } }), /keeps being checked/);
  for (const g of [
    { state: "pending_review", hash: "b" },
    { state: "pending_review", hash: "b", approvedHash: "a", schedule: { state: "paused" } },
    { state: "active", hash: "b", approvedHash: "a", schedule: { state: "waiting" } },
    { state: "active", hash: "b", approvedHash: "a", schedule: { state: "not_scheduled", reason: "Its job ended." } },
  ]) assert.doesNotMatch(t(g), /keeps being checked|keeps running/, JSON.stringify(g));
  assert.match(t({ state: "active", hash: "a", approvedHash: "a", schedule: { state: "not_scheduled", reason: "Its job ended" } }), /Its job ended\./);
  assert.match(t({ state: "pending_review", hash: "a", schedule: { state: "not_scheduled", reason: "No job yet" } }), /No job yet\./);
});

// Reviewer pass 117 (R117-01 to R117-04): what no evidence says, what a waiting change is not, how a pause ends, where "Open Jobs" is offered.
test("R117-01/02/04: an approved group whose job cannot be seen, or has no schedule, is never running or 'not checked'", async () => {
  const G = await import(pathToFileURL(outG).href), A = await import(pathToFileURL(outA).href);
  const approved = { state: "active", hash: "h", approvedHash: "h" };
  for (const g of [{ ...approved }, { ...approved, schedule: {} }, { ...approved, schedule: { state: "unknown", reason: "you cannot read the job" } }, { state: "pending_review", hash: "b", approvedHash: "a", schedule: { state: "unknown" } }, { state: "pending_review", hash: "b", approvedHash: "a" }]) {
    assert.equal(G.groupKind(g), "unknown", JSON.stringify(g));
    const l = G.groupLine(g, "Checkout");
    assert.equal(l.text, "You cannot see whether Checkout is being checked.");
    assert.equal(l.checks, false); assert.doesNotMatch(l.text, /Not checked|permission|Running/);
  }
  assert.equal(G.groupLine({ ...approved, schedule: { state: "unknown" } }).text, "You cannot see whether this group is being checked.");
  // Home and the approval answer read the same sentence
  const home = F.alertLine(await F.alertState(mk([{ ...approved, id: "g1", name: "Checkout", rules: ["r1"], schedule: { state: "unknown" } }])));
  assert.ok(home.text.includes("You cannot see whether Checkout is being checked."), home.text);
  assert.notEqual(home.tone, "ok");
  assert.equal(A.approvedText({ id: "g", name: "Checkout", interval: "1m", identity: "si", rules: [], ...approved }), '"Checkout" is approved. You cannot see whether Checkout is being checked.');
  // the answer is used as it is: a group the server did not approve is not called approved
  assert.match(A.approvedText({ id: "g", name: "Checkout", interval: "1m", identity: "si", rules: [], state: "pending_review", hash: "h" }), /^"Checkout" was not approved\. Not checked: Checkout waits for its first approval/);
  assert.equal(A.approvedText({ id: "g", name: "Checkout", interval: "1m", identity: "si", rules: [], ...approved, schedule: { state: "scheduled" } }), '"Checkout" is approved and is being checked.');
  assert.match(A.approvedText({ id: "g", name: "Checkout", interval: "1m", identity: "si", rules: [], state: "active", hash: "b", approvedHash: "a", schedule: { state: "scheduled" } }), /^"Checkout" is approved\. Changes to Checkout wait for approval/);
});
test("R117-03: Home counts as 'not checked' only the groups nothing checks; a waiting change is a separate sentence", async () => {
  const changed = { id: "g2", name: "Changed", state: "active", hash: "b", approvedHash: "a", rules: ["r2"], schedule: { state: "scheduled" } };
  const never = { id: "g3", name: "New", state: "pending_review", hash: "h", rules: ["r3"] };
  const never2 = { id: "g4", name: "New two", state: "pending_review", hash: "h", rules: ["r4"] };
  const s = await F.alertState(mk([ok, changed, never]));
  assert.deepEqual(s.lines, ["Not checked: New waits for its first approval. Approve it in Access."]);
  const t = F.alertLine(s).text;
  assert.doesNotMatch(t, /more group/, t); assert.match(t, /New waits for its first approval/); assert.match(t, /1 group has changes waiting for approval; the approved version keeps being checked\./);
  const t2 = F.alertLine(await F.alertState(mk([ok, changed, never, never2]))).text;
  assert.match(t2, /1 more group is not checked either\./); assert.doesNotMatch(t2, /2 more/);
});
test("R117-04: a pause says when it ends and that it resumes by itself; the Jobs page does not send a person to Jobs", async () => {
  const G = await import(pathToFileURL(outG).href);
  const now = Date.parse("2026-12-29T10:00:00Z");
  assert.equal(G.groupLine({ state: "paused", pausedUntil: "2026-12-29T12:30:00Z" }, "Checkout", { now }).text, "Paused until 2026-12-29 12:30 UTC: Checkout is not checked until then, and then it resumes by itself.");
  assert.match(G.groupLine({ state: "paused" }, "Checkout").text, /until the pause ends, and then it resumes by itself/);
  assert.match(G.groupLine({ state: "paused", pausedUntil: "2026-12-29T09:00:00Z" }, "Checkout", { now }).text, /ended at 2026-12-29 09:00 UTC; it resumes by itself/);
  for (const sched of ["waiting", "paused"]) {
    const g = { state: "active", hash: "h", approvedHash: "h", schedule: { state: sched } };
    assert.match(G.groupLine(g).text, /Open Jobs|Jobs page/); assert.doesNotMatch(G.groupLine(g, undefined, { onJobs: true }).text, /Open Jobs|Jobs page/);
  }
});

// R119-03 (UI): the pause text a person typed is shown after Nebula's own sentence, as plain text, the same on every screen that prints a paused schedule.
test("R119-03: 'Reason given' follows the fixed sentence for a paused job on Rules, Home and the approval answer; text only, capped, absent when empty", async () => {
  const G = await import(pathToFileURL(outG).href), A = await import(pathToFileURL(outA).href);
  const typed = "Maintenance <b>window</b> until Friday";
  const group = { ...base, name: "Service health", state: "active", approvedHash: "h", rules: ["r1"], schedule: { state: "paused", reason: "The job is paused until 2026-12-30 12:00 UTC.", reasonGiven: typed } };
  const line = G.groupLine(group, "Service health").text;
  assert.match(line, /is paused\. Resume it on the Jobs page\. Reason given: Maintenance <b>window<\/b> until Friday\.$/);
  assert.equal(M.groupState(group.state, group.schedule, group, "Service health").text, line, "Rules");
  assert.ok(F.alertLine(await F.alertState(mk([group]))).text.includes("Reason given: " + typed), "Home");
  assert.ok(A.approvedText({ ...group, id: "ag_1", hash: "h", interval: "1m", identity: "si", approvedHash: "h" }).includes("Reason given: " + typed), "the approval answer");
  assert.equal(G.groupLine({ ...group, schedule: { ...group.schedule, reasonGiven: "x".repeat(300) } }).text.split("Reason given: ")[1].length, 201, "capped at 200 characters, then a full stop");
  // R120-03: cut by code points (an emoji at the boundary stays whole), the server drops bidi and zero width marks
  const emoji = G.groupLine({ ...group, schedule: { ...group.schedule, reasonGiven: "x".repeat(199) + "\u{1F600}tail" } }).text.split("Reason given: ")[1];
  assert.equal(emoji, "x".repeat(199) + "\u{1F600}.", "no split surrogate pair");
  // R120-02: the paused line reads once, on every screen, with the reason after it
  const fixed = { state: "paused", reason: "The evaluation job is paused.", reasonGiven: typed };
  const once = G.groupLine({ ...group, schedule: fixed }, "Service health").text;
  assert.equal(once, "Not checked: the job that checks Service health is paused. Resume it on the Jobs page. Reason given: " + typed + ".");
  assert.equal((once.match(/paused/g) ?? []).length, 1, "paused is said once");
  assert.equal(M.groupState(group.state, fixed, group, "Service health").text, once, "Rules and Alerts");
  assert.ok(F.alertLine(await F.alertState(mk([{ ...group, name: "Service health", schedule: fixed }]))).text.includes(once), "Home");
  assert.equal(A.approvedText({ ...group, name: "Service health", id: "ag_1", hash: "h", interval: "1m", identity: "si", approvedHash: "h", schedule: fixed }), `"Service health" is approved. ` + once, "Approvals");
  assert.doesNotMatch(G.groupLine({ ...group, schedule: { state: "paused" } }).text, /Reason given/, "absent when the server sent none");
  // R123-02: the server dropped an unreadable reason (reasonDropped): the sentence says so; a kept reason and no reason at all do not
  const dropped = G.groupLine({ ...group, schedule: { state: "paused", reason: "The evaluation job is paused.", reasonDropped: true } }).text;
  assert.match(dropped, /is paused\. Resume it on the Jobs page\. A reason was given but it has no readable text\.$/);
  assert.doesNotMatch(G.groupLine({ ...group, schedule: { ...group.schedule, reasonDropped: true } }).text, /no readable text/, "a reason that was kept is shown, not the note");
  assert.doesNotMatch(G.groupLine({ ...group, schedule: { state: "paused", reason: "The evaluation job is paused." } }).text, /no readable text/, "no note when nothing was dropped");
  assert.doesNotMatch(G.groupLine({ ...group, schedule: { state: "waiting", reasonGiven: typed } }).text, /Reason given/, "only a paused job shows it");
});

// X25.p17-16: one case per problem code the install path can show (core/server/extdeps/resolver.go plus the HTTP refusals): a complete sentence, no operation name, no code word.
test("X25.p17-16: problemText turns every install problem code into complete sentences without an operation name", async () => {
  const { problemText } = await import(pathToFileURL(outT).href);
  const codes = ["missing_dependency", "version_out_of_range", "missing_point", "dependency_cycle", "policy_conflict", "has_dependents", "already_installed", "not_installed", "point_conflict", "point_owner_not_dependency", "invalid_contribution", "too_many_contributions", "ambiguous_source", "untrusted_source", "graph_too_large", "lookup_timeout", "not_found", "conflict", "forbidden"];
  for (const code of codes) {
    for (const hint of ["Call installExtension with withDependencies first", "Use searchStore to find installable extensions", "Ask an administrator"]) {
      const t = problemText({ message: `acme.tool cannot be installed because of ${code.replace(/_/g, " ")} with acme.base`, hint });
      assert.match(t, /^[A-Z0-9a-z].*[.!?]$/, `${code}: ${t}`);
      assert.ok(!/\b[a-z]+[A-Z][A-Za-z]+\b/.test(t), `${code} leaks an operation name: ${t}`);
      assert.ok(!t.includes(code) || !code.includes("_"), `${code} leaks the code word: ${t}`);
    }
  }
  assert.equal(problemText({ message: "no newer version of acme.tool is available", hint: "Use searchStore to look." }), "No newer version of acme.tool is available. Search the Store to look.");
});

// X25.p17-4: a pause by a person shows its reason on every surface, ending in a full stop; X25.p17-3: a change waiting beside a paused job is a paused job.
test("X25.p17-3/p17-4: a group paused by a person says why everywhere; a paused job with a waiting change is jobpaused", async () => {
  const G = await import(pathToFileURL(outG).href);
  const g = { ...base, name: "Service health", state: "paused", approvedHash: "h", rules: ["r1"], pausedUntil: "2999-01-01T12:00:00Z", pauseReason: "Maintenance window for the demo" };
  const line = G.groupLine(g, "Service health").text;
  assert.equal(line, "Paused until 2999-01-01 12:00 UTC: Service health is not checked until then, and then it resumes by itself. Reason given: Maintenance window for the demo.");
  assert.equal(M.groupState(g.state, g.schedule, g, "Service health").text, line, "Rules and Alerts");
  assert.ok(F.alertLine(await F.alertState(mk([g]))).text.includes(line), "Home");
  assert.equal(G.groupLine({ ...g, pauseReason: undefined }, "Service health").text.includes("Reason given"), false);
  const changedPaused = { ...base, state: "active", approvedHash: "old", schedule: { state: "paused" } };
  assert.equal(G.groupKind(changedPaused), "jobpaused");
  assert.equal(M.coverage([changedPaused], [rule]).kind, "jobpaused", "the banner is about the paused job, not 'a group waits for approval'");
  assert.equal(M.coverage([{ ...changedPaused, schedule: { state: "waiting" } }], [rule]).kind, "jobwaits");
  assert.equal(M.coverage([{ ...changedPaused, state: "paused" }], [rule]).kind, "paused");
});

// X25.p17-2 (rest) and p17-5: the server says whether this person may read or change the job, and what they may do with the group.
test("X25.p17-2: canReadJob and canWriteJob decide whether a sentence sends a person to Jobs", async () => {
  const G = await import(pathToFileURL(outG).href);
  const paused = (sched) => ({ state: "active", hash: "h", approvedHash: "h", schedule: { state: "paused", ...sched } });
  const waits = (sched) => ({ state: "active", hash: "h", approvedHash: "h", schedule: { state: "waiting", ...sched } });
  assert.match(G.groupLine(paused({ canReadJob: true, canWriteJob: true })).text, /Resume it on the Jobs page/);
  assert.doesNotMatch(G.groupLine(paused({ canReadJob: false, canWriteJob: false })).text, /Jobs/, "cannot read: no Jobs");
  assert.doesNotMatch(G.groupLine(paused({ canReadJob: true, canWriteJob: false })).text, /Resume it/, "can read, cannot change: no Resume");
  assert.match(G.groupLine(waits({ canReadJob: true, canWriteJob: false })).text, /Open Jobs/);
  assert.doesNotMatch(G.groupLine(waits({ canReadJob: false })).text, /Open Jobs/);
  assert.match(G.groupLine(waits({})).text, /Open Jobs/, "an older server that does not say keeps the old sentence");
  // Home and Approvals read the same field
  assert.doesNotMatch(F.alertLine(await F.alertState(mk([{ ...base, name: "G", rules: ["r1"], ...paused({ canReadJob: false }) }]))).text, /Jobs page/);
  const A = await import(pathToFileURL(outA).href);
  const g = { ...base, id: "ag_1", rules: ["r1", "r2"] };
  // R129-01: only the server's `approve` answer is read, and a missing or renamed one is never "offered"
  const ok = { can: true };
  assert.equal(A.cannotApprove({ ...g, approve: ok }), "");
  assert.match(A.cannotApprove(g), /could not tell whether you may approve/, "no answer: not offered");
  assert.match(A.cannotApprove({ ...g, canApprove: true, approved_: true }), /could not tell/, "a renamed field is not an answer");
  assert.match(A.cannotApprove({ ...g, approve: { can: "yes" } }), /could not tell/, "a can that is not a boolean is not an answer");
  assert.match(A.cannotApprove({ ...g, hiddenRules: 1, approve: { can: false, reason: "rules_not_readable" } }), /^1 of its 2 rules is not shared with you/);
  assert.match(A.cannotApprove({ ...g, approve: { can: false, reason: "read_only" } }), /^You can look at this group but not change it/);
  assert.match(A.said({ code: "rules_not_readable" }).text, /not shared with you/);
  assert.match(A.said({ code: "forbidden_resource", status: 403 }).text, /look at this group but not change it/);
  assert.doesNotMatch(A.said({ code: "forbidden_resource", status: 403 }).text, /administrator can/i, "no 'only an administrator' for an administrator");
});

// X25.p16-9: the wait the server asked for travels with the error, only for a 429.
test("X25.p16-9: humanError carries retryAfter for a 429 and for nothing else", async () => {
  const P = await import(pathToFileURL(outD).href);
  const e = (status, retryAfter, msg = "this tenant exceeded its query rate of 600 per minute") => Object.assign(new Error(msg), { status, retryAfter });
  assert.equal(P.humanError(e(429, 20)).retryAfter, 20);
  assert.equal(P.humanError(e(429, undefined)).retryAfter, undefined);
  assert.equal(P.humanError(e(429, 0)).retryAfter, undefined, "0 means no wait");
  assert.equal(P.humanError(e(500, 20, "internal error")).retryAfter, undefined);
  assert.equal(P.humanError(new Error("this tenant exceeded its query rate")).retryAfter, undefined, "an error without a status");
  // R125-02: whichever sentence is chosen (a rule, a rejected query, a generic one), a 429 keeps the value and a 503 never gets it
  assert.equal(P.humanError(e(429, 7, "something nobody wrote a rule for")).retryAfter, 7);
  assert.equal(P.humanError(e(503, 30, "this tenant exceeded its query rate")).retryAfter, undefined, "a 503 with Retry-After does not wait");
  assert.equal(P.humanError(e(503, 30, "service unavailable")).retryAfter, undefined);
  assert.equal(P.retryAfterOf(e(503, 30)), 0);
  assert.equal(P.retryAfterOf(e(429, 30)), 30);
});

// X25.p21a, R125-02: a failed ctx.api.fetch call keeps the status and the Retry-After wait (the data pages call the API through fetch, not ctx.data)
test("p21a: failedRequest carries status and the capped, numeric Retry-After; the wait is for a 429 only", async () => {
  const P = await import(pathToFileURL(outD).href);
  const r = (status, ra) => ({ status, headers: { get: (n) => (n === "Retry-After" ? ra : null) } });
  const j = { message: "too many", code: "rate_limited" };
  assert.equal(P.failedRequest(r(429, "3"), j).retryAfter, 3);
  assert.equal(P.failedRequest(r(429, "86400"), j).retryAfter, 60, "capped at 60 s");
  for (const bad of [null, undefined, "", "0", "soon", "Wed, 21 Oct 2026 07:28:00 GMT", "-5", "1.5"]) assert.equal(P.failedRequest(r(429, bad), j).retryAfter, 0, String(bad));
  assert.equal(P.failedRequest({ status: 429 }, j).retryAfter, 0, "no headers at all");
  assert.equal(P.failedRequest(r(429, "3"), j).status, 429);
  assert.equal(P.retryAfterOf(P.failedRequest(r(503, "30"), { message: "down" })), 0, "a 503 with Retry-After does not disable Try again");
  assert.equal(P.humanError(P.failedRequest(r(503, "30"), { message: "down" })).retryAfter, undefined);
  assert.equal(P.humanError(P.failedRequest(r(429, "3"), j)).retryAfter, 3);
});

// X25.p18-1: a missing right to use the group's service identity is said as that, naming the identity; it is never "ask a workspace administrator" (they may be one)
test("X25.p18-1, R129-01: identity_use_missing says which identity and who to ask, from the server's approve answer or from the 403 on the identity", async () => {
  const A = await import(pathToFileURL(outA).href);
  const g = { ...base, id: "ag_1", rules: ["r1"], identity: "si_1" };
  const want = /^This group runs as alert-eval, which you may not use yet\. Ask its owner to share it with you\.$/;
  assert.match(A.cannotApprove({ ...g, approve: { can: false, reason: "identity_use_missing", identityName: "alert-eval" } }), want);
  assert.match(A.cannotApprove({ ...g, approve: { can: false, reason: "identity_use_missing" } }, "alert-eval"), want, "the readable name from the identity list when the server names none");
  assert.match(A.cannotApprove({ ...g, approve: { can: false, reason: "identity_use_missing" } }), /^This group runs as a service identity, which/, "an identity nobody may read is not named by id");
  assert.doesNotMatch(A.cannotApprove({ ...g, approve: { can: false, reason: "identity_use_missing", identityName: "alert-eval" } }), /administrator/i);
  assert.match(A.cannotApprove({ ...g, approve: { can: false, reason: "identity_unusable" } }), /cannot say whether you may use the service identity/);
  assert.match(A.cannotApprove({ ...g, approve: { can: false } }), /^You cannot approve this group/, "a refusal with no reason is still a refusal");
  // the refusal itself (an older server): 403 forbidden_resource whose hint names the identity, or the code
  const hint = { code: "forbidden_resource", status: 403, hint: "Ask the owner of the identity for access." };
  assert.match(A.said(hint, "alert-eval").text, want);
  assert.equal(A.said(hint, "alert-eval").final, true, "the button stays off");
  assert.match(A.said({ code: "identity_use_missing", status: 403 }, "alert-eval").text, want);
  assert.match(A.said(hint).text, /^This group runs as a service identity, which you may not use yet/);
  assert.match(A.said({ code: "forbidden_resource", status: 403 }).text, /look at this group but not change it/);
});
test("X25.p37-2: only the admin's first-group sentence names a word to link, and the word ends it", async () => {
  const l = F.alertLine(await F.alertState(mk([])), true);
  assert.equal(l.word, "Alerting"); assert.ok(l.text.endsWith(l.word + "."));
  assert.equal(F.alertLine(await F.alertState(mk([])), false).word, undefined, "a person without groups gets no link word");
  assert.equal(F.alertLine(await F.alertState(mk([ok], ["r1"]))).word, undefined);
});
