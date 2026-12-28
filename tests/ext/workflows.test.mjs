// Unit tests of the Workflows extension (X41.3): the step kinds against schema/workflow.schema.json, editing helpers, plain words for every rule
// code, parameters and the start form (enum for text used in query text, WF020), run states, who can run it, the API wrapper (paths, idempotency,
// no secrets) and source and manifest rules (no HTML sinks, no raw fetch, navigation, help, permissions).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, readdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const dir = mkdtempSync(join(tmpdir(), "workflows-unit-"));
const load = async (entry, name) => {
  const outfile = join(dir, name + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] });
  return import(pathToFileURL(outfile).href);
};
const M = await load("extensions/workflows/web/src/model.ts", "model");
const S = await load("extensions/workflows/web/src/store.ts", "store");
const schema = JSON.parse(readFileSync(join(root, "schema/workflow.schema.json"), "utf8"));

test("the editor knows exactly the step kinds of the schema", () => {
  const kinds = schema.$defs.step.oneOf.map((r) => schema.$defs[r.$ref.split("/").pop()].properties.type.const).sort();
  assert.equal(kinds.length, 15);
  assert.deepEqual(M.KINDS.map((k) => k.type).sort(), kinds);
});

test("every field the form offers exists in the schema for its kind, and every required member has a field", () => {
  for (const r of schema.$defs.step.oneOf) {
    const d = schema.$defs[r.$ref.split("/").pop()], type = d.properties.type.const, k = M.KIND_BY_TYPE[type];
    const names = [...k.fields.map((f) => f.key.split(".")[0]), ...M.COMMON_FIELDS.map((f) => f.key.split(".")[0]), "id", "type"];
    for (const f of k.fields) assert.ok(f.key.split(".")[0] in d.properties, `${type}: ${f.key} is a member of the step`);
    for (const req of d.required) if (!["steps", "branches", "cases"].includes(req)) assert.ok(names.includes(req), `${type}: required ${req} can be edited`);
  }
});

test("a new step of every kind has the members the schema requires, and its id is fresh and valid", () => {
  const def = M.blankWorkflow();
  for (const k of M.KINDS) {
    const s = M.newStep(def, k.type);
    const d = schema.$defs[schema.$defs.step.oneOf.map((r) => r.$ref.split("/").pop()).find((n) => schema.$defs[n].properties.type.const === k.type)];
    for (const req of d.required) assert.ok(req in s, `${k.type} starts with ${req}`);
    assert.match(s.id, /^[a-z][a-z0-9_-]{0,47}$/);
    assert.ok(!M.allIds(def).has(s.id));
  }
});

test("editing is immutable and addresses nested steps (group, branch, case, otherwise)", () => {
  let d = M.blankWorkflow();
  const p = M.newStep(d, "parallel");
  d = M.insertStep(d, ["steps"], 1, p);
  const dec = M.newStep(d, "decision");
  d = M.insertStep(d, ["steps"], 2, dec);
  assert.equal(M.countSteps(d), 1 + 1 + 2 + 1 + 1);
  const before = JSON.stringify(d);
  const rows = M.walk(d);
  assert.deepEqual(rows.map((r) => r.depth), [0, 0, 1, 1, 0, 1]);
  const slots = M.slotsOf(rows[1].step, rows[1].path).map((s) => s.label);
  assert.equal(slots.length, 2);
  assert.deepEqual(M.slotsOf(rows[4].step, rows[4].path).map((s) => s.kind), ["case", "otherwise"]);
  const moved = M.moveStep(d, ["steps", 1], -1);
  assert.deepEqual(moved.path, ["steps", 0]);
  assert.equal(moved.def.steps[0].type, "parallel");
  assert.deepEqual(M.moveStep(d, ["steps", 0], -1).path, ["steps", 0], "cannot move above the first");
  const gone = M.removeStep(d, ["steps", 1]);
  assert.equal(gone.steps.length, 2);
  assert.equal(JSON.stringify(d), before, "the original is untouched");
});

