// Unit tests of the Alerting extension (X34.3a): plain words, a rule as a sentence, the editor and silence checks, the probe of what the extension may do,
// refusals as sentences, the API paths (dry run before create) and the source and manifest rules (no access:admin, not a core extension).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "alerting-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] });
  return import(pathToFileURL(outfile).href);
};
const M = await load("extensions/alerting/web/src/model.ts", "model");
const S = await load("extensions/alerting/web/src/store.ts", "store");

test("every state has a plain label and unknown ones stay readable", () => {
  for (const s of ["firing", "pending", "resolving", "resolved", "normal", "nodata", "error"]) assert.ok(M.instanceState(s).label && M.instanceState(s).text && !M.instanceState(s).label.includes("_"), s);
  for (const s of ["active", "paused", "pending_review", "denied"]) assert.ok(M.groupState(s).label && M.groupState(s).text, s);
  for (const s of ["draft", "active", "paused", "pending_review", "denied"]) assert.ok(M.ruleState(s).label && !M.ruleState(s).label.includes("_"), s);
  assert.equal(M.instanceState("odd_one").label, "odd one");
  assert.equal(M.whyNotChecked("firing", { datasource: "x" }), ""); assert.match(M.whyNotChecked("error", { datasource: "otel-logs" }), /the data source otel-logs/); assert.doesNotMatch(M.whyNotChecked("error", { datasource: "ds_abc123" }), /ds_/); // X25.p13-11
  assert.match(M.groupState("pending_review").text, /^Not checked: this group waits for its first approval/);
});

test("a rule reads as a sentence and a group needs approval when it is not the approved one", () => {
  assert.equal(M.conditionText({ condition: { op: "gt", value: 5, reduce: "avg", window: "5m" }, for: "10m" }), "Alert when the average is above 5 over 5m, held for 10m before it fires");
  assert.equal(M.conditionText({ condition: { op: "absent" } }), "Alert when the query returns no series at all");
  assert.equal(M.conditionText({ condition: { op: "gt", reduce: "last" }, for: "5m" }), "Alert when the last value is above 0, held for 5m before it fires"); // X25.p12-03: the server leaves a zero threshold out of the JSON
  assert.equal(M.needsApproval({ state: "pending_review", hash: "a" }), true);
  assert.equal(M.needsApproval({ state: "active", hash: "b", approvedHash: "a" }), true);
  assert.equal(M.needsApproval({ state: "active", hash: "a", approvedHash: "a" }), false);
});

test("the rule form is checked before anything is sent, and the input has no recipient", () => {
  const ok = { ...M.emptyRule("ag_x"), name: "Errors too high", datasource: "logs", query: "source = x | stats count()", value: "5" };
  assert.equal(M.checkRule(ok), null);
  assert.equal(M.checkRule({ ...ok, group: "" }).field, "group");
  assert.equal(M.checkRule({ ...ok, name: "ab" }).field, "name");
  assert.equal(M.checkRule({ ...ok, name: "<b>bold</b>" }).field, "name");
  assert.equal(M.checkRule({ ...ok, query: " " }).field, "query");
  assert.equal(M.checkRule({ ...ok, value: "five" }).field, "value");
  assert.equal(M.checkRule({ ...ok, op: "absent", value: "" }), null);
  const i = M.ruleInput(ok);
  assert.deepEqual(i.condition, { op: "gt", value: 5, reduce: "last" });
  assert.deepEqual(Object.keys(i).sort(), ["condition", "expr", "for", "group", "name", "severity"]);
  assert.equal(M.ruleInput({ ...ok, draft: true }).draft, true);
  assert.deepEqual(M.ruleInput({ ...ok, op: "absent" }).condition, { op: "absent" });
});

test("a rule can be opened from a query link, text only and capped", () => {
  const p = M.prefill(new URLSearchParams({ datasource: "logs", query: "q".repeat(9000), name: "n".repeat(200), group: "ag_other", draft: "1" }));
  assert.equal(p.datasource, "logs"); assert.equal(p.query.length, 4000); assert.equal(p.name.length, 80);
  assert.equal(p.group, undefined); assert.equal(p.draft, undefined); // a link never picks the group or skips the check
});

