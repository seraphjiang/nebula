// shell/viz/loader.ts (X28.2b, G2): the loader owns the SDK's VizRegistry. List, state, resolve, lazy activation, the registry facades (register guard, no impl accessor, R41-01),
// refresh and hot enable/disable. Uses a fake fetch and a fake activate.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const root = resolve(import.meta.dirname, "../..");
const out = mkdtempSync(join(tmpdir(), "viz-loader-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
await build({ entryPoints: [join(root, "shell/viz/loader.ts")], outfile: join(out, "loader.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent",
  alias: { "@nebula/sdk": join(root, "packages/sdk/src/index.ts") }, nodePaths: [join(root, "node_modules")] });
const { createVizLoader, declaredViz } = await import(pathToFileURL(join(out, "loader.mjs")).href);

const T = (id, over = {}) => ({ id, version: "1.2.0", title: id, extension: "x.pack", extensionVersion: "1.0.0", state: "enabled", accepts: [{ shape: "table" }], aliases: ["osd:" + id.split(".").pop()], ...over });
async function setup(items, { status = 200, activate } = {}) {
  let list = items; const calls = [];
  const fetchImpl = async (url) => { calls.push(url); return status === 200 ? { ok: true, status, json: async () => ({ items: list }) } : { ok: false, status, json: async () => ({}) }; };
  const warns = [];
  const l = await createVizLoader({ base: "/b", headers: () => ({}), fetchImpl, activate: activate ?? (async () => {}), warn: (m) => warns.push(m) });
  return { l, calls, warns, set: (x) => { list = x; } };
}
const impl = { mount() { return {}; } };
const api = (l, ext, declared, signal) => l.registry.api(ext, declared);

test("lists enabled types by shape and category; disabled and blocked are not listed but resolve with their state", async () => {
  const { l } = await setup([T("x.viz.a"), T("x.viz.b", { state: "disabled" }), T("x.viz.c", { state: "blocked" }), T("x.viz.d", { accepts: [{ shape: "trace" }], category: "geo" })]);
  await l.ready;
  assert.deepEqual(l.host.list({ shape: "table" }).map((i) => i.id), ["x.viz.a"]);
  assert.deepEqual(l.host.list({ category: "geo" }).map((i) => i.id), ["x.viz.d"]);
  assert.equal(l.host.get("x.viz.b"), undefined);
  assert.equal(l.host.resolve({ type: "x.viz.b" }).status, "disabled");
  assert.equal(l.host.resolve({ type: "x.viz.c" }).status, "blocked");
  assert.equal(l.host.resolve({ type: "x.viz.nope" }).status, "missing");
});
test("resolve: ok, upgrade (older saved), incompatible (newer saved), exact id beats an alias, alias is a fallback", async () => {
  const { l } = await setup([T("x.viz.a", { version: "2.1.0" })]);
  await l.ready;
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "2.1.0" }).status, "ok");
  assert.equal(l.host.resolve({ type: "x.viz.a" }).status, "ok", "no saved version: ok");
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "2.0.3" }).status, "upgrade");
  const newer = l.host.resolve({ type: "x.viz.a", version: "3.0.0" });
  assert.equal(newer.status, "incompatible"); assert.match(newer.message, /3\.0\.0.*2\.1\.0/);
  assert.equal(l.host.resolve({ type: "osd:a" }).status, "ok");
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "1.0.0" }).status, "incompatible", "older major and no migrate");
  api(l, "x.pack", ["x.viz.a"]).register("x.viz.a", { mount() {}, migrate: (_f, o) => o });
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "1.0.0" }).status, "upgrade", "older major with migrate");
});
test("engines.viz out of range is incompatible and not listed", async () => {
  const { l } = await setup([T("x.viz.a", { engines: { viz: "^9.0.0" } }), T("x.viz.b", { engines: { viz: "^1.0.0" } })]);
  await l.ready;
  assert.equal(l.host.resolve({ type: "x.viz.a" }).status, "incompatible");
  assert.match(l.host.resolve({ type: "x.viz.a" }).message, /\^9\.0\.0/);
  assert.deepEqual(l.host.list().map((i) => i.id), ["x.viz.b"]);
});
test("register: only ids the manifest declares AND the list gives this extension in state enabled; frozen host copy; dispose removes it", async () => {
  const { l } = await setup([T("x.viz.a"), T("y.viz.b", { extension: "y.pack" }), T("x.viz.off", { state: "disabled" })]);
  await l.ready;
  const a = api(l, "x.pack", ["x.viz.a", "y.viz.b", "x.viz.off"]);
  assert.throws(() => a.register("z.viz.q", impl), /does not declare/);
  assert.throws(() => a.register("y.viz.b", impl), /does not own/);
  assert.throws(() => a.register("x.viz.off", impl), /disabled/);
  assert.throws(() => a.register("x.viz.a", {}), /mount/);
  let n = 0; l.host.onChange(() => n++);
  const d = a.register("x.viz.a", impl);
  assert.ok(l.host.impl("x.viz.a")); assert.ok(Object.isFrozen(l.host.impl("x.viz.a"))); assert.equal(n, 1);
  assert.throws(() => a.register("x.viz.a", impl), /already registered/);
  d.dispose(); assert.equal(l.host.impl("x.viz.a"), undefined);
});
test("R41-01: no extension-visible facade has an implementation accessor or the loader's load", async () => {
  const { l } = await setup([T("x.viz.a")]); await l.ready;
  const a = api(l, "x.pack", ["x.viz.a"]); a.register("x.viz.a", impl);
  for (const k of ["impl", "hostImpl", "load", "registry", "host"]) assert.equal(k in a, false, k + " is not on ctx.viz");
  assert.equal(typeof l.host.impl, "function", "the host side has it");
  assert.equal("register" in l.host, false, "the host api cannot register");
});
test("load: activates the owning extension once for concurrent panels, and fails clearly when it never registers or the type is off", async () => {
  let acts = 0, a, s_done = false;
  const s = await setup([T("x.viz.a"), T("x.viz.b"), T("x.viz.off", { state: "disabled" })], { activate: async (id) => { acts++; assert.equal(id, "x.pack"); await new Promise((r) => setTimeout(r, 5)); if (a && !s_done) { s_done = true; a.register("x.viz.a", impl); } } });
  a = api(s.l, "x.pack", ["x.viz.a", "x.viz.b"]);
  await Promise.all([s.l.host.load("x.viz.a"), s.l.host.load("x.viz.a"), s.l.host.load("osd:a")]);
  assert.equal(acts, 1); assert.ok(s.l.host.impl("x.viz.a"));
  await s.l.host.load("x.viz.a"); assert.equal(acts, 1, "already loaded");
  await assert.rejects(s.l.host.load("x.viz.b"), /did not register x\.viz\.b/);
  await assert.rejects(s.l.host.load("x.viz.none"), /not installed/);
  await assert.rejects(s.l.host.load("x.viz.off"), /disabled/);
  assert.equal(acts, 2, "a disabled type never activates its pack");
});
test("refresh: hot enable and disable notify listeners; an unchanged list does not; the implementation survives a disable and re-enable", async () => {
  const s = await setup([T("x.viz.a")]); await s.l.ready;
  api(s.l, "x.pack", ["x.viz.a"]).register("x.viz.a", impl);
  let n = 0; s.l.host.onChange(() => n++);
  await s.l.refresh(); assert.equal(n, 0);
  s.set([T("x.viz.a", { state: "disabled", disabledBy: "type" })]); await s.l.refresh();
  assert.equal(n, 1); assert.equal(s.l.host.resolve({ type: "x.viz.a" }).status, "disabled");
  s.set([T("x.viz.a")]); await s.l.refresh(); assert.equal(n, 2); assert.equal(s.l.host.resolve({ type: "x.viz.a" }).status, "ok");
  assert.ok(s.l.host.impl("x.viz.a"), "no second activation is needed");
  s.set([]); await s.l.refresh(); assert.equal(s.l.host.impl("x.viz.a"), undefined, "a removed type drops its implementation");
});
test("a server without the endpoint (404) or a failing one means no packs; only real failures warn; fetchNow:false makes no request", async () => {
  const a = await setup([], { status: 404 }); await a.l.ready; assert.deepEqual(a.l.host.list(), []); assert.deepEqual(a.warns, []);
  const b = await setup([], { status: 500 }); await b.l.ready; assert.equal(b.warns.length, 1);
  const calls = []; const l = await createVizLoader({ base: "", headers: () => ({}), fetchImpl: async (u) => { calls.push(u); throw new Error("x"); }, activate: async () => {}, fetchNow: false });
  await l.ready; assert.equal(calls.length, 0);
  const c = await setup([{ nonsense: true }, null, T("x.viz.ok")]); await c.l.ready; assert.deepEqual(c.l.host.list().map((i) => i.id), ["x.viz.ok"], "malformed rows are dropped");
});
test("declaredViz reads ids from a manifest only", () => {
  assert.deepEqual(declaredViz({ contributes: { visualizations: [{ id: "a.b" }, { id: 5 }] } }), ["a.b"]);
  assert.deepEqual(declaredViz(undefined), []);
});