test("fields: dotted keys, empty values remove the member, numbers and JSON are checked in plain words", () => {
  let d = M.blankWorkflow();
  d = M.insertStep(d, ["steps"], 1, M.newStep(d, "write"));
  const path = ["steps", 1];
  d = M.setField(d, path, "target.name", "rollup");
  assert.equal(d.steps[1].target.name, "rollup");
  d = M.setField(d, path, "retry.attempts", 3);
  assert.equal(d.steps[1].retry.attempts, 3);
  d = M.setField(d, path, "retry.attempts", "");
  assert.ok(!("retry" in d.steps[1]), "an emptied retry object goes away");
  const f = (kind) => ({ key: "x", label: "x", kind });
  assert.deepEqual(M.parseField(f("int"), "12"), { ok: true, value: 12 });
  assert.equal(M.parseField(f("int"), "1.5").ok, false);
  assert.equal(M.parseField(f("int"), "abc").text, "Use a whole number.");
  assert.deepEqual(M.parseField(f("list"), "a, b ,,c").value, ["a", "b", "c"]);
  assert.deepEqual(M.parseField(f("lines"), "${steps.a.output}\n${steps.b.output}").value, ["${steps.a.output}", "${steps.b.output}"]);
  assert.equal(M.parseField(f("lines"), "one").value, "one");
  assert.match(M.parseField(f("args"), "{bad").text, /not valid JSON/);
  assert.match(M.parseField(f("args"), "[1]").text, /JSON object/);
  assert.equal(M.parseField(f("args"), '{"a":1}').value.a, 1);
});

test("every rule code WF001 to WF026 has plain words without developer vocabulary", () => {
  const def = { steps: [{ id: "q", type: "query" }] };
  for (let n = 1; n <= 26; n++) {
    const code = "WF" + String(n).padStart(3, "0");
    const p = M.plainProblem({ code, path: "/steps/0/query", message: "x" }, def);
    assert.ok(p.text.length > 20, code);
    assert.doesNotMatch(p.text, /\/v1\/|[{}]|schema|JSON pointer|X41|WORKFLOWS|\bADR\b|milestone/, code + ": " + p.text);
  }
  const p = M.plainProblem({ code: "WF020", path: "/steps/0/query", message: "a parameter used in query text must have an enum (or be a number or boolean): service" }, def);
  assert.match(p.text, /list the values/);
  assert.deepEqual(p.step, ["steps", 0]);
  assert.equal(p.field, "query");
  assert.equal(p.detail, "a parameter used in query text must have an enum (or be a number or boolean): service");
  const g = M.plainProblem({ code: "WF012", path: "/run/maxRuntimeMs", message: "m" }, def);
  assert.equal(g.step, null);
  assert.equal(M.problemsUnder([p], ["steps", 0]), 1);
  assert.equal(M.problemsUnder([p], ["steps", 1]), 0);
});

test("the start form: enum values only, types coerced, required and ranges refused in plain words", () => {
  const def = { params: {
    service: { type: "string", enum: ["api", "web"], required: true }, n: { type: "integer", min: 1, max: 5, default: 2 }, dry: { type: "boolean" }, tags: { type: "string[]" }, note: { type: "string", maxLength: 5 }, o: { type: "object" },
  } };
  const fields = M.startFields(def);
  const init = M.initialValues(fields);
  assert.equal(init.service, "api", "a required choice starts on its first value");
  assert.equal(init.n, "2");
  let r = M.buildParams(fields, { ...init, tags: "a\n b \n", dry: true });
  assert.deepEqual(r.errors, {});
  assert.deepEqual(r.params, { service: "api", n: 2, dry: true, tags: ["a", "b"] });
  r = M.buildParams(fields, { ...init, service: "evil; drop", n: "9", note: "toolong", o: "{" });
  assert.deepEqual(Object.keys(r.errors).sort(), ["n", "note", "o", "service"]);
  assert.equal(r.errors.service, "Choose one of the listed values.");
  assert.equal(r.errors.n, "Use 5 or less.");
  r = M.buildParams(fields, { ...init, service: "" });
  assert.equal(r.errors.service, "This is needed to start.");
});

test("run and step states, error classes and durations read in plain words", () => {
  for (const s of ["queued", "starting", "running", "succeeded", "failed", "cancelled", "timed_out", "limit_exceeded"]) assert.ok(M.RUN_STATE[s].label && !/_/.test(M.RUN_STATE[s].label), s);
  assert.equal(M.isDone("running"), false);
  assert.equal(M.isDone("timed_out"), true);
  assert.equal(M.runState("odd_state").label, "odd state");
  assert.equal(M.errorClass("denied"), "Not allowed");
  assert.equal(M.duration("2026-01-01T00:00:00Z", "2026-01-01T00:01:05Z"), "1 min 5 s");
  assert.equal(M.duration("2026-01-01T00:00:00Z", "2026-01-01T00:00:00.250Z"), "250 ms");
  assert.equal(M.stepState("retrying").label, "Trying again");
});

test("who can run it: execute is its own right, and the text says so", () => {
  assert.equal(M.can({ mine: ["read", "write", "admin"] }, "execute"), false, "admin and write do not imply execute");
  const t = M.whoCanRun({ run: { as: { kind: "creator" } } }, { mine: ["read"] }).join(" ");
  assert.match(t, /own permission/);
  assert.match(t, /never to everyone/);
  assert.match(t, /You cannot run this workflow/);
  assert.match(t, /stored approval/);
  assert.match(M.whoCanRun({ run: { as: { kind: "user" } } }, { mine: ["execute"] }).join(" "), /You can run this workflow/);
});

