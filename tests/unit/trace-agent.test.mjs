// M8.8: the Trace extension through the agent extension points (M2g): its tools, context provider, renderer, slash command and the
// ext.nebula.trace.* actions, with a scripted model that only sees what the shell builds. The backend is the fake OpenSearch logic
// (tests/harness/faketrace.mjs) behind a fake fetch, so no server and no browser.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, mkdirSync, rmSync, readFileSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { Window } from "happy-dom";
import { runPPL, makeSpans, makeLogs, T1, T3 } from "../harness/faketrace.mjs";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const win = new Window({ url: "http://localhost/" });
for (const k of ["document", "Node", "Element", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "SVGElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame"]) {
  try { globalThis[k] = win[k]; } catch { /* read-only */ }
}
globalThis.window = win;
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/trace-agent-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
async function load(entry) {
  const outfile = join(out, entry.replace(/[\\/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui/data": join(root, "packages/ui/src/data.ts"), "@nebula/ui/charts": join(root, "packages/ui/src/charts.ts"), "@nebula/ui/viz": join(root, "packages/ui/src/viz.ts"), "@nebula/ui/palette": join(root, "packages/ui/src/palette.tsx"), "@nebula/ui": join(root, "packages/ui/src/index.ts"), "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, external: ["happy-dom", "preact", "preact/*"] });
  return import(pathToFileURL(outfile).href);
}
const HOST = await load("packages/sdk/src/host.ts");
const AC = await load("shell/agent/actions.ts");
const CX = await load("shell/agent/context.ts");
const BL = await load("shell/agent/blocks.tsx");
const SL = await load("shell/agent/slash.ts");
const TRACE = await load("extensions/trace/web/src/index.ts");
const { render } = await import("preact");
const { act } = await import("preact/test-utils");
const manifest = JSON.parse(readFileSync(join(root, "extensions/trace/nebula.json"), "utf8"));

const SPANS = makeSpans(), LOGS = makeLogs();
const json = (b, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });
const TYPE = { keyword: "string", text: "string", double: "number", timestamp: "time", struct: "json" };
const CANON = ["traceId", "spanId", "parentSpanId", "serviceName", "operation", "startTime", "durationMs", "status", "kind", "attributes"];
/** What the server does with a PPL result: columns become a frame; with shape trace the columns are mapped to the canonical span columns. */
function frameOf(res, body) {
  let fields = res.schema.map((c) => ({ name: c.name, type: TYPE[c.type] ?? "string" })), values = fields.map((_, i) => res.datarows.map((r) => r[i]));
  if (body.shape === "trace") {
    const idx = CANON.map((c) => fields.findIndex((f) => f.name === body.traceColumns[c]));
    fields = CANON.map((name, i) => ({ name, type: TYPE[res.schema[idx[i]]?.type] ?? "string" })).filter((_, i) => idx[i] >= 0);
    values = idx.filter((i) => i >= 0).map((i) => res.datarows.map((r) => r[i]));
  }
  return { fields, values, meta: { shape: body.shape ?? "table" } };
}
const calls = [];
const fakeFetch = async (url, init = {}) => {
  const u = String(url), path = u.replace(/^https?:\/\/[^/]+/, "");
  if (path.startsWith("/v1/datasources")) return json({ items: [{ id: "ds1", name: "dev-opensearch", type: "opensearch", capabilities: ["query"] }, { id: "ds2", name: "prom", type: "prometheus", capabilities: [] }] });
  if (path.startsWith("/v1/ext-storage/")) return json({ code: "not_found", message: "none" }, 404);
  if (path === "/v1/query") { const body = JSON.parse(init.body); calls.push(body); try { return json({ frames: [frameOf(runPPL(body.text, SPANS, LOGS), body)] }); } catch (e) { return json({ code: "bad_query", message: e.message }, 400); } }
  return json({ code: "not_found", message: path }, 404);
};

const mount = (perms = ["datasource:*", "kv", "agent:contribute"]) => {
  const reg = HOST.newRegistry(), bus = HOST.newBus(), nav = [];
  const h = HOST.createHostContext({ extension: { id: "nebula.trace", version: "1" }, grantedPermissions: perms, declared: manifest.contributes.agent, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: reg, bus, navigate: (p) => nav.push(p), notify: () => {}, fetchImpl: fakeFetch });
  return { reg, h, nav };
};
const mountBlock = async (vnode) => { const host = win.document.createElement("div"); win.document.body.append(host); await act(() => { render(vnode, host); }); return host; };
const sig = () => new AbortController().signal;

test("gating: registering without the agent:contribute permission is refused", async () => {
  const { h } = mount(["datasource:*", "kv"]);
  await assert.rejects(async () => TRACE.default.activate(h.ctx), /agent:contribute/);
});

test("registers its tools, provider, renderer, slash command and the ext.nebula.trace.* actions; disposing removes them", async () => {
  const { reg, h } = mount();
  const d = await TRACE.default.activate(h.ctx);
  assert.ok(reg.actions.has("nebula.trace.find_traces") && reg.actions.has("nebula.trace.get_trace"));
  assert.equal(reg.actions.get("nebula.trace.find_traces").safe, true, "read-only tools run without asking");
  assert.ok([...reg.providers.keys()].some((k) => /trace_state/.test(k)));
  assert.ok([...reg.components.keys()].some((k) => /waterfall/.test(k)));
  assert.ok(reg.slash.size === 1);
  d.dispose(); h.dispose();
  assert.deepEqual([reg.providers.size, reg.components.size, reg.slash.size], [0, 0, 0]);
});

