// shell/viz/loader.ts (X28.2b): list, state, resolve, lazy activation, register guard, refresh and hot enable/disable. Uses a fake fetch and a fake activate.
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
function setup(items, { status = 200, activate } = {}) {
  let list = items; const calls = [];
  const fetchImpl = async (url) => { calls.push(url); return status === 200 ? { ok: true, status, json: async () => ({ items: list }) } : { ok: false, status, json: async () => ({}) }; };
  const warns = [];
  const l = createVizLoader({ base: "/b", headers: () => ({}), fetchImpl, activate: activate ?? (async () => {}), warn: (m) => warns.push(m) });
  return { l, calls, warns, set: (x) => { list = x; } };
}
const impl = { mount() { return {}; } };

test("lists enabled types by shape and category; disabled and blocked are not listed but resolve with their state", async () => {
  const { l } = setup([T("x.viz.a"), T("x.viz.b", { state: "disabled" }), T("x.viz.c", { state: "blocked" }), T("x.viz.d", { accepts: [{ shape: "trace" }], category: "geo" })]);
  await l.ready;
  assert.deepEqual(l.host.list({ shape: "table" }).map((i) => i.id), ["x.viz.a"]);
  assert.deepEqual(l.host.list({ category: "geo" }).map((i) => i.id), ["x.viz.d"]);
  assert.equal(l.host.get("x.viz.b"), undefined);
  assert.equal(l.host.resolve({ type: "x.viz.b" }).status, "disabled");
  assert.equal(l.host.resolve({ type: "x.viz.c" }).status, "blocked");
  assert.equal(l.host.resolve({ type: "x.viz.nope" }).status, "missing");
});
test("resolve: ok, upgrade (older saved), incompatible (newer saved, major without migrate), exact id beats an alias, alias is a fallback", async () => {
  const { l } = setup([T("x.viz.a", { version: "2.1.0" })]);
  await l.ready;
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "2.1.0" }).status, "ok");
  assert.equal(l.host.resolve({ type: "x.viz.a" }).status, "ok", "no saved version: ok");
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "2.0.3" }).status, "upgrade");
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "1.0.0" }).status, "upgrade", "migrate unknown until the type is loaded");
  const newer = l.host.resolve({ type: "x.viz.a", version: "3.0.0" });
  assert.equal(newer.status, "incompatible"); assert.match(newer.message, /3\.0\.0.*2\.1\.0/);
  assert.equal(l.host.resolve({ type: "osd:a" }).status, "ok");
  const api = l.forExtension("x.pack", ["x.viz.a"]); api.register("x.viz.a", { mount() {} });
  assert.equal(l.host.resolve({ type: "x.viz.a", version: "1.0.0" }).status, "incompatible", "major older and no migrate");
  api.register("x.viz.a", { mount() {}, migrate: (_f, o) => o });
});
test("engines.viz out of range is incompatible and not listed", async () => {
  const { l } = setup([T("x.viz.a", { engines: { viz: "^9.0.0" } }), T("x.viz.b", { engines: { viz: "^1.0.0" } })]);
  await l.ready;
  assert.equal(l.host.resolve({ type: "x.viz.a" }).status, "incompatible");
  assert.match(l.host.resolve({ type: "x.viz.a" }).message, /\^9\.0\.0/);
  assert.deepEqual(l.host.list().map((i) => i.id), ["x.viz.b"]);
});
test("register: only ids the extension's manifest declares; not another extension's type; frozen copy; disposable and ctx.signal remove it", async () => {
  const { l } = setup([T("x.viz.a"), T("y.viz.b", { extension: "y.pack" })]);
  await l.ready;
  const ac = new AbortController(); const api = l.forExtension("x.pack", ["x.viz.a", "y.viz.b"], ac.signal);
  assert.throws(() => api.register("z.viz.q", impl), /not declared/);
  assert.throws(() => api.register("y.viz.b", impl), /belongs to another extension/);
  assert.throws(() => api.register("x.viz.a", {}), /needs an implementation/);
  let n = 0; l.host.onChange(() => n++);
  const d = api.register("x.viz.a", impl);
  assert.ok(l.host.impl("x.viz.a")); assert.ok(Object.isFrozen(l.host.impl("x.viz.a"))); assert.equal(n, 1);
  d.dispose(); assert.equal(l.host.impl("x.viz.a"), undefined);
  api.register("x.viz.a", impl); ac.abort(); assert.equal(l.host.impl("x.viz.a"), undefined, "aborting ctx.signal removes the registration");
  assert.throws(() => l.host.register("x.viz.a", impl), /only available to extensions/);
});
test("load: activates the owning extension once for concurrent panels, and fails clearly when it never registers", async () => {
  let acts = 0, api;
  const s = setup([T("x.viz.a"), T("x.viz.b")], { activate: async (id) => { acts++; assert.equal(id, "x.pack"); await new Promise((r) => setTimeout(r, 5)); if (api) api.register("x.viz.a", impl); } });
  await s.l.ready; api = s.l.forExtension("x.pack", ["x.viz.a", "x.viz.b"]);
  await Promise.all([s.l.host.load("x.viz.a"), s.l.host.load("x.viz.a"), s.l.host.load("osd:a")]);
  assert.equal(acts, 1); assert.ok(s.l.host.impl("x.viz.a"));
  await s.l.host.load("x.viz.a"); assert.equal(acts, 1, "already loaded");
  await assert.rejects(s.l.host.load("x.viz.b"), /did not register x\.viz\.b/);
  await assert.rejects(s.l.host.load("x.viz.none"), /not installed/);
});
test("refresh: hot enable and disable notify listeners; an unchanged list does not", async () => {
  const s = setup([T("x.viz.a")]); await s.l.ready;
  let n = 0; s.l.host.onChange(() => n++);
  await s.l.refresh(); assert.equal(n, 0);
  s.set([T("x.viz.a", { state: "disabled", disabledBy: "type" })]); await s.l.refresh();
  assert.equal(n, 1); assert.equal(s.l.host.resolve({ type: "x.viz.a" }).status, "disabled");
  s.set([T("x.viz.a")]); await s.l.refresh(); assert.equal(n, 2); assert.equal(s.l.host.resolve({ type: "x.viz.a" }).status, "ok");
});
test("a server without the endpoint (404) or a failing one means no packs; only real failures warn; fetchNow:false makes no request", async () => {
  const a = setup([], { status: 404 }); await a.l.ready; assert.deepEqual(a.l.host.list(), []); assert.deepEqual(a.warns, []);
  const b = setup([], { status: 500 }); await b.l.ready; assert.equal(b.warns.length, 1);
  const calls = []; const l = createVizLoader({ base: "", headers: () => ({}), fetchImpl: async (u) => { calls.push(u); throw new Error("x"); }, activate: async () => {}, fetchNow: false });
  await l.ready; assert.equal(calls.length, 0);
  const c = setup([{ nonsense: true }, null, T("x.viz.ok")]); await c.l.ready; assert.deepEqual(c.l.host.list().map((i) => i.id), ["x.viz.ok"], "malformed rows are dropped");
});
test("declaredViz reads ids from a manifest only", () => {
  assert.deepEqual(declaredViz({ contributes: { visualizations: [{ id: "a.b" }, { id: 5 }] } }), ["a.b"]);
  assert.deepEqual(declaredViz(undefined), []);
});