test("route paths encode every id (R69-03) and the approval preview names what is lent (R69-02)", () => {
  assert.equal(M.wfPath(), "/workflows");
  assert.equal(M.wfPath("a/b?c", "runs", "r 1"), "/workflows/a%2Fb%3Fc/runs/r%201");
  const def = { steps: [{ id: "q", type: "query", datasource: "logs" }, { id: "w", type: "write", target: { kind: "index", datasource: "store", name: "x" } }, { id: "c", type: "workflow.call", workflow: "child" }, { id: "d", type: "dashboard.refresh", resource: "checkout" }, { id: "a", type: "action.call", extension: "nebula.explorer", action: "open" }, { id: "v", type: "report.render", resource: "weekly" }, { id: "g", type: "sequence", steps: [{ id: "q2", type: "query", datasource: "logs" }] }] };
  assert.deepEqual(M.authorityPreview(def), { datasources: ["logs", "store"], dashboards: ["checkout"], resources: ["Render a report: weekly"], actions: ["nebula.explorer open"], children: ["child"] });
  const kid = M.withChild(M.authorityPreview(def), "child", { steps: [{ id: "k", type: "query", datasource: "secret-logs" }, { id: "k2", type: "workflow.call", workflow: "grandchild" }] });
  assert.ok(kid.datasources.includes("secret-logs (in child)"), "a called workflow's own data sources are listed");
  assert.ok(kid.children.includes("grandchild (called by child)"));
  assert.deepEqual(M.lentScopes(["read", "admin", "query", "run", "agent", "approve:auto"]), ["read", "query"], "the four it never lends are not listed");
  assert.match(M.endsText(undefined), /server sets/);
  assert.equal(M.endsText("2027-01-02T00:00:00Z").includes("server"), false);
});

