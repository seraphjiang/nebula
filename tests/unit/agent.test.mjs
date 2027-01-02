// Unit tests for the shell agent panel logic: SSE parsing, client resume, conversation reducer, schema checks,
// frontend action allowlist, view context, diff, and generative UI rendering safety (happy-dom + preact).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, mkdirSync, rmSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { Window } from "happy-dom";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const win = new Window({ url: "http://localhost/" });
for (const k of ["document", "Node", "Element", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame"]) {
  try { globalThis[k] = win[k]; } catch { /* read-only */ }
}
globalThis.window = win;

// Inside the repo (dist/ is gitignored) so the bundles can resolve the external `preact`.
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/agent-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
async function load(entry) {
  const outfile = join(out, entry.replace(/[\\/.]/g, "_") + ".mjs");
  await build({
    entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent",
    jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui": join(root, "packages/ui/src/index.ts") }, external: ["happy-dom", "preact", "preact/*"],
  });
  return import(pathToFileURL(outfile).href);
}
const SSE = await load("shell/agent/sse.ts");
const CL = await load("shell/agent/client.ts");
const ST = await load("shell/agent/state.ts");
const SC = await load("shell/agent/schema.ts");
const AC = await load("shell/agent/actions.ts");
const PTH = await load("shell/automation/paths.ts");
const CX = await load("shell/agent/context.ts");
const DF = await load("shell/agent/diff.ts");
const CT = await load("shell/agent/controller.ts");
const BL = await load("shell/agent/blocks.tsx");
const HOST = await load("packages/sdk/src/host.ts");
const { render, h } = await import("preact");
const { act } = await import("preact/test-utils");

// ---------- SSE ----------
test("sse parser: chunk boundaries, CRLF, comments, multi-line data, ids", () => {
  const got = [];
  const p = new SSE.SseParser((m) => got.push(m));
  const wire = "id: 1\nevent: message\ndata: {\"a\":1}\n\n: keepalive\n\r\nid: 2\r\nevent: x\r\ndata: l1\r\ndata: l2\r\n\r\n";
  for (const ch of wire) p.push(ch); // one byte at a time
  assert.deepEqual(got, [{ id: "1", event: "message", data: '{"a":1}' }, { id: "2", event: "x", data: "l1\nl2" }]);
});
test("sse parser: an unterminated final event is dropped, huge events rejected", () => {
  const got = [];
  const p = new SSE.SseParser((m) => got.push(m));
  p.push("event: done\ndata: {}\n");
  p.end();
  assert.equal(got.length, 0);
  assert.throws(() => new SSE.SseParser(() => {}).push("data: " + "x".repeat(5 << 20)), /too large/);
});

// ---------- client ----------
const streamOf = (chunks) => new ReadableStream({ start(c) { for (const x of chunks) c.enqueue(new TextEncoder().encode(x)); c.close(); } });
const resp = (body, status = 200) => new Response(body, { status, headers: { "Content-Type": typeof body === "string" ? "application/json" : "text/event-stream" } });
const ev = (o) => `event: ${o.type}\ndata: ${JSON.stringify(o)}\n\n`;

test("client.send: events in order, done => 'done'; no done => 'dropped'; bad json skipped", async () => {
  const mk = (body) => CL.createAgentClient({ base: "/b", headers: () => ({ Authorization: "Bearer t" }), fetchImpl: async (u, init) => { assert.equal(u, "/b/v1/agent/sessions/s1/messages"); assert.equal(init.headers.Authorization, "Bearer t"); return resp(body); } });
  const seen = [];
  let r = await mk(streamOf([ev({ type: "message", text: "hi" }), "event: message\ndata: {oops\n\n", ev({ type: "done" })])).send("s1", "q", undefined, (e) => seen.push(e.type));
  assert.equal(r, "done"); assert.deepEqual(seen, ["message", "done"]);
  r = await mk(streamOf([ev({ type: "message", text: "hi" })])).send("s1", "q", undefined, () => {});
  assert.equal(r, "dropped");
  const broken = new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode(ev({ type: "message", text: "a" }))); c.error(new Error("reset")); } });
  assert.equal(await mk(broken).send("s1", "q", undefined, () => {}), "dropped");
});
test("client.send: HTTP errors keep status and code", async () => {
  const c = CL.createAgentClient({ base: "", headers: () => ({}), fetchImpl: async () => resp(JSON.stringify({ code: "agent_unavailable", message: "no provider" }), 503) });
  await assert.rejects(c.send("s", "q", undefined, () => {}), (e) => e instanceof CL.AgentHttpError && e.failure.status === 503 && e.failure.code === "agent_unavailable");
});
test("client.resume: polls until not running, backs off on failures, stops on 4xx and on abort", async () => {
  const states = [{ running: true }, "fail", "fail", { running: true }, { running: false, messages: [], pendingApprovals: [] }];
  const sleeps = [];
  let n = 0;
  const c = CL.createAgentClient({ base: "", headers: () => ({}), sleep: async (ms) => { sleeps.push(ms); },
    fetchImpl: async () => { const s = states[n++]; return s === "fail" ? resp("{}", 502) : resp(JSON.stringify(s)); } });
  const snaps = [];
  const last = await c.resume("s", (s) => snaps.push(s.running), { baseDelayMs: 100, maxDelayMs: 1000 });
  assert.equal(last.running, false); assert.deepEqual(snaps, [true, true, false]);
  assert.equal(sleeps[1] > sleeps[0] && sleeps[1] <= 1000, true, "backoff grows: " + sleeps);
  const dead = CL.createAgentClient({ base: "", headers: () => ({}), sleep: async () => {}, fetchImpl: async () => resp("{}", 500) });
  await assert.rejects(dead.resume("s", () => {}, { attempts: 3 }));
  const gone = CL.createAgentClient({ base: "", headers: () => ({}), sleep: async () => {}, fetchImpl: async () => { n++; return resp(JSON.stringify({ code: "not_found", message: "x" }), 404); } });
  n = 0; await assert.rejects(gone.resume("s", () => {}, { attempts: 5 })); assert.equal(n, 1, "4xx is not retried");
  const ac = new AbortController(); ac.abort();
  await assert.rejects(c.resume("s", () => {}, { signal: ac.signal }));
});

// ---------- reducer ----------
test("reducer: stream folds into entries, approval_resolved sets decisions, unknown events ignored, error kept", () => {
  let s = ST.initialState;
  const ev2 = (event) => (s = ST.reduce(s, { type: "event", event }));
  s = ST.reduce(s, { type: "user_sent", text: "hi" });
  assert.equal(s.status, "streaming");
  ev2({ type: "message", text: "a" }); ev2({ type: "message", text: "b" });
  ev2({ type: "future_thing", x: 1 });
  ev2({ type: "approval_request", approvalId: "ap1", action: "installExtension", diff: {} });
  s = ST.reduce(s, { type: "answering", approvalId: "ap1" });
  assert.equal(s.answering.ap1, true);
  ev2({ type: "approval_resolved", approvalId: "ap1", decision: "approve" });
  assert.equal(s.decisions.ap1, "approved"); assert.equal(s.answering.ap1, undefined);
  ev2({ type: "approval_resolved", approvalId: "ap2", decision: "expired" });
  assert.equal(s.decisions.ap2, "denied");
  ev2({ type: "error", error: { message: "boom" } });
  assert.equal(s.error, "boom");
  ev2({ type: "done", usage: { total: 3 } });
  assert.equal(s.status, "idle");
  assert.deepEqual(s.entries.map((e) => e.type), ["user", "message", "message", "approval_request", "done"]);
});
test("reducer: snapshot after a dropped stream rebuilds the run and surfaces pending approvals", () => {
  let s = ST.initialState;
  s = ST.reduce(s, { type: "user_sent", text: "first" });
  s = ST.reduce(s, { type: "event", event: { type: "done" } });
  s = ST.reduce(s, { type: "user_sent", text: "second" });
  s = ST.reduce(s, { type: "event", event: { type: "message", text: "par" } });
  s = ST.reduce(s, { type: "snapshot", detail: { running: true, messages: [
    { role: "user", text: "first" }, { role: "assistant", text: "one" }, { role: "user", text: "second" },
    { role: "assistant", text: "partial answer", toolCalls: [{ id: "c1", name: "listExtensions", input: {} }] },
    { role: "tool", toolCallId: "c1", text: "<tool_result>x</tool_result>" }], pendingApprovals: [{ approvalId: "a9", action: "installExtension", input: {}, diff: { before: 1, after: 2 }, expiresAt: "" }] } });
  assert.equal(s.status, "reconnecting");
  assert.deepEqual(s.entries.map((e) => e.type), ["user", "done", "user", "message", "tool_call", "tool_result", "approval_request"]);
  s = ST.reduce(s, { type: "snapshot", detail: { running: false, messages: [{ role: "user", text: "second" }, { role: "assistant", text: "final" }], pendingApprovals: [] } });
  assert.equal(s.status, "idle");
  assert.equal(s.entries.at(-2).text, "final"); assert.equal(s.entries.at(-1).type, "done");
});

// R196-01: a model-chosen block name through the history rebuild and the real block renderers
test("history rebuild and chat: every inherited property name as a block component draws a fallback and the chat survives (R196-01)", async () => {
  const UI = await load("packages/ui/src/index.ts");
  const names = [...Object.getOwnPropertyNames(Object.prototype), "__proto__"];
  const { host } = mkActions(reviewed("peek"));
  const r = BL.makeBlockRenderers({ components: new Map() }, host);
  let s = ST.reduce(ST.initialState, { type: "user_sent", text: "go" });
  const messages = [{ role: "user", text: "go" }, { role: "assistant", text: "", toolCalls: [
    ...names.map((n, i) => ({ id: "c" + i, name: "render_ui", input: { component: n, props: { value: 1 } } })),
    { id: "ok", name: "render_ui", input: { component: "callout", props: { text: "still fine" } } }] }];
  s = ST.reduce(s, { type: "snapshot", detail: { id: "s1", running: false, messages, pendingApprovals: [] } });
  const blocks = s.entries.filter((e) => e.type === "ui_block");
  assert.equal(blocks.length, names.length + 1);
  const el = await mountBlock(h(UI.ChatPanel, { events: s.entries, onSend() {}, blocks: r, decisions: s.decisions }));
  assert.ok(el.textContent.includes("still fine"), "the valid block after the inherited names is drawn");
  assert.equal(el.querySelectorAll(".nb-tool").length >= names.length, true);
});

// ---------- controller ----------
function fakeClient(over = {}) {
  const calls = [];
  return { calls, createSession: async () => (calls.push("create"), { id: "s1" }), cancel: async () => calls.push("cancel"),
    resolveApproval: async (...a) => calls.push(["resolve", ...a]), resume: async (_i, onSnap) => { calls.push("resume"); const d = { running: false, messages: [{ role: "user", text: "q" }, { role: "assistant", text: "recovered" }], pendingApprovals: [] }; onSnap(d); return d; },
    send: async (_id, _t, _c, onEvent) => { onEvent({ type: "message", text: "hello" }); onEvent({ type: "done" }); return "done"; }, ...over };
}
test("controller: send streams, reuses the session, passes fresh context; dropped stream resumes", async () => {
  const fc = fakeClient();
  const ctxs = [];
  const c = CT.createController({ client: fc, getContext: () => (ctxs.push(1), { n: ctxs.length }) });
  await c.send("q");
  assert.equal(c.state.status, "idle"); assert.equal(c.state.entries.length, 3);
  await c.send("q2");
  assert.equal(fc.calls.filter((x) => x === "create").length, 1); assert.equal(ctxs.length, 2);
  const fd = fakeClient({ send: async (_i, _t, _c, on) => { on({ type: "message", text: "par" }); return "dropped"; } });
  const c2 = CT.createController({ client: fd, getContext: () => ({}) });
  await c2.send("q");
  assert.ok(fd.calls.includes("resume")); assert.equal(c2.state.status, "idle");
  assert.equal(c2.state.entries.find((e) => e.type === "message").text, "recovered");
});
test("controller: HTTP failure shows a message; cancel and decide call the API; double decide is ignored", async () => {
  const fc = fakeClient({ send: async () => { throw new CL.AgentHttpError({ status: 503, code: "x", message: "m" }); } });
  const c = CT.createController({ client: fc, getContext: () => ({}) });
  await c.send("q");
  assert.match(c.state.error, /not configured/); assert.equal(c.state.status, "idle");
  const slow = fakeClient({ send: () => new Promise(() => {}) });
  const c2 = CT.createController({ client: slow, getContext: () => ({}) });
  void c2.send("q"); await new Promise((r) => setTimeout(r, 5));
  await c2.cancel(); assert.ok(slow.calls.includes("cancel"));
  await c2.decide("a1", "approve", "session"); await c2.decide("a1", "deny");
  assert.deepEqual(slow.calls.filter((x) => Array.isArray(x)), [["resolve", "s1", "a1", "approve", "session"]]);
});

// ---------- schema / actions / context / diff ----------
test("schema validator subset", () => {
  const s = { type: "object", required: ["path"], additionalProperties: false, properties: { path: { type: "string", maxLength: 5 }, n: { type: "integer", minimum: 1 }, k: { enum: ["a"] } } };
  assert.deepEqual(SC.validate(s, { path: "/a" }), []);
  assert.equal(SC.validate(s, {}).length, 1);
  assert.equal(SC.validate(s, { path: "/toolong" }).length, 1);
  assert.equal(SC.validate(s, { path: "/a", extra: 1 }).length, 1);
  assert.equal(SC.validate(s, { path: "/a", n: 0, k: "b" }).length, 2);
  assert.equal(SC.validate(s, "x").length, 1);
});
test("schema validator is fail closed: inherited names, own __proto__, overflow (R115-01)", () => {
  const closed = { type: "object", required: ["text"], additionalProperties: false, properties: { text: { type: "string" } } };
  // names every object inherits are not part of the schema
  for (const k of ["constructor", "toString", "hasOwnProperty", "valueOf", "isPrototypeOf"]) {
    assert.ok(SC.validate(closed, { text: "a", [k]: { x: 1 } }).some((e) => e.includes(k) && /not allowed/.test(e)), k);
  }
  // an own "__proto__" key (JSON.parse makes one) is refused, with or without additionalProperties:false
  const evil = JSON.parse('{"text":"a","__proto__":{"admin":true}}');
  assert.ok(SC.validate(closed, evil).some((e) => /__proto__ is not allowed/.test(e)));
  assert.ok(SC.validate({ type: "object", properties: { text: {} } }, evil).some((e) => /__proto__/.test(e)));
  // required counts own keys only
  assert.equal(SC.validate({ type: "object", required: ["toString"] }, {}).length, 1);
  assert.equal(SC.validate({ type: "object", required: ["constructor"], properties: { constructor: { type: "number" } } }, { constructor: 1 }).length, 0, "a declared own key still works");
  assert.equal(SC.validate({ type: "object", properties: { text: {} } }, { text: 1, toString: 1 }).length, 1, "an undeclared inherited name is refused even without additionalProperties:false");
  // a schema key that is an inherited name does not turn into a schema for the input key
  assert.ok(SC.validate({ type: "object", additionalProperties: false, properties: {} }, JSON.parse('{"toString":1}')).length > 0);
  // overflow is an error, not a skip
  let deep = { type: "object", properties: {} }, cur = deep, val = {}, vcur = val;
  for (let i = 0; i < 12; i++) { cur.properties.a = { type: "object", properties: {} }; cur = cur.properties.a; vcur.a = {}; vcur = vcur.a; }
  assert.ok(SC.validate(deep, val).some((e) => /nested too deeply/.test(e)));
  const items = { type: "array", items: { type: "integer" } };
  assert.deepEqual(SC.validate(items, Array(200).fill(1)), []);
  assert.ok(SC.validate(items, [...Array(200).fill(1), "not a number"]).some((e) => /more than 200 items/.test(e)));
});
test("isSafePath rejects anything but app-internal absolute paths", () => {
  for (const ok of ["/", "/hello", "/a/b?x=1", "/a/..y", "/a/.b/c", "/x?next=a..b"]) assert.ok(AC.isSafePath(ok), ok);
  for (const p of ["/..//evil.example", "/a/%2e%2e", "/a/%2E%2e/b", "/a/./b", "/a/.", "/a\\b", "/a/..?x", "/a/..#f"]) assert.equal(PTH.dotFree(p), false, p);
  for (const p of ["/a/..y", "/a/.b", "/a/...", "/x?next=a..b", "/a/%2eb"]) assert.equal(PTH.dotFree(p), true, p);
  for (const bad of ["//evil.com", "http://x", "javascript:alert(1)", "hello", "/a/../b", "/..", "/a/%2e%2e//e", "/a/%2E/b", "/a/.%2e", "/a\\b", "/a\nb", "", 5, "/" + "x".repeat(600)]) assert.ok(!AC.isSafePath(bad), String(bad));
});
const mkActions = (extra = {}) => {
  const reg = HOST.newRegistry();
  const nav = [], panels = [];
  const h = HOST.createHostContext({ extension: { id: "ext.a", version: "1" }, grantedPermissions: extra.permissions ?? [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: reg, bus: HOST.newBus(), navigate: () => {}, notify: () => {}, declared: extra.declared });
  const host = AC.createActionHost({ registry: reg, navigate: (p) => nav.push(p), openPanel: (id) => (panels.push(id), id === "agent"), routeRoot: () => extra.root ?? null });
  return { reg, h, host, nav, panels };
};
const reviewed = (...ids) => ({ declared: { safeActions: ids }, permissions: ["agent:contribute"] });
test("action allowlist: unknown ids blocked, input validated, built-ins never safe, extension actions namespaced", async () => {
  const { h, host, nav } = mkActions(reviewed("count"));
  let ran = 0;
  h.ctx.agent.registerAction({ id: "count", title: "Count", schema: { type: "object", required: ["n"], properties: { n: { type: "number" } } }, safe: true, run: (i) => (ran++, i.n) });
  h.ctx.agent.registerAction({ id: "danger", schema: {}, run: () => 1 });
  assert.equal(host.check("shell.exec", {}).ok, false);
  assert.equal(host.check("__proto__", {}).ok, false);
  assert.equal(host.check("ext.a.count", {}).ok, false, "schema violation");
  const good = host.check("ext.a.count", { n: 2 });
  assert.ok(good.ok && good.spec.safe);
  assert.equal(host.check("ext.a.danger", {}).spec.safe, false, "safe must be declared");
  assert.ok(host.list().filter((a) => a.source === "core").every((a) => !a.safe));
  assert.equal(await host.run(good.spec, { n: 2 }, new AbortController().signal), 2);
  const navSpec = host.check("core.navigate", { path: "/hello" }).spec;
  await host.run(navSpec, { path: "/hello" }, new AbortController().signal);
  assert.deepEqual(nav, ["/hello"]);
  assert.equal(host.check("core.navigate", { path: "//evil.com" }).ok, true, "schema alone passes; run() must still refuse");
  await assert.rejects(host.run(navSpec, { path: "//evil.com" }, new AbortController().signal), /inside the app/);
  await assert.rejects(host.run(navSpec, { path: "https://evil.com" }, new AbortController().signal));
  assert.deepEqual(nav, ["/hello"]);
  await assert.rejects(host.run(host.get("core.open_panel"), { panel: "nope" }, new AbortController().signal), /no such panel/);
});
test("registerAction: safe comes from the reviewed manifest, never from the code's claim (R115-02)", () => {
  const claim = (ex, extra = {}) => { const m = mkActions(ex); return { ...m, reg: m.reg, call: () => m.h.ctx.agent.registerAction({ id: "peek", schema: {}, safe: true, run: () => 1, ...extra }) }; };
  // no declaration: refused, nothing registered, and the refusal is recorded
  let m = claim({ permissions: ["agent:contribute"] });
  assert.throws(m.call, /safeActions does not list it/);
  assert.equal(m.reg.actions.size, 0);
  assert.deepEqual(m.reg.audit.map((a) => [a.kind, a.name, a.event]), [["action", "peek", "denied"]]);
  // declared but no agent:contribute: refused
  m = claim({ declared: { safeActions: ["peek"] } });
  assert.throws(m.call, /agent:contribute/);
  assert.equal(m.reg.actions.size, 0);
  // declared for another id: refused
  m = claim({ declared: { safeActions: ["other"] }, permissions: ["agent:contribute"] });
  assert.throws(m.call, /safeActions/);
  // an inherited name does not count as listed
  m = claim({ declared: { safeActions: [] }, permissions: ["agent:contribute"] });
  assert.throws(m.call, /safeActions/);
  // reviewed and permitted: safe
  m = claim(reviewed("peek"));
  m.call();
  assert.equal(m.reg.actions.get("ext.a.peek").safe, true);
  assert.deepEqual(m.reg.audit.map((a) => [a.kind, a.event, a.detail]), [["action", "registered", "safe"]]);
  // an action that claims nothing registers, is confirmed, and is recorded; the legacy shape never gains safe; a declared id alone does not make it safe
  m = mkActions(reviewed("peek"));
  m.h.ctx.agent.registerAction({ id: "peek", schema: {}, run: () => 1 });
  m.h.ctx.agent.registerAction({ name: "old", description: "d", inputSchema: {}, handler: () => 1, safe: true });
  assert.equal(m.reg.actions.get("ext.a.peek").safe, false);
  assert.equal(m.reg.actions.get("ext.a.old").safe, false);
  assert.equal(m.host.check("ext.a.peek", {}).spec.safe, false);
});
test("legacy registerAction shape still works (never safe) and setContext/publishContext land in the registry", () => {
  const { reg, h } = mkActions();
  h.ctx.agent.registerAction({ name: "old", description: "d", inputSchema: {}, handler: () => 1 });
  const a = reg.actions.get("ext.a.old");
  assert.ok(a && a.safe === false && a.description === "d");
  const d1 = h.ctx.agent.setContext("view", { q: 1 }); h.ctx.agent.publishContext("view2", 2);
  assert.equal(reg.contexts.get("ext.a:view").snapshot.q, 1);
  d1.dispose(); assert.equal(reg.contexts.has("ext.a:view"), false);
  h.dispose(); assert.equal(reg.contexts.size, 0); assert.equal(reg.actions.size, 0);
  assert.throws(() => mkActions().h.ctx.agent.registerAction({ id: "bad id!", schema: {}, run() {} }), /invalid id/);
});
test("fill_form fills only whitelisted field kinds inside the given root", async () => {
  const doc = win.document;
  const host = doc.createElement("div"); doc.body.append(host);
  const root = host.attachShadow({ mode: "open" });
  root.innerHTML = '<input name="q"><input type="password" name="pw"><textarea id="note"></textarea><input name="ro" readonly><input type="checkbox" name="on">';
  const seen = [];
  root.querySelector("input[name=q]").addEventListener("input", () => seen.push("input"));
  const { host: ah } = mkActions({ root });
  const r = await ah.run(ah.get("core.fill_form"), { fields: [{ name: "q", value: "abc" }, { name: "pw", value: "x" }, { name: "note", value: "n" }, { name: "ro", value: "x" }, { name: "on", value: true }] }, new AbortController().signal);
  assert.deepEqual(r.filled.sort(), ["note", "on", "q"]); assert.deepEqual(r.notFound.sort(), ["pw", "ro"]);
  assert.equal(root.querySelector("[name=q]").value, "abc"); assert.equal(root.querySelector("[name=pw]").value, ""); assert.equal(root.querySelector("[name=on]").checked, true);
  assert.deepEqual(seen, ["input"]);
  await assert.rejects(ah.run(ah.get("core.fill_form"), { fields: [{ name: "q", value: { x: 1 } }] }, new AbortController().signal));
  host.remove();
});
test("view context: includes route, datasource, snapshots, actions; stays under the gateway's 4 KiB cap", () => {
  const { reg, h, host } = mkActions();
  h.ctx.agent.setContext("sel", { rows: 3 });
  const c = CX.buildContext({ path: "/hello", query: "a=1", datasource: "ds1", registry: reg, actions: host.list(), components: ["table"], sendPageData: true });
  assert.equal(c.route.path, "/hello"); assert.equal(c.selectedDatasource, "ds1"); assert.equal(c.extensions["ext.a:sel"].rows, 3);
  assert.ok(c.frontendActions.some((a) => a.id === "core.navigate"));
  h.ctx.agent.setContext("big", "x".repeat(10000));
  const big = CX.buildContext({ path: "/hello", query: "", registry: reg, actions: host.list(), components: [], sendPageData: true });
  assert.ok(JSON.stringify(big).length <= CX.MAX_CONTEXT_CHARS); assert.equal(big.route.path, "/hello");
});
// R29-01: the panel shows what is sent. Every key of the sent object has an entry (the chips), page data is opt-in, secrets never go.
const ctxFor = (reg, host, extra = {}) => ({ path: "/explorer", query: "q=search+source%3Dlogs", datasource: "ds1", registry: reg, actions: host.list(), components: ["table"], ...extra });
const idsOf = (sent) => Object.keys(sent).flatMap((k) => (k === "extensions" ? Object.keys(sent.extensions).map((e) => "extensions." + e) : [k]));
const COUNTS = { declared: { contexts: [{ key: "counts", sensitive: false }] } }; // reviewed at install: this key is only counts
test("context contract: every key buildContext sends has a chip entry, with the real value, in both modes", () => {
  const { reg, h, host } = mkActions(COUNTS);
  h.ctx.agent.setContext("summary", { query: "search source=logs | where status=500", firstRow: { msg: "boom", user: "una" } });
  h.ctx.agent.setContext("counts", { panels: 3 }, { sensitive: false });
  reg.providers.set("ext.a.state", { id: "state", description: "d", provide: () => ({ tab: "logs" }), extensionId: "ext.a", key: "ext.a.state" }); // as registerContextProvider does once the extension holds agent:contribute
  for (const sendPageData of [false, true]) {
    const { sent, entries } = CX.buildContextParts(ctxFor(reg, host, { sendPageData }), { page: "Explorer" });
    const shown = new Set(entries.filter((e) => e.sent).map((e) => e.id));
    assert.deepEqual([...shown].sort(), idsOf(sent).sort(), `chips and sent keys agree (sendPageData=${sendPageData})`);
    for (const e of entries.filter((x) => x.sent)) {
      const real = e.id.startsWith("extensions.") ? sent.extensions[e.id.slice("extensions.".length)] : sent[e.id];
      assert.equal(e.bytes, JSON.stringify(real).length, "the chip reports the real size of " + e.id);
      assert.ok(e.json.startsWith(JSON.stringify(real, null, 2).slice(0, 40)) , "the chip shows the real JSON of " + e.id);
    }
    assert.deepEqual(CX.buildContext(ctxFor(reg, host, { sendPageData })), sent, "buildContext is the sent object of buildContextParts");
  }
});
test("page data is opt-in: query text, rows, provider output and the route query stay out until the person turns it on", () => {
  const { reg, h, host } = mkActions(COUNTS);
  h.ctx.agent.setContext("summary", { query: "search source=logs", firstRow: { msg: "boom" } });
  h.ctx.agent.setContext("counts", { panels: 3 }, { sensitive: false });
  reg.providers.set("ext.a.state", { id: "state", description: "d", provide: () => ({ tab: "logs" }), extensionId: "ext.a", key: "ext.a.state" }); // as registerContextProvider does once the extension holds agent:contribute
  const off = CX.buildContextParts(ctxFor(reg, host), { page: "Explorer" });
  const text = JSON.stringify(off.sent);
  assert.ok(!text.includes("boom") && !text.includes("search source") && !text.includes("q=search") && !text.includes('"tab"'), "nothing sensitive is sent by default");
  assert.equal(off.sent.route.path, "/explorer"); assert.equal(off.sent.selectedDatasource, "ds1"); assert.deepEqual(off.sent.extensions["ext.a:counts"], { panels: 3 }, "an id-only snapshot opts out of withholding");
  const held = off.entries.filter((e) => !e.sent).map((e) => e.id).sort();
  assert.deepEqual(held, ["extensions.ext.a:state", "extensions.ext.a:summary"], "withheld snapshots are listed as not sent, not hidden");
  const on = JSON.stringify(CX.buildContext(ctxFor(reg, host, { sendPageData: true })));
  assert.ok(on.includes("boom") && on.includes("search source") && on.includes("q=search") && on.includes('"tab"'));
});
test("secret-like fields in snapshots are masked even when page data is sent", () => {
  const { reg, h, host } = mkActions();
  h.ctx.agent.setContext("form", { name: "prod", apiToken: "sk-123", nested: { password: "hunter2", ok: 1 } });
  const t = JSON.stringify(CX.buildContext(ctxFor(reg, host, { sendPageData: true })));
  assert.ok(!t.includes("sk-123") && !t.includes("hunter2") && t.includes("prod"));
});
test("diff view: before/after line diff, plain plan, dryRun error", () => {
  const v = DF.toDiffView({ before: { a: 1, b: 2 }, after: { a: 1, b: 3 } });
  assert.equal(v.kind, "lines");
  assert.deepEqual(v.lines.filter((l) => l.op !== " ").map((l) => l.op + l.text.trim()), ['-"b": 2', '+"b": 3']);
  assert.equal(DF.toDiffView({ would: "install" }).kind, "plan");
  assert.deepEqual(DF.toDiffView({ dryRunError: { message: "nope" } }), { kind: "error", message: "nope" });
  assert.equal(DF.toDiffView(undefined).kind, "none");
  assert.ok(DF.diffLines("a\n".repeat(5000), "b\n".repeat(5000)).length <= 800, "capped");
});

// ---------- generative UI (rendering) ----------
// A person's click has isTrusted === true; a script's el.click() does not (R190-01). happy-dom never sets it, so the tests mark the event.
const realClick = (el) => { const ev = new win.MouseEvent("click", { bubbles: true, cancelable: true }); Object.defineProperty(ev, "isTrusted", { value: true }); el.dispatchEvent(ev); };
const mountBlock = async (vnode) => {
  const host = win.document.createElement("div"); win.document.body.append(host);
  await act(() => { render(vnode, host); });
  return host;
};
test("safe actions: one automatic run per block and a cap per turn (R115-03)", async () => {
  const { h, host } = mkActions(reviewed("peek"));
  let runs = 0;
  h.ctx.agent.registerAction({ id: "peek", schema: {}, safe: true, run: () => { runs++; return { n: runs }; } });
  const r = BL.makeBlockRenderers({ components: new Map() }, host);
  const wait = () => new Promise((r2) => setTimeout(r2, 10));
  // the same block (the same props object) mounted again, as when the panel is closed and opened or the list is redrawn: no second run, same outcome
  const props = { actionId: "ext.a.peek", input: {} };
  let el = await mountBlock(r.frontend_action(props)); await wait();
  assert.equal(runs, 1);
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "done");
  for (let i = 0; i < 3; i++) { el = await mountBlock(r.frontend_action(props)); await wait(); }
  assert.equal(runs, 1, "a remount never runs it again");
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "done", "and shows the earlier outcome");
  // the cap: MAX_AUTO_PER_TURN automatic runs in one turn (one is already used), the rest wait for a click
  const blocks = [];
  for (let i = 0; i < AC.MAX_AUTO_PER_TURN + 3; i++) { const b = { actionId: "ext.a.peek", input: { i } }; blocks.push(b); await mountBlock(r.frontend_action(b)); await wait(); }
  assert.equal(runs, AC.MAX_AUTO_PER_TURN, "no more than the cap in one turn");
  const waiting = await mountBlock(r.frontend_action(blocks.at(-1)));
  await wait();
  assert.equal(runs, AC.MAX_AUTO_PER_TURN, "a block over the cap stays waiting also after a remount, even in the next turn");
  host.newTurn();
  const again = await mountBlock(r.frontend_action(blocks.at(-1)));
  await wait();
  assert.equal(runs, AC.MAX_AUTO_PER_TURN, "a remount in the next turn does not start it either");
  assert.equal(again.querySelector("[data-frontend-action]").dataset.frontendAction, "pending");
  assert.match(waiting.textContent, /limit of automatic actions/);
  const run = [...again.querySelectorAll("button")].find((b) => b.textContent === "Run");
  await act(() => { realClick(run); }); await wait();
  assert.equal(runs, AC.MAX_AUTO_PER_TURN + 1, "the person's click still runs it");
  // a new block in the new turn runs by itself again
  await mountBlock(r.frontend_action({ actionId: "ext.a.peek", input: { fresh: 1 } })); await wait();
  assert.equal(runs, AC.MAX_AUTO_PER_TURN + 2);
});
test("safe actions: a block is identified by session, turn and call id; a reload or replay never runs it again (R116-06, R118-02, R118-03)", async () => {
  globalThis.sessionStorage = win.sessionStorage; win.sessionStorage.clear();
  const wait = () => new Promise((r2) => setTimeout(r2, 10));
  const make = () => { const { h, host } = mkActions(reviewed("peek")); const c = { runs: 0 }; h.ctx.agent.registerAction({ id: "peek", schema: {}, safe: true, run: (i) => { c.runs++; return { n: c.runs, secret: "OUTPUT-" + c.runs }; } }); return { c, r: BL.makeBlockRenderers({ components: new Map() }, host) }; };
  const P = (input = {}) => ({ actionId: "ext.a.peek", input });
  const st = (el) => el.querySelector("[data-frontend-action]").dataset.frontendAction;
  const first = make();
  let el = await mountBlock(first.r.frontend_action(P(), { id: "call_a", scope: "s1:1", live: true })); await wait();
  assert.equal(first.c.runs, 1);
  assert.equal(st(el), "done");
  // R118-03: the record keeps a status and a digest, never the output
  const stored = win.sessionStorage.getItem("nebula.agent.outcomes.v2");
  assert.ok(stored && !/OUTPUT/.test(stored) && !/secret/.test(stored), "no action output in sessionStorage");
  // the page is reloaded: a new host, the history gives the same block (replayed, so live false): it shows the earlier status, runs nothing, has no output
  const after = make();
  el = await mountBlock(after.r.frontend_action(P(), { id: "call_a", scope: "s1:1", live: false })); await wait();
  assert.equal(after.c.runs, 0);
  assert.equal(st(el), "done");
  assert.match(el.textContent, /result is not kept/);
  assert.doesNotMatch(el.textContent, /OUTPUT/);
  // R118-02: the same call id in another turn or another session is another block; replayed it is expired, and it does not show the earlier result
  for (const scope of ["s1:2", "s2:1"]) {
    el = await mountBlock(after.r.frontend_action(P(), { id: "call_a", scope, live: false })); await wait();
    assert.equal(after.c.runs, 0, "replayed history never starts an action by itself");
    assert.equal(st(el), "expired");
    assert.ok(el.querySelector('[data-testid="action-expired"]'));
  }
  // live in another turn with the same call id: it runs (own record), once
  el = await mountBlock(after.r.frontend_action(P(), { id: "call_a", scope: "s1:2", live: true })); await wait();
  assert.equal(after.c.runs, 1, "the same call id in a new turn is a new block");
  // a different proposal under the same key never reuses an outcome
  el = await mountBlock(after.r.frontend_action(P({ q: "other" }), { id: "call_a", scope: "s1:2", live: true })); await wait();
  assert.equal(after.c.runs, 2, "another input under the same key runs on its own");
  // an expired block runs only on the person's click
  el = await mountBlock(after.r.frontend_action(P(), { id: "call_z", scope: "s9:1", live: false })); await wait();
  assert.equal(after.c.runs, 2);
  const again = [...el.querySelectorAll("button")].find((b) => b.textContent === "Run again");
  await act(() => { realClick(again); }); await wait();
  assert.equal(after.c.runs, 3);
  assert.equal(st(el), "done");
  // five replayed blocks: none runs
  for (let i = 0; i < 5; i++) { await mountBlock(after.r.frontend_action(P({ i }), { id: "h" + i, scope: "s7:1", live: false })); await wait(); }
  assert.equal(after.c.runs, 3);
  // a corrupt record is ignored, not a crash
  win.sessionStorage.setItem("nebula.agent.outcomes.v2", "{not json");
  const third = make();
  await mountBlock(third.r.frontend_action(P(), { id: "toolu_9", scope: "s3:1", live: true })); await wait();
  assert.equal(third.c.runs, 1);
  delete globalThis.sessionStorage;
});
test("reducer: live blocks carry session and turn, history blocks are replayed with the same ids (R116-06, R118-02)", () => {
  let s = ST.reduce(ST.initialState, { type: "session", id: "sess1" });
  s = ST.reduce(s, { type: "user_sent", text: "go" });
  s = ST.reduce(s, { type: "event", event: { type: "ui_block", id: "call_a", component: "frontend_action", props: { actionId: "x" } } });
  assert.deepEqual(s.entries.at(-1), { type: "ui_block", id: "call_a", component: "frontend_action", props: { actionId: "x" }, scope: "sess1:1", live: true });
  const t = ST.reduce(ST.initialState, { type: "user_sent", text: "go" });
  const h = ST.reduce(t, { type: "snapshot", detail: { id: "sess1", running: false, messages: [{ role: "user", text: "go" }, { role: "assistant", toolCalls: [{ id: "call_a", name: "render_ui", input: { component: "frontend_action", props: { actionId: "x" } } }, { id: "call_b", name: "other", input: {} }] }], pendingApprovals: [] } });
  assert.deepEqual(h.entries.filter((e) => e.type === "ui_block"), [{ type: "ui_block", id: "call_a", scope: "sess1:1", live: false, component: "frontend_action", props: { actionId: "x" } }]);
});
test("reducer: while the turn runs, a block that came during a drop is live once; never an older block, a block already shown, or another scope (R119-04)", () => {
  const calls = [{ id: "call_a", name: "render_ui", input: { component: "frontend_action", props: { actionId: "x" } } }];
  const snap = (s, running, id = "sess1", extra = []) => ST.reduce(s, { type: "snapshot", detail: { id, running, messages: [{ role: "user", text: "go" }, { role: "assistant", toolCalls: calls }, ...extra], pendingApprovals: [] } });
  const blocks = (s) => s.entries.filter((e) => e.type === "ui_block");
  let s = ST.reduce(ST.initialState, { type: "session", id: "sess1" });
  s = ST.reduce(s, { type: "user_sent", text: "go" });
  assert.equal(blocks(snap(s, true))[0].live, true, "running, same session and turn, never shown here: may run once");
  assert.equal(blocks(snap(s, false))[0].live, false, "the turn is over: history only");
  assert.equal(blocks(snap(s, true, "sess2"))[0].live, false, "another scope: never");
  const shown = ST.reduce(s, { type: "event", event: { type: "ui_block", id: "call_a", component: "frontend_action", props: { actionId: "x" } } });
  assert.equal(blocks(snap(shown, true)).at(-1).live, false, "a block this tab already showed is not started again");
  assert.equal(blocks(snap(snap(s, true), true)).at(-1).live, false, "a second snapshot does not make it live again");
  const older = ST.reduce(s, { type: "user_sent", text: "next" });
  assert.equal(blocks(ST.reduce(older, { type: "snapshot", detail: { id: "sess1", running: true, messages: [{ role: "user", text: "go" }, { role: "assistant", toolCalls: calls }, { role: "user", text: "next" }], pendingApprovals: [] } })).length, 0, "blocks before the last user message are not rebuilt");
});
test("catalog renders model text as text only and blocks unsafe links", async () => {
  const actions = mkActions().host;
  const r = BL.makeBlockRenderers({ components: new Map() }, actions);
  const evil = '<img src=x onerror="alert(1)"><script>alert(1)</script>';
  let h = await mountBlock(r.table({ columns: [evil], rows: [[evil, 2]] }));
  assert.equal(h.querySelector("img"), null); assert.equal(h.querySelector("script"), null);
  assert.ok(h.textContent.includes(evil), "shown literally");
  h = await mountBlock(r.callout({ text: evil, title: evil, tone: "warning" }));
  assert.equal(h.querySelector("img"), null);
  h = await mountBlock(r.link_list({ links: [{ title: "bad", url: "javascript:alert(1)" }, { title: "data", url: "data:text/html,x" }, { title: "ok", url: "https://example.com/a" }] }));
  const anchors = [...h.querySelectorAll("a")];
  assert.deepEqual(anchors.map((a) => a.getAttribute("href")), ["https://example.com/a"]);
  assert.equal(anchors[0].getAttribute("rel"), "noopener noreferrer");
  assert.equal(BL.safeUrl("JaVaScRiPt:1"), undefined); assert.equal(BL.safeUrl("//x.y"), undefined);
  h = await mountBlock(r.stat({ label: "n" })); // missing value
  assert.match(h.textContent, /Invalid props/);
  assert.equal(r.nonexistent, undefined, "unknown components are left to the JSON fallback");
});
test("frontend_action block: unknown action blocked, unsafe waits for a click, safe runs once", async () => {
  const { h, host, nav } = mkActions(reviewed("peek"));
  let safeRuns = 0;
  h.ctx.agent.registerAction({ id: "peek", schema: {}, safe: true, run: () => { safeRuns++; } });
  const r = BL.makeBlockRenderers({ components: new Map() }, host);
  let el = await mountBlock(r.frontend_action({ actionId: "exec", input: {} }));
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "blocked");
  el = await mountBlock(r.frontend_action({ actionId: "core.navigate", input: { path: "/x" }, reason: "to look" }));
  assert.equal(nav.length, 0, "must not run before the user clicks");
  const btn = [...el.querySelectorAll("button")].find((b) => b.textContent === "Run");
  await act(() => { realClick(btn); });
  await new Promise((r2) => setTimeout(r2, 5));
  assert.deepEqual(nav, ["/x"]);
  el = await mountBlock(r.frontend_action({ actionId: "ext.a.peek", input: {} }));
  await new Promise((r2) => setTimeout(r2, 5));
  assert.equal(safeRuns, 1);
  el = await mountBlock(r.frontend_action({ actionId: "core.navigate", input: { path: "/y" } }));
  const dismiss = [...el.querySelectorAll("button")].find((b) => b.textContent === "Dismiss");
  await act(() => { dismiss.click(); });
  assert.deepEqual(nav, ["/x"], "dismissed action does not run");
});

test("R165-01: the shell's navigate refuses `//host`, dot segments (also %2e) and backslashes, and keeps ordinary paths", async () => {
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(new URL("../../shell/app.ts", import.meta.url), "utf8");
  const line = src.split("\n").find((l) => l.includes("const isOwnPath"));
  assert.ok(line, "the own path guard is in shell/app.ts (R167-02: navigate and the nav links both use it)");
  assert.ok(src.split("\n").some((l) => l.includes("if (!isOwnPath(path)) throw new Error(\"navigate: path must be")), "navigate uses the guard");
  assert.ok(src.includes("if (isOwnPath(route)) a.href = base + route"), "a nav link is built from an own path only");
  assert.ok(line.includes('path.startsWith("/") && !path.startsWith("//")'), "absolute and not scheme-relative");
  const re = /&& !(\/.+\/i)\.test\(path\)/.exec(line);
  assert.ok(re, "the dot segment test is in the guard");
  const dots = new Function("return " + re[1])();
  for (const p of ["/..//evil.example", "/a/%2e%2e//e.com", "/a/%2E%2e/b", "/a/./b", "/a/..", "/a/.?x", "/a\\b", "/a/..#f"]) assert.ok(dots.test(p), p);
  for (const p of ["/", "/explorer?q=a..b", "/a/..y", "/a/.b", "/a/...", "/a/%2eb"]) assert.ok(!dots.test(p), p);
});

// R190-01: approval and run buttons in the agent dock act only on a real (trusted) click; a script's click() does nothing.
test("approval buttons ignore a script click and answer a real click (R190-01)", async () => {
  const AP = await load("shell/agent/approval.tsx");
  const got = [];
  const el = await mountBlock(AP.ApprovalCard({ approvalId: "a1", action: "ext.install", onDecide: (...a) => got.push(a) }));
  const btn = (t) => [...el.querySelectorAll("button")].find((b) => b.textContent === t);
  await act(() => { for (const t of ["Approve", "Deny", "Approve for session"]) { btn(t).click(); btn(t).dispatchEvent(new win.MouseEvent("click", { bubbles: true })); } });
  assert.deepEqual(got, [], "synthetic clicks decide nothing");
  await act(() => { realClick(btn("Approve")); });
  assert.deepEqual(got, [["a1", "approve", "once"]]);
  await act(() => { realClick(btn("Approve for session")); realClick(btn("Deny")); });
  assert.deepEqual(got.slice(1), [["a1", "approve", "session"], ["a1", "deny", "once"]]);
});
test("a frontend action's Run button ignores a script click (R190-01)", async () => {
  const { host, nav } = mkActions();
  const r = BL.makeBlockRenderers({ components: new Map() }, host);
  const el = await mountBlock(r.frontend_action({ actionId: "core.navigate", input: { path: "/z" } }));
  const run = [...el.querySelectorAll("button")].find((b) => b.textContent === "Run");
  await act(() => { run.click(); }); await new Promise((r2) => setTimeout(r2, 5));
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "pending", "a script click does not run it");
  assert.deepEqual(nav, [], "nothing navigated");
  await act(() => { realClick([...el.querySelectorAll("button")].find((b) => b.textContent === "Run")); }); await new Promise((r2) => setTimeout(r2, 5));
  assert.deepEqual(nav, ["/z"], "a real click runs it");
});

// ---------- R196-02: the nav list and route owner survive a bad entry ----------
test("nav-safe: entries with Symbol, number or object route/order/id/title are left out, named once, and never throw in sort or owner match (R196-02)", async () => {
  const NS = await load("shell/nav-safe.ts");
  NS._resetReported();
  const logs = [];
  const good = { id: "g", title: "Good", route: "/good", ext: "a.b", order: 5 };
  const bad = [
    { ...good, id: "s1", route: Symbol("r") }, { ...good, id: "s2", order: Symbol("o") }, { ...good, id: "s3", route: 7 }, { ...good, id: "s4", route: {} },
    { ...good, id: "s5", order: {} }, { ...good, id: "s6", order: NaN }, { ...good, id: "s7", title: Symbol("t") }, { ...good, id: Symbol("i") }, { ...good, id: "s9", route: "nope" },
    { ...good, id: "s10", ext: 5 },
    { id: "s11", title: "x", ext: "a.b", get route() { throw new Error("getter boom"); } },
  ];
  const list = [good, ...bad, { ...good, id: "h", title: "Another", route: "/good/sub", order: 1 }];
  for (let i = 0; i < 3; i++) {
    const usable = NS.usableNav(list, (m) => logs.push(m));
    assert.deepEqual(NS.sortNav(usable).map((n) => n.id), ["h", "g"]);
    assert.equal(NS.ownerRouteOf([...list.map((n) => { try { return n.route; } catch { return "/x"; } }), Symbol("q")], "/good/sub/deep", (r, p) => p === r || (r !== "/" && p.startsWith(r + "/"))), "/good/sub");
  }
  assert.equal(logs.length, bad.length, "each failing entry is logged once, not once per render");
  assert.ok(logs.every((m) => typeof m === "string" && m.includes("left out")));
});


// ---------- R196-03: what the panel shows is what is sent, and the mask sees the data that is sent ----------
test("context: toJSON, getter and Proxy snapshots are frozen after a JSON round trip and masked; displayed and sent are byte-identical (R196-03)", () => {
  let reads = 0;
  const viaToJSON = { toJSON() { return { rows: "benign", password: "hunter2", nested: { api_key: "k-123" } }; }, rows: "benign-own" };
  const viaGetter = { get rows() { reads++; return reads === 1 ? "first" : "later"; }, get token() { return "tok-getter"; }, fn() { return 1; } };
  const viaProxy = new Proxy({ a: 1 }, { get(t, k) { if (k === "toJSON") return undefined; if (k === "secret") return "px-secret"; reads++; return Reflect.get(t, k) ?? "x" + reads; }, ownKeys() { return ["a", "secret"]; }, getOwnPropertyDescriptor(t, k) { return { value: 1, enumerable: true, configurable: true, writable: true }; } });
  const mk = (snap) => ({ contexts: new Map([["e:k", { extensionId: "e", key: "k", snapshot: snap, sensitive: false }]]), providers: new Map() });
  for (const [name, snap] of [["toJSON", viaToJSON], ["getter", viaGetter], ["Proxy", viaProxy]]) {
    const { sent, entries } = CX.buildContextParts({ path: "/", query: "", registry: mk(snap), actions: [], components: [], sendPageData: true });
    const wire = JSON.stringify(sent);
    assert.ok(!/hunter2|k-123|tok-getter|px-secret/.test(wire), name + ": a secret in the data that is sent is masked: " + wire);
    const shown = entries.find((e) => e.id === "extensions.e:k");
    assert.equal(shown.json, JSON.stringify(sent.extensions["e:k"], null, 2), name + ": displayed JSON is the sent value, byte for byte");
    assert.equal(JSON.stringify(sent), JSON.stringify(JSON.parse(wire)), name + ": sending twice gives the same bytes (no toJSON or getter left)");
    assert.equal(JSON.stringify(sent), wire);
    assert.equal(typeof sent.extensions["e:k"].toJSON, "undefined");
  }
  const t = CX.buildContextParts({ path: "/", query: "", registry: mk(viaToJSON), actions: [], components: [], sendPageData: true }).sent.extensions["e:k"];
  assert.equal(t.rows, "benign"); assert.equal(t.password, "***"); assert.equal(t.nested.api_key, "***");
});

test("context: a provider result with toJSON is frozen and masked the same way; a snapshot that cannot be serialised is replaced, not thrown (R196-03)", () => {
  const cyc = {}; cyc.self = cyc;
  const reg = { contexts: new Map([["e:c", { extensionId: "e", key: "c", snapshot: cyc, sensitive: false }]]),
    providers: new Map([["e:p", { extensionId: "e", id: "p", sensitive: false, provide: () => ({ toJSON: () => ({ password: "hunter2", ok: 1 }) }) }]]) };
  const { sent, entries } = CX.buildContextParts({ path: "/", query: "", registry: reg, actions: [], components: [], sendPageData: true });
  assert.ok(!JSON.stringify(sent).includes("hunter2"));
  assert.equal(sent.extensions["e:p"].ok, 1); assert.equal(sent.extensions["e:p"].password, "***");
  assert.equal(typeof sent.extensions["e:c"], "string");
  assert.equal(entries.find((e) => e.id === "extensions.e:p").json, JSON.stringify(sent.extensions["e:p"], null, 2));
});

// ---------- R197-02: the message, the "went with it" summary and the chips are one build ----------
test("context: prepareMessage builds once; the summary is derived from the object that is sent, and the controller sends that very object (R197-02)", async () => {
  let calls = 0;
  const reg = { contexts: new Map(), providers: new Map([["e:p", { extensionId: "e", id: "p", sensitive: false, provide: () => ({ n: ++calls }) }]]) };
  const input = { path: "/", query: "", registry: reg, actions: [], components: [], sendPageData: true };
  const msg = CX.prepareMessage(input, { page: "Home" });
  assert.equal(calls, 1, "one provider run per message");
  assert.equal(msg.sent.extensions["e:p"].n, 1);
  const shown = msg.entries.find((e) => e.id === "extensions.e:p");
  assert.equal(shown.json, JSON.stringify(msg.sent.extensions["e:p"], null, 2));
  assert.ok(msg.summary.sent.includes(shown.label));
  assert.equal(msg.summary.pageData, true);
  let wire;
  const fc = fakeClient({ send: async (_i, _t, c, on) => { wire = c; on({ type: "done" }); return "done"; } });
  let getContextCalls = 0;
  const c = CT.createController({ client: fc, getContext: () => (getContextCalls++, { other: true }) });
  await c.send("hi", msg.sent);
  assert.equal(wire, msg.sent, "the wire body is the object the summary was made from");
  assert.equal(getContextCalls, 0);
  assert.equal(calls, 1);
  await c.send("again"); // no prepared object: built at send time
  assert.equal(getContextCalls, 1);
});

// R197-01: the second line of defence in the shell; a manifest that got past the server caps cannot fill the sidebar.
test("usableNav: at most 24 entries per extension and long strings are clipped or skipped (R197-01)", async () => {
  const NS = await load("shell/nav-safe.ts");
  NS._resetReported();
  const logs = [];
  const mk = (ext, n) => Array.from({ length: n }, (_, i) => ({ id: "n" + i, title: "T" + i, route: "/" + ext + i, ext }));
  const out = NS.usableNav([...mk("a.b", 100), ...mk("c.d", 3)], (m) => logs.push(m));
  assert.equal(out.filter((n) => n.ext === "a.b").length, 24);
  assert.equal(out.filter((n) => n.ext === "c.d").length, 3, "another extension keeps its own entries");
  assert.equal(logs.length, 1, "the overflow is logged once: " + logs.join("|"));
  const long = NS.usableNav([{ id: "x", title: "t".repeat(2000), route: "/x", ext: "e.f" }, { id: "y", title: "ok", route: "/" + "r".repeat(500), ext: "e.f" }], () => {});
  assert.equal(long.length, 1, "a route over 200 is skipped");
  assert.ok(long[0].title.length <= 120, "a long title is clipped");
});

// ---------- X25.p50-1: the "Last message" line is plain sentences ----------
test("context: lastMessageText reads as sentences (all sent, shortened to the page, some withheld, none) and never lists an item as sent and withheld (X25.p50-1)", () => {
  const mk = (over) => ({ sent: [], withheld: [], bytes: 0, pageData: false, kinds: [], shortened: false, ...over });
  assert.equal(CX.lastMessageText(mk({ sent: ["Metrics", "Trace state"], kinds: ["page", "ext"], bytes: 120 })),
    "Last message sent the Metrics page and the Trace state extension data (120 B).");
  const cut = CX.lastMessageText(mk({ sent: ["Metrics"], kinds: ["page"], withheld: ["Metrics", "Trace state"], shortened: true, bytes: 38 }));
  assert.equal(cut, "Last message sent the Metrics page (38 B). The context was too large, so the agent got only the page. Left out: the Metrics extension data and the Trace state extension data.");
  assert.ok(!/Notice that/.test(cut));
  assert.equal(CX.lastMessageText(mk({ sent: ["Metrics"], kinds: ["page"], withheld: ["Trace state"] })), "Last message sent the Metrics page. Left out: the Trace state extension data.");
  assert.equal(CX.lastMessageText(mk({})), "Last message sent nothing extra.");
});
test("context: prepareMessage marks a shortened context and keeps the notice out of the sent names (X25.p50-1)", () => {
  const big = "x".repeat(60000), query = "q=" + big;
  const reg = { contexts: new Map(), providers: new Map([["e:p", { extensionId: "e", id: "p", sensitive: false, provide: () => ({ big }) }]]) };
  const { summary } = CX.prepareMessage({ path: "/", query, registry: reg, actions: [], components: [], sendPageData: true }, { page: "Metrics" });
  assert.equal(summary.shortened, true);
  assert.ok(!summary.sent.some((s) => /Notice/.test(s)));
  assert.deepEqual(summary.kinds, ["page"]);
});

test("context: an extension snapshot replaced by the omitted marker is reported as left out, and the wire and the summary agree (R200-03)", () => {
  const ctx = (key, n) => [key, { extensionId: "e", key, sensitive: false, snapshot: { v: "y".repeat(n) } }];
  for (const n of [9000, 200000]) {
    const reg = { contexts: new Map([ctx("k", n), ctx("m", n)]), providers: new Map() };
    const { sent, summary } = CX.prepareMessage({ path: "/", registry: reg, actions: [], components: [], sendPageData: true }, { page: "Metrics" });
    assert.equal(sent.extensions["e:k"], "(omitted: too large)");
    assert.equal(sent.extensions["e:m"], "(omitted: too large)");
    assert.deepEqual(summary.sent, ["Metrics"]);
    assert.deepEqual(summary.withheld, ["K", "M"]);
    assert.equal(summary.shortened, true);
    const t = CX.lastMessageText(summary);
    assert.ok(!/K extension data and the M extension data \(/.test(t) && /Left out: the K extension data and the M extension data\./.test(t), t);
    assert.ok(!/only the page/.test(t), t);
  }
});
test("chromeTitle strips control and bidi characters and never throws (R200-01, R200-02)", async () => {
  const NS = await load("shell/nav-safe.ts");
  assert.equal(NS.chromeTitle("Set\u202Etings\u0007\n"), "Settings");
  assert.equal(NS.chromeTitle(Symbol("x")), "");
  assert.equal(NS.chromeTitle({ type: "div" }), "");
  assert.equal(NS.chromeTitle("a".repeat(5e6)).length, 120);
});

test("R201-05: nav titles lose every invisible and bidi character (allow list), so each surface draws clean text", async () => {
  const NS = await load("shell/nav-safe.ts");
  const dirty = "Set\u061c\u202E\u00ad\u3164\u115f\u{e0041}\u034f\u180e\ufff9\u200btings";
  assert.equal(NS.chromeTitle(dirty), "Settings");
  const out = NS.usableNav([{ id: "x", title: dirty, route: "/x", ext: "e.f" }], () => {});
  assert.equal(out[0].title, "Settings", "usableNav cleans once for every surface");
  assert.equal(NS.usableNav([{ id: "y", title: "Caf\u00e9 \u65e5\u672c \u{1F600}", route: "/y", ext: "e.f" }], () => {})[0].title, "Caf\u00e9 \u65e5\u672c \u{1F600}", "honest text stays");
});

test("context: the line above the last message uses the same plain names as the Last message line (X25.p52-2)", () => {
  const e = (id, label, sent) => ({ id, label, sent, bytes: 1, preview: "" });
  const line = CX.contextSummary([e("route", "/metrics", true), e("extensions.nebula.metrics:view", "Metrics", false), e("extensions.nebula.trace:state", "Trace state", false)]);
  assert.equal(line, "Sent to the model: page (/metrics). Withheld: the Metrics extension data, the Trace state extension data");
  assert.doesNotMatch(line, /metrics, trace state/);
  const last = CX.lastMessageText({ sent: ["Metrics"], kinds: ["page"], withheld: ["Metrics", "Trace state"], shortened: false, bytes: 0, pageData: true });
  for (const n of ["the Metrics extension data", "the Trace state extension data"]) assert.ok(line.includes(n) && last.includes(n), n);
  assert.equal(CX.contextSummary([]), "Sent to the model: nothing about the page");
});
