// The Metrics extension's agent extension points (M2g) against the real host: every registration is declared in nebula.json and gated by
// agent:contribute; the PromQL tool is read-only, runs through the user's own API calls and is audited without its input; the chart renderer
// validates its props and draws; a scripted model finds and uses the tool from the page context alone.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, mkdirSync, rmSync, readFileSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { Window } from "happy-dom";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const win = new Window({ url: "http://localhost/" });
for (const k of ["document", "Node", "Element", "HTMLElement", "HTMLInputElement", "HTMLTextAreaElement", "HTMLSelectElement", "Event", "KeyboardEvent", "MouseEvent", "CSSStyleSheet", "requestAnimationFrame"]) {
  try { globalThis[k] = win[k]; } catch { /* read-only */ }
}
globalThis.window = win;
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/metrics-agent-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
async function load(entry) {
  const outfile = join(out, entry.replace(/[\\/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui/charts": join(root, "packages/ui/src/charts.ts"), "@nebula/ui/data": join(root, "packages/ui/src/data.ts"), "@nebula/ui": join(root, "packages/ui/src/index.ts"), "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, external: ["happy-dom", "preact", "preact/*"] });
  return import(pathToFileURL(outfile).href);
}
const HOST = await load("packages/sdk/src/host.ts");
const AC = await load("shell/agent/actions.ts");
const CX = await load("shell/agent/context.ts");
const BL = await load("shell/agent/blocks.tsx");
const SL = await load("shell/agent/slash.ts");
const EXT = await load("extensions/metrics/web/src/index.ts");
const { render } = await import("preact");
const { act } = await import("preact/test-utils");
const manifest = JSON.parse(readFileSync(join(root, "extensions/metrics/nebula.json"), "utf8"));

const T0 = Date.parse("2026-12-26T10:00:00Z");
const promResponse = (n) => ({ frames: ["a", "b"].map((s, k) => ({ name: `x{service="${s}"}`, fields: [{ name: "time", type: "time" }, { name: "value", type: "number", labels: { service: s } }],
  values: [Array.from({ length: n }, (_, i) => new Date(T0 + i * 60000).toISOString()), Array.from({ length: n }, (_, i) => i * (k + 1))], meta: { shape: "timeseries" } })) });
const calls = [];
const fetchImpl = async (url, init = {}) => {
  const path = String(url).replace(/^https?:\/\/[^/]+/, "");
  calls.push({ path, method: init.method ?? "GET", body: init.body ? JSON.parse(init.body) : undefined, headers: init.headers });
  const json = (b, s = 200) => new Response(JSON.stringify(b), { status: s });
  if (path === "/v1/datasources" || path.startsWith("/v1/datasources?")) return json({ items: [{ id: "p1", name: "Prom", type: "prometheus", default: true, queryLanguages: ["promql"], capabilities: ["metrics"] }] });
  if (path === "/v1/query") return /boom/.test(init.body) ? json({ code: "invalid_argument", message: "parse error" }, 400) : json(promResponse(5));
  return json({ items: [] });
};
const mount = (perms = ["datasource:*", "kv", "agent:contribute"], reg = HOST.newRegistry()) => {
  const bus = HOST.newBus(); const events = [];
  bus.on("core.agent.audit", (e) => events.push(e));
  const h = HOST.createHostContext({ extension: { id: "nebula.metrics", version: "1" }, grantedPermissions: perms, declared: manifest.contributes.agent, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: reg, bus, navigate: () => {}, notify: () => {}, fetchImpl });
  return { reg, h, events };
};
const mountBlock = async (vnode) => { const host = win.document.createElement("div"); win.document.body.append(host); await act(() => { render(vnode, host); }); return host; };
// the block's root is closed in the product (H-9); the test environment opens it so it can look inside
{ const attach = win.HTMLElement.prototype.attachShadow; win.HTMLElement.prototype.attachShadow = function (init) { return attach.call(this, { ...init, mode: "open" }); }; }
const inner = (el) => el.querySelector("[data-ext-block]")?.shadowRoot?.textContent ?? "";
const wait = (n = 30) => new Promise((r) => setTimeout(r, n));

test("registers its tool, renderer and slash command (all declared in the manifest); without agent:contribute activation is refused", async () => {
  const { reg, h } = mount();
  const d = await EXT.default.activate(h.ctx);
  assert.ok(reg.actions.has("nebula.metrics.promql_query"));
  assert.equal(reg.actions.get("nebula.metrics.promql_query").safe, true, "read-only tools run without asking");
  assert.ok(reg.components.has("nebula.metrics.chart"));
  assert.ok(reg.slash.has("nebula.metrics.promql") || [...reg.slash.keys()].some((k) => k.endsWith("promql")));
  // page commands exist as agent actions (they become ext.nebula.metrics.<name> commands)
  for (const id of ["set-query", "run", "zoom", "share-link", "copy-promql", "save-query"]) assert.ok(reg.actions.has("nebula.metrics." + id), id);
  assert.equal(reg.actions.get("nebula.metrics.save-query").safe, false, "saving is confirmed by a person");
  assert.equal(reg.actions.get("nebula.metrics.delete-saved").safe, false);
  assert.equal(reg.actions.get("nebula.metrics.run").safe, true);
  d.dispose(); h.dispose();
  assert.equal(reg.actions.size, 0);
  const denied = mount(["datasource:*", "kv"]);
  await assert.rejects(async () => { await EXT.default.activate(denied.h.ctx); }, /agent:contribute/);
});

test("the tool runs through the user's own API call, is audited without its input, and refuses a bad input before the network", async () => {
  const { reg, h, events } = mount();
  await EXT.default.activate(h.ctx);
  calls.length = 0;
  const tool = reg.actions.get("nebula.metrics.promql_query");
  const r = await tool.run({ expr: "secret_metric_name", from: "now-6h" }, new AbortController().signal);
  assert.equal(r.seriesCount, 2);
  assert.deepEqual(calls.filter((c) => c.path === "/v1/query").map((c) => [c.body.language, c.body.mode, c.body.timeRange, c.body.maxRows]), [["promql", "range", { from: "now-6h", to: "now" }, 500]]);
  assert.ok(!JSON.stringify(reg.audit).includes("secret_metric_name"), "inputs are not audited");
  assert.ok(reg.audit.map((a) => `${a.kind}:${a.name}:${a.event}`).includes("tool:promql_query:ran"));
  assert.ok(events.some((e) => e.event === "ran"));
  const host = AC.createActionHost({ registry: reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const el = await mountBlock(BL.makeBlockRenderers(reg, host).frontend_action({ actionId: "nebula.metrics.promql_query", input: { expr: 5 } }));
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "blocked");
  const n = calls.filter((c) => c.path === "/v1/query").length;
  await assert.rejects(() => tool.run({ expr: "boom" }, new AbortController().signal), /parse error/);
  assert.equal(calls.filter((c) => c.path === "/v1/query").length, n + 1, "the failing query reached the API once");
});

test("scripted model: sees the tool and the chart component in the context, calls the tool by its description, then shows a chart", async () => {
  const { reg, h } = mount();
  await EXT.default.activate(h.ctx);
  const host = AC.createActionHost({ registry: reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const ctxOf = () => CX.buildContext({ path: "/x", query: "", registry: reg, actions: host.list(), components: BL.componentNames(reg) });
  const c = ctxOf();
  const tool = c.frontendActions.find((a) => /PromQL/i.test(a.description) && /summary per series/i.test(a.description));
  assert.ok(tool, "tool visible to the model");
  assert.ok(c.uiComponents.includes("ext:nebula.metrics.chart"));
  const r = BL.makeBlockRenderers(reg, host);
  let el = await mountBlock(r.frontend_action({ actionId: tool.id, input: { expr: "rate(x[5m])", mode: "range" } }));
  await wait();
  assert.match(el.textContent, /done/);
  // the chart renderer: ready series are drawn without any request, an expression is queried by the block itself
  calls.length = 0;
  el = await mountBlock(r["ext:nebula.metrics.chart"]({ title: "Traffic", series: [{ name: "a", points: [[T0, 1], [T0 + 60000, 2], [T0 + 120000, 3]] }], unit: "reqps" }));
  await wait();
  assert.ok(el.querySelector("[data-ext-block='nebula.metrics.chart']"));
  assert.equal(calls.filter((x) => x.path === "/v1/query").length, 0);
  assert.ok(inner(el).includes("Traffic"));
  assert.ok(el.querySelector("[data-ext-block]").shadowRoot.querySelector("svg[data-testid=plot]"), "the chart is drawn in the block's own shadow root");
  el = await mountBlock(r["ext:nebula.metrics.chart"]({ expr: "rate(x[5m])", title: "By service" }));
  await wait(60);
  assert.equal(calls.filter((x) => x.path === "/v1/query").length, 1);
  assert.match(inner(el), /By service/);
  el = await mountBlock(r["ext:nebula.metrics.chart"]({ expr: "boom" }));
  await wait(60);
  assert.match(inner(el), /parse error/);
  el = await mountBlock(r["ext:nebula.metrics.chart"]({ expr: 5 }));
  assert.match(el.textContent, /Invalid props/);
  el = await mountBlock(r["ext:nebula.metrics.chart"]({ kind: "pie" }));
  assert.match(el.textContent, /Invalid props/);
});

test("the /promql slash command returns a short summary or the reason it failed", async () => {
  const { reg, h } = mount();
  await EXT.default.activate(h.ctx);
  const cmd = [...reg.slash.entries()].find(([k]) => k.endsWith("promql"))[1];
  assert.match(await cmd.run("rate(x[5m])", { ask() {} }), /^2 series:/);
  assert.match(await cmd.run("boom", { ask() {} }), /^PromQL failed: parse error/);
  assert.match(await cmd.run("  ", { ask() {} }), /^Usage/);
  void SL;
});