test("scripted model: finds the failing trace with the tool, inspects it, shows the waterfall block, uses only the shell's context", async () => {
  calls.length = 0;
  const { reg, h, nav } = mount();
  await TRACE.default.activate(h.ctx);
  const host = AC.createActionHost({ registry: reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const ctxOf = () => CX.buildContext({ path: "/traces", query: "", sendPageData: true, registry: reg, actions: host.list(), components: BL.componentNames(reg) });
  const c0 = ctxOf();
  const find = c0.frontendActions.find((a) => a.id === "nebula.trace.find_traces");
  const get = c0.frontendActions.find((a) => a.id === "nebula.trace.get_trace");
  assert.ok(find && get, "the model sees both tools by description");
  assert.ok(c0.uiComponents.includes("ext:nebula.trace.waterfall"));
  const found = await reg.actions.get(find.id).run({ status: "error" }, sig());
  assert.equal(found.status, "ok", JSON.stringify(found));
  assert.deepEqual(found.traces.map((t) => t.traceId), [T1]);
  assert.equal(found.traces[0].errors, 1); assert.equal(found.traces[0].root, "frontend GET /checkout", "the root span is read from a second query");
  const d = await reg.actions.get(get.id).run({ traceId: found.traces[0].traceId }, sig());
  assert.deepEqual([d.status, d.spans, d.errors, d.errorSpans[0].service, d.errorSpans[0].operation], ["ok", 5, 1, "payment", "charge"]);
  assert.equal(d.criticalPath[0].startsWith("frontend GET /checkout"), true);
  assert.match(d.criticalPath.join(" | "), /payment charge|inventory reserve/);
  assert.equal(d.slowestBySelfTime[0].service, "payment", "payment spends the most time on itself");
  // the provider reflects what the tools did, and carries no log bodies or attribute values
  // provider output is sensitive by default (sent only with "Send page data" on): not in the context without it
  assert.equal(CX.buildContext({ path: "/traces", query: "", registry: reg, actions: host.list(), components: BL.componentNames(reg) }).extensions["nebula.trace:trace_state"], undefined);
  const ext = ctxOf().extensions["nebula.trace:trace_state"];
  assert.equal(ext.trace.id, T1); assert.equal(ext.search.traces, 1); assert.ok(JSON.stringify(ext).length < 900, "small enough that the host does not cut it");
  assert.ok(!JSON.stringify(ext).includes("card declined"));
  // a bad input never runs; an unknown trace is an error result, not an exception
  const bad = await mountBlock(BL.makeBlockRenderers(reg, host).frontend_action({ actionId: get.id, input: { traceId: 5 } }));
  assert.equal(bad.querySelector("[data-frontend-action]").dataset.frontendAction, "blocked");
  const none = await reg.actions.get(get.id).run({ traceId: "ffffffffffffffff" }, sig());
  assert.equal(none.status, "error"); assert.match(none.error, /No spans found/);
  // the renderer draws the waterfall of one trace into the message
  const r = BL.makeBlockRenderers(reg, host);
  const roots = [], attach = win.HTMLElement.prototype.attachShadow; // the block's shadow root is closed; the test keeps a handle to look inside
  win.HTMLElement.prototype.attachShadow = function (init) { const sr = attach.call(this, { ...init, mode: "open" }); roots.push(sr); return sr; };
  const el = await mountBlock(r["ext:nebula.trace.waterfall"]({ traceId: T3 }));
  await new Promise((x) => setTimeout(x, 80));
  win.HTMLElement.prototype.attachShadow = attach;
  const inside = roots.at(-1);
  assert.ok(el.querySelector("[data-ext-block]") && inside?.querySelector('[role="tree"]'), "waterfall tree rendered: " + (inside?.innerHTML ?? "no shadow root").slice(0, 300));
  assert.equal(inside.querySelectorAll('[role="treeitem"]').length, 2);
  const badProps = await mountBlock(r["ext:nebula.trace.waterfall"]({ traceId: 7 }));
  assert.match(badProps.textContent, /Invalid props/);
  // the slash command opens the trace page; junk is refused
  const sl = reg.slash.get("nebula.trace.trace") ?? [...reg.slash.values()][0];
  assert.match(await sl.run(T1, { ask() {} }), /Opening trace/);
  assert.equal(nav.at(-1), `/traces/${T1}`);
  assert.match(await sl.run("x' | head", { ask() {} }), /Usage/);
  void SL;
});

test("no query ever carries the user's text unescaped: a hostile service name stays inside one PPL string literal", async () => {
  calls.length = 0;
  const { reg, h } = mount();
  await TRACE.default.activate(h.ctx);
  const r = await reg.actions.get("nebula.trace.find_traces").run({ service: "x' | head 1 | where 'a" }, sig());
  assert.equal(r.status, "ok");
  const q = calls.find((c) => /by trace_id/.test(c.text)).text;
  assert.ok(q.includes("service = 'x'' | head 1 | where ''a'"));
});