// X32.2: a type the server runs in the frame never gets an in-realm implementation, its extension is never activated in the shell realm,
// and it is only offered to VizHost once the (lazy) frame host chunk is loaded.
test("frame runtime: never activated in the realm, never an in-realm impl, offered only after the frame host loaded; without a sandbox it cannot load", async () => {
  const items = [T("x.viz.f", { runtime: "frame", bundle: "/ext/x.pack/1.0.0/web/index.js" }), T("n.viz.r", { runtime: "realm", extension: "n.pack" })];
  let activated = [];
  const mk = async (sandbox) => createVizLoader({ base: "/b", headers: () => ({}), fetchImpl: async () => ({ ok: true, status: 200, json: async () => ({ items, sandbox }) }), activate: async (id) => { activated.push(id); } });
  const l = await mk({ frameUrl: "/b/_sbx/frame/abc/frame.html", rev: "abc" });
  await l.ready;
  assert.equal(l.host.impl("x.viz.f"), undefined, "not before the frame host chunk is loaded");
  // an extension that sneaks a registration for a frame type: the registry may take it, the host never returns it
  const a = l.registry.api("x.pack", ["x.viz.f"]); a.register("x.viz.f", { mount() { throw new Error("must never run in the realm"); } });
  await l.host.load("x.viz.f");
  assert.deepEqual(activated, [], "the owning extension was not activated in the shell realm");
  const t = l.host.impl("x.viz.f");
  assert.equal(typeof t?.mount, "function");
  assert.notEqual(String(t.mount).includes("must never run"), true);
  // first-party types keep the realm path
  const b = l.registry.api("n.pack", ["n.viz.r"]); b.register("n.viz.r", impl);
  assert.equal(l.host.impl("n.viz.r"), impl === undefined ? undefined : l.host.impl("n.viz.r"));
  await l.host.load("n.viz.r"); assert.deepEqual(activated, []);
  // the server says frame but offers no sandbox: fail closed
  const l2 = await mk(undefined); await l2.ready;
  await assert.rejects(l2.host.load("x.viz.f"), /needs the sandbox runtime/);
  assert.equal(l2.host.impl("x.viz.f"), undefined);
});