test("silence and pause forms say what to fix", () => {
  assert.equal(M.checkSilence("ok", 4, ["ar_x"], "", "").field, "reason");
  assert.equal(M.checkSilence("Deploy in progress", 0, ["ar_x"], "", "").field, "hours");
  assert.equal(M.checkSilence("Deploy in progress", 4, [], "", "").field, "rule");
  assert.equal(M.checkSilence("Deploy in progress", 4, [], "team", "pay"), null);
  assert.equal(M.checkSilence("x".repeat(201), 4, ["ar_x"], "", "").field, "reason");
  assert.match(M.checkPause("", 4), /why/); assert.equal(M.checkPause("Planned work", 4), "");
});

test("refusals become sentences, and a missing permission is told apart from the server", () => {
  assert.match(M.said(new Error('ctx.alerts.createRule: nebula.alerting needs the "alerts:write" permission')).text, /not given the right to change alert rules/);
  assert.equal(M.said(new Error('ctx.alerts.createSilence: nebula.alerting needs the "alerts:silence" permission')).permission, "alerts:silence");
  assert.match(M.said({ status: 403, message: "no write on group" }).text, /do not have permission/);
  assert.match(M.said({ code: "session_required", status: 403 }).text, /signed-in person/);
  assert.match(M.said({ status: 409 }).text, /changed/);
  assert.doesNotMatch(M.said({ status: 400, message: "decode {\"a\"} at pkg.fn /v1/alerting" }).text, /\/v1\//);
});

const fakeCtx = (handler, grants = ["alerts:read", "alerts:write", "alerts:silence"]) => {
  const calls = [];
  const need = (p, what) => { const ok = grants.includes(p) || (p === "alerts:read" && grants.includes("alerts:write")); if (!ok) throw new Error(`${what}: nebula.alerting needs the "${p}" permission`); };
  const ctx = {
    user: { id: "u", roles: ["editor"], scopes: ["read", "write"] },
    api: { fetch: async (path, init) => { calls.push({ path, init }); const r = handler(path, init); return { status: r.status ?? 200, ok: (r.status ?? 200) < 400, json: async () => r.body ?? {} }; } },
    alerts: {
      groups: async () => { need("alerts:read", "groups"); return []; },
      createRule: async (rule, o) => { need("alerts:write", "createRule"); calls.push({ createRule: rule, dryRun: !!o?.dryRun }); return { id: "ar_x", ...rule }; },
      ack: async () => { need("alerts:write", "ack"); throw Object.assign(new Error("not found"), { status: 404 }); },
      createSilence: async (s, o) => { need("alerts:silence", "createSilence"); calls.push({ silence: s, dryRun: !!o?.dryRun }); return { id: "as_x", ...s }; },
      expireSilence: async () => { need("alerts:silence", "expireSilence"); throw Object.assign(new Error("not found"), { status: 404 }); },
    },
  };
  return { ctx, calls };
};

test("the probe tells what the extension may do without changing anything", async () => {
  assert.deepEqual(await S.createApi(fakeCtx(() => ({})).ctx).can(), { read: true, write: true, silence: true, admin: false });
  assert.deepEqual(await S.createApi(fakeCtx(() => ({}), ["alerts:read"]).ctx).can(), { read: true, write: false, silence: false, admin: false });
  assert.deepEqual(await S.createApi(fakeCtx(() => ({}), ["alerts:silence"]).ctx).can(), { read: false, write: false, silence: true, admin: false }); // the server's rule: silence does not read
  assert.deepEqual(await S.createApi(fakeCtx(() => ({}), ["alerts:write"]).ctx).can(), { read: true, write: true, silence: false, admin: false });
  const none = fakeCtx(() => ({})); none.ctx.alerts = undefined;
  assert.deepEqual(await S.createApi(none.ctx).can(), { read: false, write: false, silence: false, admin: false });
});

test("paths: reads, history limit, dry run before create, pause body; no approve call", async () => {
  const { ctx, calls } = fakeCtx((p) => ({ body: p.includes("/rules/") ? { items: [{ fingerprint: "f", state: "firing", since: "2026-01-01T00:00:00Z" }] } : { items: [] } }));
  const api = S.createApi(ctx);
  await api.groups(); await api.rules(); await api.silences();
  assert.deepEqual(calls.map((c) => c.path), ["/v1/alerting/groups", "/v1/alerting/rules", "/v1/alerting/silences"]);
  const inst = await api.instances([{ id: "ar_a" }, { id: "ar_b" }]);
  assert.equal(inst.length, 2); assert.equal(inst[0].rule, "ar_a");
  await api.history("ar_a");
  assert.ok(calls.some((c) => c.path === "/v1/alerting/rules/ar_a/history?limit=50"));
  await api.checkRule({ group: "ag_x", name: "n" }); await api.createRule({ group: "ag_x", name: "n" });
  assert.deepEqual(calls.filter((c) => "createRule" in c).map((c) => c.dryRun), [true, false]);
  await api.checkSilence({ reason: "r", endsAt: "x", matchers: [] }); await api.createSilence({ reason: "r", endsAt: "x", matchers: [] });
  assert.deepEqual(calls.filter((c) => "silence" in c).map((c) => c.dryRun), [true, false]);
  await api.pause("ag_x", "2026-01-02T00:00:00Z", "Planned work");
  const post = (p) => calls.find((c) => c.path === p && c.init?.method === "POST");
  assert.deepEqual(JSON.parse(post("/v1/alerting/groups/ag_x/pause").init.body), { until: "2026-01-02T00:00:00Z", reason: "Planned work" });
  assert.equal(api.approve, undefined, "approving is done in Access, never here");
  assert.ok(post("/v1/alerting/groups/ag_x/pause").init.headers["Idempotency-Key"]);
});

test("an error body becomes an Error with status and code", async () => {
  const { ctx } = fakeCtx(() => ({ status: 409, body: { error: { code: "version_conflict", message: "changed" } } }));
  await assert.rejects(() => S.createApi(ctx).pause("g", "u", "r"), (e) => e.status === 409 && e.code === "version_conflict");
});

test("source and manifest rules", () => {
  const src = join(root, "extensions/alerting/web/src");
  for (const f of readdirSync(src)) {
    const t = readFileSync(join(src, f), "utf8");
    assert.doesNotMatch(t, /innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|\beval\(|new Function/, f);
    assert.doesNotMatch(t, /(^|[^.\w])fetch\(/, f + " calls the network only through ctx.api.fetch");
    assert.doesNotMatch(t, /localStorage|sessionStorage|document\.cookie/, f);
  }
  const m = JSON.parse(readFileSync(join(root, "extensions/alerting/nebula.json"), "utf8"));
  assert.equal(m.id, "nebula.alerting");
  assert.equal(m.contributes.nav[0].route, "/alerting");
  assert.deepEqual(m.permissions, ["alerts:read", "alerts:write", "alerts:silence", "datasource:opensearch", "datasource:clickhouse", "datasource:prometheus", "kv", "help:viewer"]); // X25.dr-2/dr-5: the change strip reads log lines (OpenSearch, ClickHouse) and keeps its source setting; "began" reads the rule's own query (Prometheus)
  assert.ok(!m.permissions.includes("access:admin") && !m.permissions.some((p) => p === "alerts:admin"), "no admin permission");
  assert.notEqual(m.coreExtension, true, "not installed by default");
  const help = readFileSync(join(root, "extensions/alerting/web/help/alerting.md"), "utf8");
  for (const s of m.contributes.help[0].sections) assert.ok(help.includes(`{#${s.id}}`), "help has section " + s.id);
});

test("X25.p12-01: nothing is said to be quiet while nothing is being checked", () => {
  const g = (o) => ({ id: "ag_1", state: "pending_review", hash: "h", schedule: { state: "scheduled" }, ...o });
  const r = (o) => ({ id: "ar_1", group: "ag_1", state: "pending_review", ...o });
  assert.equal(M.coverage([], []).kind, "none");
  assert.equal(M.coverage([g()], [r()]).kind, "waiting");
  assert.equal(M.coverage([g({ state: "paused" })], [r()]).kind, "paused");
  assert.equal(M.coverage([g({ state: "active", approvedHash: "h" })], []).kind, "empty");
  assert.equal(M.coverage([g({ state: "active", approvedHash: "h" })], [r({ state: "active" })]).kind, "ok");
  assert.equal(M.coverage([g({ state: "active", approvedHash: "h" })], [r({ state: "draft" })]).kind, "empty", "a draft is never checked");
  const mixed = M.coverage([g({ state: "active", approvedHash: "h" }), g({ id: "ag_2" })], [r({ state: "active" })]);
  assert.equal(mixed.kind, "partial"); assert.equal(mixed.waiting.length, 1);
  assert.equal(M.coverage([g({ state: "active", hash: "b", approvedHash: "a" })], [r({ state: "active" })]).kind, "partial", "a changed group keeps running but a change waits");
});

test("X25.p12-02: a group is checked before it is sent, only alert identities are offered, and the disabled New rule says why", async () => {
  assert.equal(M.checkGroup("Checkout health", "1m", "si_x"), null);
  assert.equal(M.checkGroup("ab", "1m", "si_x").field, "name");
  assert.equal(M.checkGroup("Checkout health", "", "si_x").field, "interval");
  assert.equal(M.checkGroup("Checkout health", "1m", "").field, "identity");
  const l = [{ id: "a", name: "alert-eval", purposeKind: "alert", state: "active" }, { id: "b", name: "report-bot", purposeKind: "report", state: "active" }, { id: "c", name: "old", purposeKind: "alert", state: "revoked" }];
  assert.deepEqual(M.alertIdentities(l).map((i) => i.id), ["a"]);
  assert.equal(M.identityLabel(l, "a"), l.find((i) => i.id === "a").name); assert.equal(M.identityLabel(l, "si_gone"), "a service identity"); assert.equal(M.identityLabel(null, "si_gone"), "a service identity");
  assert.match(M.newRuleOff([]), /Create a group first/); assert.equal(M.newRuleOff([{ id: "g" }]), "");
  const calls = [];
  const ctx = { user: { roles: [] }, api: { fetch: async (p, i) => { calls.push((i?.method ?? "GET") + " " + p); return { ok: true, status: 200, json: async () => ({ items: [] }) }; } } };
  const api = S.createApi(ctx);
  await api.identities(); await api.checkGroup({ name: "n", interval: "1m", identity: "i" }); await api.createGroup({ name: "n", interval: "1m", identity: "i" });
  assert.deepEqual(calls, ["GET /v1/service-identities", "POST /v1/alerting/groups?dryRun=true", "POST /v1/alerting/groups"]);
});

test("X25.dr-2: the service of an alert comes from its labels, then the rule, then the query; a name that is not a plain name is never used", () => {
  assert.equal(M.alertService({ labels: { service: "checkout" } }, { expr: { query: 'up{service="payment"}' } }), "checkout");
  assert.equal(M.alertService({}, { labels: { service_name: "auth" }, expr: {} }), "auth");
  assert.equal(M.alertService({}, { expr: { query: 'sum(rate(x{job="drill",service="checkout",status=~"5.."}[15m]))' } }), "checkout");
  assert.equal(M.alertService({ labels: { service: "a b; drop" } }, { expr: { query: "up" } }), "");
  assert.equal(M.alertService({}, undefined), "");
});

test("X25.dr-4: the condition began before the alert fired by the wait the rule asks for; no wait, no claim", () => {
  const since = "2026-12-29T07:30:00Z";
  assert.equal(M.beganAt(since, "5m"), Date.parse("2026-12-29T07:25:00Z"));
  assert.equal(M.beganAt(since, "1h"), Date.parse("2026-12-29T06:30:00Z"));
  assert.equal(M.beganAt(since, undefined), null);
  assert.equal(M.beganAt("nonsense", "5m"), null);
});

test("X25.dr-5: the condition began where the unbroken run that ends at the last sample starts, in the earliest series; a broken or absent run is null", () => {
  const pts = (...v) => ({ points: v.map((x, i) => ({ t: 1000 * i, v: x })) });
  assert.equal(M.onsetOf([pts(0, 0, 0.2, 0.3, 0.4)], { op: "gt", value: 0.1 }), 2000);
  assert.equal(M.onsetOf([pts(0.5, 0, 0.2, 0.3)], { op: "gt", value: 0.1 }), 2000, "an earlier spike that ended does not count");
  assert.equal(M.onsetOf([pts(0.5, 0.6, 0), pts(0, 0.2, 0.3)], { op: "gt", value: 0.1 }), 1000, "the earliest of the series that hold at the end");
  assert.equal(M.onsetOf([pts(0.5, 0.6, 0)], { op: "gt", value: 0.1 }), null, "not holding at the end");
  assert.equal(M.onsetOf([pts(5, 4, 1)], { op: "lt", value: 3 }), 2000);
  assert.equal(M.onsetOf([pts(1, 1)], { op: "weird", value: 1 }), null);
  assert.equal(M.onsetOf([], { op: "gt", value: 1 }), null);
});

test("X25.dr-5: samples are read from time and number columns; text columns and rows without a time or a number are skipped", () => {
  const f = { fields: [{ name: "time", type: "time" }, { name: "value", type: "number" }, { name: "job", type: "string" }], values: [[1000, "2026-12-29T08:00:00Z", "nonsense", 4000], [1, 2, 3, "x"], ["a", "b", "c", "d"]] };
  const p = M.pointsOf([f]);
  assert.equal(p.length, 1);
  assert.deepEqual(p[0].points, [{ t: 1000, v: 1 }, { t: Date.parse("2026-12-29T08:00:00Z"), v: 2 }]);
});

test("an approved group is only Running when its evaluation job is scheduled (X25.p13-1)", () => {
  assert.equal(M.groupState("active").label, "Not confirmed", "R117-02: no schedule is not Running");
  assert.equal(M.groupState("active", { state: "scheduled" }).label, "Running");
  const no = M.groupState("active", { state: "not_scheduled", reason: "No evaluation job exists." });
  assert.equal(no.label, "Approved, not scheduled");
  assert.equal(no.text, "Not checked: no job runs this group. No evaluation job exists.");
  assert.doesNotMatch(no.text + no.label, /Running|checked on the interval/);
  assert.equal(M.groupState("active", { state: "paused" }).label, "Approved, checks paused");
  assert.equal(M.groupState("active", { state: "waiting" }).label, "Approved, waiting for the job");
  assert.equal(M.groupState("active", { state: "unknown" }).label, "Not confirmed");
  assert.equal(M.groupState("active", { state: "unknown" }).text, "You cannot see whether this group is being checked.");
  assert.equal(M.groupState("paused", { state: "scheduled" }).label, "Paused");
  const g = (o = {}) => ({ id: "ag_1", name: "g", interval: "1m", identity: "si_1", state: "active", hash: "h", approvedHash: "h", rules: [], schedule: { state: "scheduled" }, ...o });
  const r = (o = {}) => ({ id: "ar_1", group: "ag_1", name: "r", expr: {}, condition: {}, state: "active", ...o });
  assert.equal(M.coverage([g({ schedule: { state: "scheduled" } })], [r()]).kind, "ok");
  assert.equal(M.coverage([g({ schedule: { state: "not_scheduled" } })], [r()]).kind, "unscheduled", "approved with no job: nothing is checked, so not quiet");
  assert.equal(M.coverage([g({ schedule: { state: "not_scheduled" } })], [r()]).checked, 0);
  assert.equal(M.coverage([g({ schedule: { state: "paused" } })], [r()]).kind, "jobpaused", "X25.p14-5: a paused job is not 'approved but not scheduled'");
  assert.equal(M.lastCheckedOf({ state: "succeeded", finishedAt: "2026-12-29T09:41:00Z" }), "2026-12-29T09:41:00Z");
  for (const st of ["failed", "denied", "skipped", "missed", "running", undefined]) assert.equal(M.lastCheckedOf({ state: st, finishedAt: "2026-12-29T09:41:00Z" }), null, "R101-03: " + st);
  assert.equal(M.lastCheckedOf(undefined), null);
  assert.equal(M.keepsRunning([g({ hash: "h2" })]), true); assert.equal(M.keepsRunning([g({ approvedHash: undefined, state: "pending_review" })]), false); assert.equal(M.keepsRunning([]), false);
});

test("with ctx.permissions the page reads what it may do and calls nothing (X25.p13-9)", async () => {
  const called = [];
  const mk = (permissions) => { const f = fakeCtx(() => ({})); f.ctx.permissions = permissions; for (const k of Object.keys(f.ctx.alerts)) { const orig = f.ctx.alerts[k]; f.ctx.alerts[k] = (...a) => { called.push(k); return orig(...a); }; } return f.ctx; };
  assert.deepEqual(await S.createApi(mk(["alerts:read", "alerts:write", "alerts:silence"])).can(), { read: true, write: true, silence: true, admin: false });
  assert.deepEqual(await S.createApi(mk(["alerts:read"])).can(), { read: true, write: false, silence: false, admin: false });
  assert.deepEqual(await S.createApi(mk(["alerts:silence"])).can(), { read: false, write: false, silence: true, admin: false });
  assert.deepEqual(await S.createApi(mk(["alerts:write"])).can(), { read: true, write: true, silence: false, admin: false });
  assert.deepEqual(await S.createApi(mk([])).can(), { read: false, write: false, silence: false, admin: false });
  assert.deepEqual(called, [], "no ack, expire or list call was made to find out");
});

test("R118-01: coverage files every schedule state under its own kind, and unknown is neither unscheduled nor empty", () => {
  const g = (o = {}) => ({ id: "ag_1", name: "g", interval: "1m", identity: "si_1", state: "active", hash: "h", approvedHash: "h", rules: [], ...o });
  const r = [{ id: "ar_1", group: "ag_1", name: "r", expr: {}, condition: {}, state: "active" }];
  const kind = (o) => M.coverage([g(o)], r).kind;
  assert.equal(kind({ schedule: { state: "scheduled" } }), "ok");
  assert.equal(kind({ schedule: { state: "waiting" } }), "jobwaits");
  assert.equal(kind({ schedule: { state: "paused" } }), "jobpaused");
  assert.equal(kind({ schedule: { state: "not_scheduled", reason: "The evaluation job is gone." } }), "unscheduled");
  assert.equal(kind({ schedule: { state: "unknown", reason: "You cannot read the job that checks this group, so it is not known here whether it runs." } }), "unknown");
  assert.equal(kind({}), "unknown", "R117-02: no schedule is unknown");
  assert.equal(kind({ state: "paused" }), "paused");
  assert.equal(kind({ state: "pending_review", approvedHash: undefined }), "waiting");
  // R119-01: a group known not to be checked is not hidden by one that cannot be seen (it has an action); the unknown one is named when nothing else is wrong
  assert.equal(M.coverage([g({ schedule: { state: "unknown" } }), g({ id: "ag_2", schedule: { state: "not_scheduled" } })], r).kind, "unscheduled");
  assert.equal(M.coverage([g({ schedule: { state: "not_scheduled" } }), g({ id: "ag_2", schedule: { state: "unknown" } })], r).kind, "unscheduled");
  assert.equal(M.groupState("active", { state: "unknown" }, g(), "g").text, "You cannot see whether g is being checked.");
  assert.equal(M.coverage([g({ schedule: { state: "unknown" } }), g({ id: "ag_2", schedule: { state: "scheduled" } })], [{ ...r[0], group: "ag_2" }]).kind, "ok", "another group that checks keeps the page ok");
});

test("X25.p17-2: a person whose own scopes lack write is not offered what the server refuses, whatever the extension holds", async () => {
  const mk = (scopes) => { const f = fakeCtx(() => ({})); f.ctx.permissions = ["alerts:read", "alerts:write", "alerts:silence"]; f.ctx.user = { id: "u", roles: ["viewer"], scopes }; return f.ctx; };
  assert.equal((await S.createApi(mk(["read", "query"])).can()).write, false, "a viewer");
  assert.equal((await S.createApi(mk(["read", "write"])).can()).write, true, "an editor");
  assert.equal((await S.createApi(mk(["admin"])).can()).write, true, "an administrator");
  assert.equal((await S.createApi(mk(undefined)).can()).write, true, "a host that does not send scopes keeps the old rule");
});

// R136-02: samples() asks only a source the person's list holds; the list is read again after a minute, so a source made later is found; a failed read skips nothing
test("R136-02: the source list behind samples is refreshed after a minute and a failed read skips nothing", async () => {
  const realNow = Date.now; let t = realNow();
  Date.now = () => t;
  try {
    let lists = 0, queried = [], names = [{ id: "d1", name: "prom" }], failList = false;
    const ctx = { data: { listDatasources: async () => { lists++; if (failList) throw new Error("no"); return names; } },
      api: { fetch: async (_p, init) => { queried.push(JSON.parse(init.body).datasource); return { ok: true, json: async () => ({ frames: [] }) }; } }, permissions: [], user: { id: "u", roles: [] } };
    const api = S.createApi(ctx);
    const rule = (ds) => ({ expr: { kind: "query", datasource: ds, query: "up" } });
    await api.samples(rule("d1"), t); await api.samples(rule("late"), t);
    assert.deepEqual(queried, ["d1"], "a source that is not listed is not asked"); assert.equal(lists, 1, "one read for both");
    names = [{ id: "d1", name: "prom" }, { id: "late", name: "late-prom" }];
    await api.samples(rule("late"), t); assert.deepEqual(queried, ["d1"], "within the minute the list is not read again");
    t += 61_000;
    await api.samples(rule("late"), t); assert.deepEqual(queried, ["d1", "late"], "after a minute the list is read again and the new source is asked"); assert.equal(lists, 2);
    failList = true; t += 61_000;
    await api.samples(rule("unlisted"), t); assert.deepEqual(queried, ["d1", "late", "unlisted"], "a failed read skips nothing");
  } finally { Date.now = realNow; }
});