test("server refusals become plain sentences", () => {
  assert.match(M.said({ code: "session_required", status: 403 }).text, /signed-in person/);
  assert.match(M.said({ code: "step_up_required", status: 403 }).text, /confirm your identity again/);
  assert.match(M.said({ code: "child_changed", status: 409, message: "a workflow this one calls was changed after the preview: kid", hint: "Reload." }).text, /^A workflow this one calls was changed after the preview: kid\. Reload\./);
  assert.match(M.said({ status: 409 }).text, /saved this workflow after you opened it/);
  assert.match(M.said({ status: 404 }).text, /not found, or you cannot see it/);
  assert.match(M.said({ status: 500, message: "boom at x.y /v1/z" }).text, /problem answering/);
  assert.doesNotMatch(M.said({ message: "GET /v1/workflows {x}" }).text, /\/v1\//);
});

const fakeCtx = (answer) => {
  const calls = [];
  return { calls, ctx: { api: { fetch: async (path, init = {}) => { calls.push({ path, method: init.method ?? "GET", headers: init.headers ?? {}, body: init.body }); const a = answer(path, init.method ?? "GET") ?? { status: 200, body: {} }; return { ok: a.status < 400, status: a.status, json: async () => a.body ?? {} }; } } } };
};

test("the API wrapper: paths, versions, idempotency keys, execute grants, encoded ids", async () => {
  const { ctx, calls } = fakeCtx((p, m) => (m === "DELETE" ? { status: 204 } : { status: 200, body: { items: [], valid: true, problems: [{ code: "WF006", path: "/steps/0/id", message: "m" }] } }));
  const api = S.createApi(ctx);
  await api.update("a-b", { x: 1 }, 3);
  await api.start("a-b", { service: "api" });
  await api.cancel("run:1");
  await api.grant("a-b", "group", "ops");
  await api.ungrant("a-b", "user", "carl o");
  await api.stepOutput("r1", "loop[0]");
  assert.equal(calls[0].path, "/v1/workflows/a-b?expectVersion=3");
  assert.equal(calls[1].path, "/v1/workflows/a-b/runs");
  assert.deepEqual(JSON.parse(calls[1].body), { params: { service: "api" } });
  assert.equal(calls[2].path, "/v1/workflow-runs/run%3A1/cancel");
  assert.equal(calls[3].path, "/v1/resources/core.workflow/a-b/grants");
  assert.deepEqual(JSON.parse(calls[3].body), { kind: "group", principal: "ops", level: "execute" });
  assert.match(calls[4].path, /grants\?kind=user&principal=carl%20o$/);
  assert.match(calls[5].path, /steps\/loop%5B0%5D\/output/);
  for (const c of calls.slice(0, 5)) assert.ok(c.headers["Idempotency-Key"], c.method + " " + c.path + " has an Idempotency-Key");
  assert.ok(!calls[5].headers["Idempotency-Key"]);
  assert.equal((await api.validate({})).length, 1);
});

test("an error body becomes an Error with status and code (no raw JSON for the person)", async () => {
  const { ctx } = fakeCtx(() => ({ status: 403, body: { error: { code: "session_required", message: "needs a session", hint: "sign in" } } }));
  await assert.rejects(() => S.createApi(ctx).approve("w", { version: 1, bindingHash: "h" }), (e) => e.status === 403 && e.code === "session_required");
});

test("source and manifest rules", () => {
  const src = join(root, "extensions/workflows/web/src");
  for (const f of readdirSync(src)) {
    const t = readFileSync(join(src, f), "utf8");
    assert.doesNotMatch(t, /innerHTML|outerHTML|insertAdjacentHTML|dangerouslySetInnerHTML|document\.write|\beval\(|new Function/, f);
    assert.doesNotMatch(t, /sessionStorage|localStorage|document\.cookie|Authorization|Bearer|type="password"|\.secret\b/, f + " keeps and shows no credentials");
    assert.doesNotMatch(t, /(?<!api\.)\bfetch\(/, f + " goes through ctx.api.fetch");
    if (f.endsWith(".tsx")) assert.doesNotMatch(t, /\bX41|WORKFLOWS\.md|ADR 0|milestone/i, f + " has no milestone or document names in user text");
  }
  const man = JSON.parse(readFileSync(join(root, "extensions/workflows/nebula.json"), "utf8"));
  assert.equal(man.id, "nebula.workflows");
  assert.deepEqual(man.permissions.sort(), ["access:share", "help:viewer"], "the fewest permissions: sharing writes and approvals, and help");
  const nav = man.contributes.nav[0];
  assert.equal(nav.route, "/workflows");
  assert.ok(!nav.adminOnly, "anyone who may see a workflow sees the entry");
  const help = man.contributes.help[0];
  assert.equal(help.id, "workflows");
  const md = readFileSync(join(root, "extensions/workflows", help.content), "utf8");
  for (const s of help.sections) assert.match(md, new RegExp(`\\{#${s.id}\\}`), "help section " + s.id);
});

test("P9-02: validation lines name the step and the field, once each", () => {
  const def = { format: 1, id: "x", title: "X", steps: [{ id: "query-1", type: "query" }, { id: "t1", type: "transform" }] };
  const raw = [
    { code: "WF001", path: "/steps/0", message: "a required member is missing or a value is of the wrong shape" },
    { code: "WF001", path: "/steps/1", message: "a required member is missing or a value is of the wrong shape" },
    { code: "WF004", path: "/id", message: "id must be lower case" }, { code: "WF004", path: "/id", message: "id must be lower case" },
  ].map((p) => M.plainProblem(p, def));
  const lines = M.tidyProblems(raw, def).map((p) => p.text);
  assert.ok(lines.includes("Step query-1 (Query): Data source is required."), lines.join(" | "));
  assert.ok(lines.includes("Step query-1 (Query): Query text is required."));
  assert.ok(lines.includes("Step t1 (Reshape rows): Input is required."));
  assert.equal(new Set(lines).size, lines.length);
  assert.equal(lines.filter((l) => /^Id: /.test(l)).length, 1);
  assert.ok(!lines.some((l) => /incomplete or not in the expected shape/.test(l)));
});

test("P9-04: people are shown by name, never as a raw id", () => {
  const dir = { me: "u_0326775a9454b117", byId: { u_aa11: "carol" } };
  assert.equal(M.personName("u_0326775a9454b117", dir), "you");
  assert.equal(M.personName("u_aa11", dir), "carol");
  assert.equal(M.personName("u_bb22", dir), "another person");
  assert.equal(M.personName("u_bb22", null), "another person");
  assert.equal(M.personName("svc-nightly", dir), "svc-nightly");
  assert.equal(M.triggerText("manual"), "started by hand");
});

test("P9-17: one case, not '1 cases'", () => {
  assert.match(M.stepSummary({ type: "decision", cases: [{}] }), /^1 case$/);
  assert.match(M.stepSummary({ type: "decision", cases: [{}, {}] }), /^2 cases$/);
});

test("R72-02: a preview that is out of date is said plainly", () => {
  assert.match(M.said({ code: "preview_outdated", status: 409, message: "what you were shown is out of date", hint: "Reload." }).text, /^What you were shown is out of date\./);
});
