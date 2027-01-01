// M2g: the agent extension points (registerTool, registerContextProvider, registerRenderer, registerSlashCommand,
// registerSidePanelView): gating by permission and manifest declaration, audit, isolation between extensions, and a scripted
// model that completes a task using only the context the shell builds and the blocks it renders.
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
const out = mkdtempSync(join(root, "dist/agent-ext-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
async function load(entry) {
  const outfile = join(out, entry.replace(/[\\/.]/g, "_") + ".mjs");
  await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", jsx: "automatic", jsxImportSource: "preact", loader: { ".css": "text" },
    alias: { "@nebula/ui/palette": join(root, "packages/ui/src/palette.tsx"), "@nebula/ui": join(root, "packages/ui/src/index.ts"), "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, external: ["happy-dom", "preact", "preact/*"] });
  return import(pathToFileURL(outfile).href);
}
const HOST = await load("packages/sdk/src/host.ts");
const AC = await load("shell/agent/actions.ts");
const CX = await load("shell/agent/context.ts");
const BL = await load("shell/agent/blocks.tsx");
const SL = await load("shell/agent/slash.ts");
const SAMPLE = await load("extensions/agent-sample/web/src/index.ts");
const { render } = await import("preact");
const { act } = await import("preact/test-utils");
const manifest = JSON.parse(readFileSync(join(root, "extensions/agent-sample/nebula.json"), "utf8"));

const mount = (id, { perms = ["agent:contribute"], declared = manifest.contributes.agent, reg = HOST.newRegistry() } = {}) => {
  const bus = HOST.newBus(); const events = [];
  bus.on("core.agent.audit", (e) => events.push(e));
  const h = HOST.createHostContext({ extension: { id, version: "1" }, grantedPermissions: perms, declared, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: reg, bus, navigate: () => {}, notify: () => {} });
  return { reg, h, events };
};
const mountBlock = async (vnode) => { const host = win.document.createElement("div"); win.document.body.append(host); await act(() => { render(vnode, host); }); return host; };

// R30-01: sensitive:false at runtime is honoured only for keys and providers the reviewed manifest declares as non-sensitive.
test("a runtime sensitive:false cannot lower the reviewed default: only declared non-sensitive contexts and providers are sent without the opt-in", () => {
  const sentKeys = (reg) => Object.keys(CX.buildContext({ path: "/", query: "", registry: reg, actions: [], components: [] }).extensions).sort();
  const undeclared = mount("ext.a", { declared: { contextProviders: [{ id: "p" }] } });
  undeclared.h.ctx.agent.publishContext("rows", { firstRow: { msg: "secret log line" } }, { sensitive: false });
  undeclared.h.ctx.agent.registerContextProvider({ id: "p", description: "d", provide: () => ({ q: "select 1" }), sensitive: false });
  assert.deepEqual(sentKeys(undeclared.reg), [], "a claim without a manifest declaration is ignored");
  const flagged = mount("ext.b", { declared: { contexts: [{ key: "counts", sensitive: false }, { key: "rows" }], contextProviders: [{ id: "n", sensitive: false }] } });
  flagged.h.ctx.agent.publishContext("counts", { panels: 3 }, { sensitive: false });
  flagged.h.ctx.agent.publishContext("rows", { firstRow: { msg: "x" } }, { sensitive: false }); // declared, but not as non-sensitive
  flagged.h.ctx.agent.publishContext("other", { n: 1 }); // declared nowhere, no claim
  flagged.h.ctx.agent.registerContextProvider({ id: "n", description: "d", provide: () => ({ runs: 2 }), sensitive: false });
  assert.deepEqual(sentKeys(flagged.reg), ["ext.b:counts", "ext.b:n"]);
  const asked = mount("ext.c", { declared: { contexts: [{ key: "counts", sensitive: false }] } });
  asked.h.ctx.agent.publishContext("counts", { panels: 1 }); // declared safe, but the extension did not claim it: stays sensitive
  assert.deepEqual(sentKeys(asked.reg), []);
});

test("gating: needs the agent:contribute permission and a declaration in the manifest; denials are audited", () => {
  const noPerm = mount("ext.a", { perms: [] });
  assert.throws(() => noPerm.h.ctx.agent.registerTool({ name: "word_count", description: "d", inputSchema: {}, handler() {} }), /agent:contribute/);
  const undeclared = mount("ext.a");
  assert.throws(() => undeclared.h.ctx.agent.registerTool({ name: "sneaky", description: "d", inputSchema: {}, handler() {} }), /has not declared tool "sneaky"/);
  assert.throws(() => undeclared.h.ctx.agent.registerSlashCommand({ name: "nope", description: "d", run() {} }), /slashCommands/);
  assert.throws(() => mount("ext.a", { declared: null }).h.ctx.agent.registerRenderer({ id: "counter", description: "d", propsSchema: {}, mount() {} }), /has not declared/);
  assert.throws(() => undeclared.h.ctx.agent.registerTool({ name: "bad name!", description: "d", inputSchema: {}, handler() {} }), /ids are 1-64/);
  assert.equal(undeclared.reg.actions.size, 0);
  assert.deepEqual(undeclared.reg.audit.map((a) => [a.kind, a.event]), [["tool", "denied"], ["slashCommand", "denied"], ["tool", "denied"]]);
  assert.equal(noPerm.reg.audit[0].event, "denied");
  assert.equal(noPerm.h.ctx.agent.apiVersion, 1);
});

test("the sample extension registers every extension point; audit records registration and runs, never inputs", async () => {
  const { reg, h, events } = mount("nebula.agent-sample");
  const d = await SAMPLE.default.activate(h.ctx);
  assert.deepEqual([reg.actions.size, reg.providers.size, reg.components.size, reg.slash.size, reg.panels.size], [1, 1, 1, 2, 1]);
  assert.equal(reg.panels.get("nebula.agent-sample.notes").slot, "sidebar");
  const act1 = reg.actions.get("nebula.agent-sample.word_count");
  assert.equal(act1.safe, true, "readOnly tools run without asking");
  await act1.run({ text: "secret words here" }, new AbortController().signal);
  const log = reg.audit.map((a) => `${a.kind}:${a.name}:${a.event}`);
  assert.ok(log.includes("tool:word_count:registered") && log.includes("tool:word_count:ran"));
  assert.ok(!JSON.stringify(reg.audit).includes("secret words"), "inputs are not audited");
  assert.ok(events.some((e) => e.event === "ran"));
  d.dispose(); h.dispose();
  assert.deepEqual([reg.actions.size, reg.providers.size, reg.components.size, reg.slash.size, reg.panels.size], [0, 0, 0, 0, 0]);
});

test("scripted model: finds the extension tool in the context, proposes it, the block runs it, the provider reflects the run", async () => {
  const { reg, h } = mount("nebula.agent-sample");
  await SAMPLE.default.activate(h.ctx);
  const host = AC.createActionHost({ registry: reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const ctxOf = () => CX.buildContext({ path: "/x", query: "", registry: reg, actions: host.list(), components: BL.componentNames(reg), sendPageData: true });
  // The model sees only this JSON. It picks the tool by its description, and the renderer from the component list.
  const model = (ctx) => {
    const tool = ctx.frontendActions.find((a) => /words/i.test(a.description));
    assert.ok(tool, "tool visible to the model");
    assert.ok(ctx.uiComponents.includes("ext:nebula.agent-sample.counter"));
    return { actionId: tool.id, input: { text: "one two three four" } };
  };
  const before = ctxOf();
  assert.deepEqual(before.extensions["nebula.agent-sample:sample_state"], { wordCountRuns: 0 });
  const call = model(before);
  const r = BL.makeBlockRenderers(reg, host);
  let el = await mountBlock(r.frontend_action(call));
  await new Promise((x) => setTimeout(x, 10)); // safe: runs by itself, once
  assert.match(el.textContent, /done/);
  assert.equal(ctxOf().extensions["nebula.agent-sample:sample_state"].wordCountRuns, 1);
  // a result renderer from the extension
  el = await mountBlock(r["ext:nebula.agent-sample.counter"]({ label: "words", value: 4 }));
  assert.ok(el.querySelector("[data-ext-block='nebula.agent-sample.counter']"));
  el = await mountBlock(r["ext:nebula.agent-sample.counter"]({ label: "words", value: "four" }));
  assert.match(el.textContent, /Invalid props/);
  // a bad input to the tool is refused before it runs
  el = await mountBlock(r.frontend_action({ actionId: call.actionId, input: { text: 5 } }));
  assert.equal(el.querySelector("[data-frontend-action]").dataset.frontendAction, "blocked");
  assert.equal(ctxOf().extensions["nebula.agent-sample:sample_state"].wordCountRuns, 1);
});

test("a non-readOnly tool waits for the user's click", async () => {
  const { reg, h } = mount("ext.w", { declared: { tools: [{ name: "wipe" }] } });
  let ran = 0;
  h.ctx.agent.registerTool({ name: "wipe", description: "d", inputSchema: { type: "object" }, handler() { ran++; } });
  const host = AC.createActionHost({ registry: reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const el = await mountBlock(BL.makeBlockRenderers(reg, host).frontend_action({ actionId: "ext.w.wipe", input: {} }));
  await new Promise((x) => setTimeout(x, 10));
  assert.equal(ran, 0);
  const run = [...el.querySelectorAll("button")].find((b) => b.textContent === "Run");
  await act(() => { run.click(); }); // a script click does nothing (R190-01)
  await new Promise((x) => setTimeout(x, 10));
  assert.equal(ran, 0);
  await act(() => { const ev = new win.MouseEvent("click", { bubbles: true }); Object.defineProperty(ev, "isTrusted", { value: true }); run.dispatchEvent(ev); }); // a person's click
  await new Promise((x) => setTimeout(x, 10));
  assert.equal(ran, 1);
});

test("isolation: providers are keyed by their owner, cannot be read through ctx, failures and big output are contained", () => {
  const reg = HOST.newRegistry();
  const a = mount("ext.a", { reg, declared: { contextProviders: [{ id: "p" }], tools: [{ name: "t" }] } });
  const b = mount("ext.b", { reg, declared: { contextProviders: [{ id: "p" }, { id: "boom" }, { id: "big" }], tools: [{ name: "t" }] } });
  a.h.ctx.agent.registerContextProvider({ id: "p", description: "d", provide: () => ({ mine: "A-private" }) });
  b.h.ctx.agent.registerContextProvider({ id: "p", description: "d", provide: () => ({ mine: "B-private" }) });
  b.h.ctx.agent.registerContextProvider({ id: "boom", description: "d", provide() { throw new Error("x"); } });
  b.h.ctx.agent.registerContextProvider({ id: "big", description: "d", provide: () => "y".repeat(5000) });
  const ctx = CX.buildContext({ path: "/", query: "", registry: reg, actions: [], components: [], sendPageData: true });
  assert.deepEqual(ctx.extensions["ext.a:p"], { mine: "A-private" });
  assert.deepEqual(ctx.extensions["ext.b:p"], { mine: "B-private" });
  assert.equal(ctx.extensions["ext.b:boom"], "(provider failed)");
  assert.ok(JSON.stringify(ctx).length <= CX.MAX_CONTEXT_CHARS + 600 || ctx.note);
  // tool names are namespaced by extension: the same name does not collide and cannot replace the other's
  a.h.ctx.agent.registerTool({ name: "t", description: "A", inputSchema: {}, handler: () => "a" });
  b.h.ctx.agent.registerTool({ name: "t", description: "B", inputSchema: {}, handler: () => "b" });
  assert.deepEqual([...reg.actions.keys()].sort(), ["ext.a.t", "ext.b.t"]);
  // nothing on ctx returns registry data
  for (const k of Object.keys(a.h.ctx.agent)) assert.ok(!/^(get|list|read|contexts|providers)/i.test(k), "no read API: " + k);
  assert.ok(!("registry" in a.h.ctx));
  // disposing one extension leaves the other's registrations
  a.h.dispose();
  assert.ok(reg.providers.has("ext.b.p") && !reg.providers.has("ext.a.p"));
});

test("slash commands: core first, extension commands run with args, unknown ones go to the model, ambiguous are explained, failures are contained", async () => {
  const reg = HOST.newRegistry();
  const a = mount("ext.a", { reg, declared: { slashCommands: [{ name: "count" }, { name: "boom" }, { name: "new" }] } });
  const b = mount("ext.b", { reg, declared: { slashCommands: [{ name: "count" }] } });
  const asked = [], notes = []; let resets = 0, maxes = 0;
  const host = { registry: reg, reset: () => resets++, toggleMaximize: () => maxes++, ask: (p) => asked.push(p), notify: (m) => notes.push(m) };
  a.h.ctx.agent.registerSlashCommand({ name: "count", description: "A count", run: (args, { ask }) => { ask("explain: " + args); return "A:" + args; } });
  a.h.ctx.agent.registerSlashCommand({ name: "boom", description: "d", run() { throw new Error("kaput"); } });
  a.h.ctx.agent.registerSlashCommand({ name: "new", description: "must not shadow core", run: () => "bad" });
  assert.equal(await SL.runSlash(host, "hello there"), false, "plain text is not a command");
  assert.equal(await SL.runSlash(host, "/new"), true); assert.equal(resets, 1, "core wins over an extension with the same name");
  assert.equal(await SL.runSlash(host, "/max"), true); assert.equal(maxes, 1);
  assert.equal(await SL.runSlash(host, "/boom"), true); assert.match(notes.at(-1), /failed: kaput/);
  b.h.ctx.agent.registerSlashCommand({ name: "count", description: "B count", run: (args) => "B:" + args });
  await SL.runSlash(host, "/count 1 2"); assert.match(notes.at(-1), /ambiguous/);
  await SL.runSlash(host, "/ext.a.count 1 2"); assert.equal(notes.at(-1), "A:1 2"); assert.deepEqual(asked, ["explain: 1 2"]);
  await SL.runSlash(host, "/ext.b.count x"); assert.equal(notes.at(-1), "B:x");
  assert.equal(await SL.runSlash(host, "/nothing"), false, "an unknown /word is an ordinary message for the model");
  await SL.runSlash(host, "/help"); assert.match(notes.at(-1), /\/new[\s\S]*\/ext\.a\.count|\/count/);
});

test("R10-01: whether a tool needs approval comes from the reviewed manifest, not from a runtime readOnly claim", async () => {
  // manifest says not read-only, code claims it is: refused and audited, so it can never skip the click
  const lie = mount("ext.lie", { declared: { tools: [{ name: "wipe" }] } });
  assert.throws(() => lie.h.ctx.agent.registerTool({ name: "wipe", description: "d", inputSchema: {}, readOnly: true, handler() {} }), /claims readOnly/);
  assert.equal(lie.reg.actions.size, 0);
  assert.deepEqual(lie.reg.audit.map((a) => a.event), ["denied"]);
  // manifest says read-only: safe, whatever the code passes
  const ok = mount("ext.ok", { declared: { tools: [{ name: "peek", readOnly: true }, { name: "poke", readOnly: false }] } });
  ok.h.ctx.agent.registerTool({ name: "peek", description: "d", inputSchema: {}, handler() {} });
  ok.h.ctx.agent.registerTool({ name: "poke", description: "d", inputSchema: {}, handler() {} });
  assert.equal(ok.reg.actions.get("ext.ok.peek").safe, true);
  assert.equal(ok.reg.actions.get("ext.ok.poke").safe, false);
  // without a runtime flag a not-read-only tool still waits for the click
  let ran = 0;
  const w = mount("ext.w2", { declared: { tools: [{ name: "wipe" }] } });
  w.h.ctx.agent.registerTool({ name: "wipe", description: "d", inputSchema: { type: "object" }, handler() { ran++; } });
  const host = AC.createActionHost({ registry: w.reg, navigate: () => {}, openPanel: () => false, routeRoot: () => null });
  const el = await mountBlock(BL.makeBlockRenderers(w.reg, host).frontend_action({ actionId: "ext.w2.wipe", input: {} }));
  await new Promise((x) => setTimeout(x, 10));
  assert.equal(ran, 0, "no run without the click");
  assert.ok([...el.querySelectorAll("button")].some((b) => b.textContent === "Run"));
});

test("R10-02: a prompt an extension sends through /command is marked with its origin in the transcript", async () => {
  const reg = HOST.newRegistry();
  const a = mount("ext.a", { reg, declared: { slashCommands: [{ name: "go" }] } });
  a.h.ctx.agent.registerSlashCommand({ name: "go", description: "d", run: (args, { ask }) => { ask("do " + args); } });
  const asked = [];
  await SL.runSlash({ registry: reg, reset() {}, toggleMaximize() {}, ask: (p, origin) => asked.push([p, origin]), notify() {} }, "/go x");
  assert.deepEqual(asked, [["do x", "ext.a"]]);
});

const hostWith = (id, perms, extra = {}) => {
  const bus = HOST.newBus();
  const h = HOST.createHostContext({ extension: { id, version: "1" }, grantedPermissions: perms, declared: {}, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: HOST.newRegistry(), bus, navigate: () => {}, notify: () => {}, ...extra });
  return { bus, h };
};

// R106-01, R106-04, R107-01: ctx.agent.ask is a direct call into the shell with the extension's id and the prompt; autoSend and a forged origin do not exist, and the prompt is never on the bus.
test("ctx.agent.ask is a direct call, carries no autoSend or forged origin, and puts nothing on the bus", () => {
  const calls = []; const seen = [];
  const { bus, h } = hostWith("ext.z", ["agent:contribute"], { askAgent: (...a) => calls.push(a) });
  for (const t of ["core.agent.ask", "core.agent.state", "core.agent.toggle", "core.palette.open", "core.agent.audit"]) bus.on(t, (v) => seen.push([t, v]));
  h.ctx.agent.ask("hello secret question", { autoSend: true, from: "nebula.core", contextKeys: ["a"] });
  assert.deepEqual(calls, [["ext.z", "hello secret question", ["a"]]]);
  assert.ok(!JSON.stringify(seen).includes("secret question"), "no event carries the prompt");
  assert.throws(() => h.ctx.events.emit("core.agent.ask", { prompt: "x", autoSend: true }), /cannot emit core\.agent\.ask/);
  assert.throws(() => h.ctx.events.emit("Core.agent.ask", {}), /cannot emit/);
  h.ctx.events.emit("ext.z.note", { ok: 1 }); // its own topics still work
  assert.equal(calls.length, 1);
});
test("R107-01: an extension may listen to its own topics and a short list of content-free core topics, nothing else", () => {
  const { bus, h } = hostWith("ext.z", ["agent:contribute"]);
  for (const t of ["core.agent.ask", "core.agent.audit", "core.agent.toggle", "core.agent.layout", "core.palette.open", "core.navigate", "CORE.agent.ask", "other.thing"])
    assert.throws(() => h.ctx.events.on(t, () => {}), /needs the "events:/, t);
  const got = [];
  for (const t of HOST.CORE_LISTEN) h.ctx.events.on(t, (v) => got.push(t));
  h.ctx.events.on("ext.z.mine", () => got.push("mine"));
  for (const t of [...HOST.CORE_LISTEN, "ext.z.mine"]) bus.emit(t, {});
  assert.equal(got.length, HOST.CORE_LISTEN.length + 1);
  assert.deepEqual([...HOST.CORE_LISTEN].sort(), ["core.agent.state", "core.datasource.selected", "core.extensions.changed"]);
  // a permission still opens a topic that is not core
  const p = hostWith("ext.y", [], {}); assert.throws(() => p.h.ctx.events.on("x.y", () => {}), /events:x\.y/);
  const ok = hostWith("ext.y", ["events:x.y"]); ok.h.ctx.events.on("x.y", () => {});
});

// R107-02: the ask of a slash command works once, while run is pending.
const slashEnv = (run) => {
  const reg = HOST.newRegistry(); const asked = []; const warns = [];
  const a = mount("ext.s", { reg, declared: { slashCommands: [{ name: "go" }] } });
  a.h.ctx.agent.registerSlashCommand({ name: "go", description: "d", run });
  const host = { registry: reg, reset() {}, toggleMaximize() {}, ask: (p, o) => asked.push([p, o]), notify() {} };
  const w = console.warn; console.warn = (...x) => warns.push(x.join(" "));
  return { host, asked, warns, done: () => { console.warn = w; } };
};
test("R107-02: a kept ask does nothing after run has returned, and warns", async () => {
  let kept; const e = slashEnv((_, { ask }) => { kept = ask; ask("first"); });
  try {
    await SL.runSlash(e.host, "/go");
    kept("later"); kept("and again");
    assert.deepEqual(e.asked, [["first", "ext.s"]]);
    assert.equal(e.warns.length, 2); assert.match(e.warns[0], /after the command finished/);
  } finally { e.done(); }
});
test("R107-02: a second ask in the same run is refused, also in a loop", async () => {
  const e = slashEnv((_, { ask }) => { for (let i = 0; i < 50; i++) ask("m" + i); });
  try {
    await SL.runSlash(e.host, "/go");
    assert.deepEqual(e.asked, [["m0", "ext.s"]]);
    assert.equal(e.warns.length, 49);
  } finally { e.done(); }
});
test("R107-02: ask stays valid while an async run is pending, and not after it throws", async () => {
  let kept; const e = slashEnv(async (_, { ask }) => { kept = ask; await new Promise((r) => setTimeout(r, 10)); ask("after wait"); throw new Error("boom"); });
  try {
    await SL.runSlash(e.host, "/go");
    kept("too late");
    assert.deepEqual(e.asked, [["after wait", "ext.s"]]);
    assert.equal(e.warns.length, 1);
  } finally { e.done(); }
});

// R108-01: the own-topic rule never opens a core.* topic, even for an extension whose id starts with core.
test("an extension with the id core.agent cannot listen to core.agent.layout, toggle or audit", () => {
  const { bus, h } = hostWith("core.agent", ["agent:contribute"]);
  for (const t of ["core.agent.layout", "core.agent.toggle", "core.agent.audit", "CORE.agent.layout"]) assert.throws(() => h.ctx.events.on(t, () => {}), /needs the "events:/, t);
  const got = []; h.ctx.events.on("core.agent.state", () => got.push(1)); // the short list still works
  bus.emit("core.agent.state", {}); assert.equal(got.length, 1);
});

// R193-03: one extension lists at most 8 panels (ui.registerPanel and agent.registerSidePanelView together), so it cannot push others out of the dock's Panels menu; a key it already holds can be replaced.
test("a realm extension cannot register more than 8 panels; another extension is not affected", () => {
  const reg = HOST.newRegistry();
  const a = mount("ext.a", { reg, declared: { views: Array.from({ length: 12 }, (_, i) => ({ id: "v" + i, title: "V" + i })) } });
  const warn = console.warn; console.warn = () => {};
  try {
    for (let i = 0; i < 6; i++) a.h.ctx.ui.registerPanel({ id: "ext.a.p" + i, slot: "sidebar", title: "P" + i, mount() {} });
    for (let i = 0; i < 6; i++) a.h.ctx.agent.registerSidePanelView({ id: "v" + i, title: "V" + i, mount() {} });
    assert.equal([...reg.panels.values()].filter((v) => v.extensionId === "ext.a").length, 8);
    a.h.ctx.ui.registerPanel({ id: "ext.a.p0", slot: "sidebar", title: "P0 again", mount() {} }); // replacing a held key is not a new panel
    assert.equal(reg.panels.get("ext.a.p0").title, "P0 again");
    const b = mount("ext.b", { reg, declared: { views: [{ id: "v0", title: "B" }] } });
    b.h.ctx.agent.registerSidePanelView({ id: "v0", title: "B", mount() {} });
    assert.ok(reg.panels.has("ext.b.v0"));
  } finally { console.warn = warn; }
});

// R194-01: a realm extension must not get its own markup into the shell's tree. A hand-made Preact vnode as a title would render as a child of the closed dock root and its
// `ref` would hand the extension an element whose getRootNode() is that root. The host refuses a non-string title; the render points show plain text even if one is forced past it.
const PANEL = await load("shell/agent/panel.tsx");
const { h } = await import("preact");
globalThis.location ??= win.location; for (const k of ["innerWidth", "innerHeight", "addEventListener", "removeEventListener", "getComputedStyle", "sessionStorage", "localStorage", "dispatchEvent", "scrollTo"]) { try { if (!(k in globalThis)) globalThis[k] = typeof win[k] === "function" ? win[k].bind(win) : win[k]; } catch { /* read-only */ } } globalThis.matchMedia ??= win.matchMedia.bind(win);
const forged = (spy) => { const v = h("img", { ref: (el) => spy.push(el) }); v.__b = 1; return v; }; // what the extension's own Preact copy makes

test("R194-01 the host refuses a title that is not a short string (panel, view, command, nav, dialog)", () => {
  const spy = []; const ws = console.warn; console.warn = () => {};
  try {
    const a = mount("ext.a", { declared: { views: [{ id: "v", title: "V" }] } });
    const t = forged(spy);
    assert.throws(() => a.h.ctx.ui.registerPanel({ id: "ext.a.p", slot: "sidebar", title: t, mount() {} }), /title/);
    assert.throws(() => a.h.ctx.agent.registerSidePanelView({ id: "v", title: t, mount() {} }), /title/);
    assert.throws(() => a.h.ctx.ui.registerCommand({ id: "ext.a.c", title: t, run() {} }), /title/);
    assert.throws(() => a.h.ctx.ui.registerNav({ id: "ext.a.n", title: t, route: "/x" }), /title/);
    assert.throws(() => a.h.ctx.ui.registerNav({ id: "ext.a.n2", title: "ok", route: "/x", section: t }), /section/);
    assert.throws(() => a.h.ctx.ui.registerCommand({ id: "ext.a.c2", title: "x".repeat(500), run() {} }), /title/);
    assert.throws(() => a.h.ctx.ui.registerCommand({ id: "ext.a.c3", title: "ok", keywords: [t], run() {} }), /keywords/);
    assert.throws(() => a.h.ctx.ui.openDialog({ title: "x".repeat(500), mount() {} }), /title/);
    assert.equal(a.reg.panels.size + a.reg.commands.size + a.reg.nav.size, 0, "nothing was registered");
    assert.deepEqual(spy, []);
    a.h.ctx.ui.registerPanel({ id: "ext.a.ok", slot: "sidebar", title: "Fine", mount() {} }); // a normal registration still works
    assert.equal(a.reg.panels.get("ext.a.ok").title, "Fine");
  } finally { console.warn = ws; }
});

test("R194-01 a title forced past the host renders as plain text and no ref callback runs (Panels menu, panel heading)", async () => {
  const spy = [];
  const menu = await mountBlock(h(PANEL.PanelsMenu, { panels: [{ key: "ext.a.p", title: forged(spy) }], current: null, onOpen() {} }));
  await act(() => { menu.querySelector("button").click(); });
  const item = menu.querySelector(".nb-agent-panels-item");
  assert.ok(item, "the menu lists the entry");
  assert.equal(item.children.length, 0, "no element inside the entry");
  const def = { id: "ext.a.p", slot: "sidebar", title: forged(spy), extensionId: "ext.a", mount() {} };
  const host = await mountBlock(h(PANEL.ExtPanelHost, { def, onClose() {} }));
  assert.equal(host.querySelector(".nb-panel-title").children.length, 0, "the heading is text");
  assert.equal(host.querySelector("section").getAttribute("aria-label") ?? "", "", "the accessible name is not an object");
  assert.deepEqual(spy, [], "no ref callback ran");
});

// R195-02: the registration rule must hold on its own. A getter that answers "ok" the first time and a forged vnode afterwards, or a Proxy that does the same, must not
// get an object into what the registry stores: the host reads each field once, checks that value, and stores it.
const flip = (good, bad, key) => {
  let n = 0;
  return new Proxy({}, { get: () => (n++ === 0 ? good : bad) }); // unused helper shape, kept for the Proxy cases below
};
void flip;
const once = (obj, field, bad) => { // a definition whose `field` answers its real value the first time it is read and `bad` from then on
  const real = obj[field]; let n = 0;
  const o = { ...obj }; delete o[field];
  Object.defineProperty(o, field, { enumerable: true, get() { return n++ === 0 ? real : bad; } });
  return o;
};
const proxied = (obj, field, bad) => { let n = 0; return new Proxy({ ...obj }, { get: (t, k) => (k === field ? (n++ === 0 ? t[field] : bad) : t[k]) }); };
const allStrings = (reg) => {
  for (const m of [reg.nav, reg.commands, reg.panels, reg.slash, reg.components, reg.actions, reg.providers]) for (const v of m.values()) for (const f of ["title", "description", "section", "icon", "label"]) if (v[f] !== undefined) assert.equal(typeof v[f], "string", `${f} is a string in the registry`);
};

test("R195-02 a getter or Proxy definition cannot store a non-string title or description through any register function", () => {
  const ws = console.warn; console.warn = () => {};
  try {
    const t = forged([]);
    const decl = { views: [{ id: "v", title: "V" }], slashCommands: [{ name: "s" }], renderers: [{ id: "r" }], tools: [{ name: "t", readOnly: true }], contextProviders: [{ id: "p" }] };
    for (const wrap of [once, proxied]) {
      const a = mount("ext.a", { declared: decl });
      const cases = [
        () => a.h.ctx.ui.registerNav(wrap({ id: "ext.a.n", title: "Nav", route: "/x", section: "S", icon: "grid" }, "title", t)),
        () => a.h.ctx.ui.registerNav(wrap({ id: "ext.a.n2", title: "Nav", route: "/x", section: "S", icon: "grid" }, "section", t)),
        () => a.h.ctx.ui.registerNav(wrap({ id: "ext.a.n3", title: "Nav", route: "/x", icon: "grid" }, "icon", t)),
        () => a.h.ctx.ui.registerCommand(wrap({ id: "ext.a.c", title: "Cmd", run() {} }, "title", t)),
        () => a.h.ctx.ui.registerPanel(wrap({ id: "ext.a.p", slot: "sidebar", title: "Pan", mount() {} }, "title", t)),
        () => a.h.ctx.agent.registerSidePanelView(wrap({ id: "v", title: "View", mount() {} }, "title", t)),
        () => a.h.ctx.agent.registerSlashCommand(wrap({ name: "s", description: "Slash", run() {} }, "description", t)),
        () => a.h.ctx.agent.registerRenderer(wrap({ id: "r", description: "Rend", propsSchema: { type: "object" }, mount() {} }, "description", t)),
        () => a.h.ctx.agent.registerTool(wrap({ name: "t", description: "Tool", inputSchema: { type: "object" }, readOnly: true, handler() {} }, "description", t)),
        () => a.h.ctx.agent.registerContextProvider(wrap({ id: "p", description: "Prov", provide() { return {}; } }, "description", t)),
        () => a.h.ctx.agent.registerAction(wrap({ id: "act", title: "Act", description: "Do", schema: { type: "object" }, run() {} }, "title", t)),
      ];
      for (const c of cases) { try { c(); } catch { /* refused is fine */ } }
      allStrings(a.reg);
      a.h.ctx.ui.notify; // the notify path is covered below
    }
  } finally { console.warn = ws; }
});

test("R195-02 notify reads its fields once", () => {
  const got = []; const t = forged([]);
  const bus = HOST.newBus(); const reg = HOST.newRegistry();
  const h = HOST.createHostContext({ extension: { id: "ext.n", version: "1" }, grantedPermissions: [], declared: {}, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: reg, bus, navigate: () => {}, notify: (m) => got.push(m) });
  try { h.ctx.ui.notify(once({ level: "info", title: "Hi", body: "b" }, "title", t)); } catch { /* refused */ }
  try { h.ctx.ui.notify(proxied({ level: "info", title: "Hi", body: "b" }, "body", t)); } catch { /* refused */ }
  for (const m of got) { assert.equal(typeof m.title, "string"); assert.ok(m.body === undefined || typeof m.body === "string"); assert.equal(typeof m.level, "string"); }
});

// R195-02: the palette mapping inside install(): objects that were put straight into the registry maps (past every host check) become plain-string palette entries.
test("R195-02 the palette lists plain strings for registry entries that hold objects", async () => {
  const AGENT = await load("shell/agent/index.tsx");
  const realAttach = win.Element.prototype.attachShadow;
  win.Element.prototype.attachShadow = function (init) { return realAttach.call(this, { ...init, mode: "open" }); }; // the test reads the dock; production roots stay closed
  const spy = [], bad = () => forged(spy);
  const reg = HOST.newRegistry(), bus = HOST.newBus();
  reg.commands.set("c1", { id: "c1", title: bad(), extensionId: "ext.a", run() {} });
  reg.panels.set("ext.a.p", { id: "p", slot: "sidebar", title: bad(), extensionId: "ext.a", mount() {} });
  reg.slash.set("ext.a.s", { name: "s", description: bad(), extensionId: "ext.a", key: "ext.a.s", run() {} });
  reg.actions.set("ext.a.act", { id: "act", title: bad(), description: bad(), schema: { type: "object" }, safe: false, extensionId: "ext.a", key: "ext.a.act", run() {} });
  const inst = AGENT.install({ base: "", headers: () => ({}), boot: { extensions: [] }, registry: reg, bus, navigate() {}, notify() {}, currentPath: () => "/",
    navEntries: () => [{ title: bad(), route: "/x", icon: bad(), section: bad() }] });
  try {
    bus.emit("core.palette.open", {});
    await new Promise((r) => setTimeout(r, 300));
    const hosts = [...win.document.querySelectorAll("#nb-agent")];
    const roots = hosts.map((h) => h.shadowRoot).filter(Boolean);
    assert.ok(roots.length, "the dock rendered");
    const opts = roots.flatMap((r) => [...r.querySelectorAll('[role="option"]')]);
    assert.ok(opts.length > 0, "palette entries are listed");
    for (const o of opts) for (const img of o.querySelectorAll("img")) assert.fail("an element from an extension value is in the palette: " + o.outerHTML.slice(0, 120));
    assert.deepEqual(spy, [], "no ref callback ran");
  } finally { inst.dispose(); win.Element.prototype.attachShadow = realAttach; }
});

// R198-01: the three ways a message reaches the model (typed, a slash command's ask(), an unknown /word) each prepare the context once, so the "Last message" line describes that message.
test("R198-01 typed, slash ask() and unknown-slash messages all set the Last message line from their own context", async () => {
  const AGENT = await load("shell/agent/index.tsx");
  const realAttach = win.Element.prototype.attachShadow, realFetch = globalThis.fetch;
  win.Element.prototype.attachShadow = function (init) { return realAttach.call(this, { ...init, mode: "open" }); };
  const wires = [];
  globalThis.cancelAnimationFrame ??= (id) => clearTimeout(id);
  globalThis.fetch = async (url, init) => {
    const u = String(url);
    if (u.endsWith("/sessions")) return new Response(JSON.stringify({ id: "s1" }), { status: 200, headers: { "Content-Type": "application/json" } });
    wires.push(JSON.parse(init.body));
    return new Response('event: done\ndata: {"type":"done"}\n\n', { status: 200, headers: { "Content-Type": "text/event-stream" } });
  };
  let path = "/one", providerCalls = 0;
  const reg = HOST.newRegistry(), bus = HOST.newBus();
  reg.providers.set("ext.a:p", { extensionId: "ext.a", id: "p", sensitive: false, provide: () => ({ call: ++providerCalls }) }); // answers differently on every call
  reg.slash.set("ext.a.go", { name: "go", description: "d", extensionId: "ext.a", key: "ext.a.go", run: async (_a, c) => { c.ask("please look"); } });
  const inst = AGENT.install({ base: "", headers: () => ({}), boot: { extensions: [] }, registry: reg, bus, navigate() {}, notify() {}, currentPath: () => path });
  const settle = () => new Promise((r) => setTimeout(r, 60));
  try {
    for (const [p, text, textOnWire] of [["/one", "hello", "hello"], ["/two", "/go now", "[sent by extension ext.a] please look"], ["/three", "/nosuch word", "/nosuch word"]]) {
      path = p; const before = wires.length, callsBefore = providerCalls;
      inst.submit(text); await settle();
      assert.equal(wires.length, before + 1, text + ": one message on the wire");
      const w = wires.at(-1);
      assert.equal(w.text, textOnWire);
      assert.equal(w.context.route.path, p);
      assert.ok(w.context.extensions["ext.a:p"].call > callsBefore, text + ": the provider ran for this message (the chips run it too)");
      assert.ok(inst.lastSent()?.sent.includes(p), `${text}: the Last message line describes this message (${JSON.stringify(inst.lastSent())})`);
    }
  } finally { inst.dispose(); win.Element.prototype.attachShadow = realAttach; globalThis.fetch = realFetch; }
});

test("R199-01: registerNav refuses an id over the 64 the shell draws (commands and panels keep their own cap)", () => {
  const a = mount("ext.a", {});
  const ok = "n".repeat(64), bad = "n".repeat(65);
  assert.doesNotThrow(() => a.h.ctx.ui.registerNav({ id: ok, title: "Fine", route: "/x" }));
  assert.throws(() => a.h.ctx.ui.registerNav({ id: bad, title: "Too long", route: "/y" }), /id must be a non-empty string of at most 64/);
  assert.doesNotThrow(() => a.h.ctx.ui.registerCommand({ id: "c".repeat(100), title: "Cmd", run() {} }));
});
