// Visualization contract skeleton (ADR 0002): constants and the manifest entry.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import Ajv2020 from "ajv/dist/2020.js";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-viz-")), "viz.mjs");
await build({ stdin: { contents: 'export * from "./viz";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const V = await import(pathToFileURL(out).href);

const schema = JSON.parse(readFileSync(resolve(here, "../../../schema/extension.manifest.schema.json"), "utf8"));
const ajv = new Ajv2020({ strict: false, allErrors: true });
const validate = ajv.compile(schema);
const manifest = (viz) => ({ id: "x.viz-pack", version: "1.0.0", engines: { nebula: "^0.1.0", viz: "^1.0.0" }, contributes: { visualizations: viz } });
const pie = { id: "nebula.viz.pie", version: "1.0.0", title: "Pie", category: "basic", aliases: ["osd:pie"], accepts: [{ shape: "table", min: { string: 1, number: 1 }, max: { frames: 1 } }], optionsSchema: { type: "object" }, capabilities: ["export-png"], interactions: ["filter"], sizeHint: { minW: 3, minH: 3 } };

test("VIZ_API_VERSION is a semver string", () => assert.match(V.VIZ_API_VERSION, /^\d+\.\d+\.\d+$/));
test("manifest accepts a visualization contribution and engines.viz", () => assert.equal(validate(manifest([pie])), true, JSON.stringify(validate.errors)));
test("manifest rejects bad id, unknown field, unknown category", () => {
  assert.equal(validate(manifest([{ ...pie, id: "Pie" }])), false);
  assert.equal(validate(manifest([{ ...pie, code: "x" }])), false);
  assert.equal(validate(manifest([{ ...pie, category: "weird" }])), false);
  assert.equal(validate(manifest([{ id: "nebula.viz.pie", version: "1.0.0" }])), false);
});

// ---- registry and schema helpers ----
const out2 = join(mkdtempSync(join(tmpdir(), "sdk-vizreg-")), "reg.mjs");
await build({ stdin: { contents: 'export * from "./viz-registry"; export * from "./viz-schema"; export * from "./host"; export * from "./points";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out2, bundle: true, format: "esm", logLevel: "silent" });
const R = await import(pathToFileURL(out2).href);

const info = (id, over = {}) => ({ id, version: "1.2.0", title: id, extension: "x.pack", extensionVersion: "1.0.0", state: "enabled", category: "basic", accepts: [{ shape: "timeseries" }], aliases: [`osd:${id}`], ...over });
const impl = { mount: () => ({}) };

test("registry lists only enabled, compatible types and filters by shape and category", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [info("a.one"), info("a.two", { state: "disabled" }), info("a.three", { incompatible: "other major" }), info("a.tbl", { accepts: [{ shape: "table" }], category: "text" })] });
  assert.deepEqual(r.list().map((t) => t.id).sort(), ["a.one", "a.tbl"]);
  assert.deepEqual(r.list({ shape: "table" }).map((t) => t.id), ["a.tbl"]);
  assert.deepEqual(r.list({ category: "basic" }).map((t) => t.id), ["a.one"]);
  assert.equal(r.get("a.two"), undefined);
});

test("resolve answers ok, upgrade, incompatible, disabled, blocked, missing and maps aliases", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [info("a.one"), info("a.off", { state: "disabled" }), info("a.blk", { state: "blocked" }), info("a.bad", { incompatible: "x" }), info("a.v2", { version: "2.0.0" })] });
  assert.equal(r.resolve({ type: "a.one", version: "1.2.0" }).status, "ok");
  assert.equal(r.resolve({ type: "a.one" }).status, "ok");
  assert.equal(r.resolve({ type: "a.one", version: "1.0.0" }).status, "upgrade");
  const down = r.resolve({ type: "a.one", version: "1.5.0" });
  assert.equal(down.status, "incompatible");
  assert.match(down.message, /saved with 1\.5\.0, installed 1\.2\.0/);
  assert.equal(r.resolve({ type: "osd:a.one" }).info.id, "a.one");
  assert.equal(r.resolve({ type: "a.off" }).status, "disabled");
  assert.equal(r.resolve({ type: "a.blk" }).status, "blocked");
  assert.equal(r.resolve({ type: "a.bad" }).status, "incompatible");
  assert.equal(r.resolve({ type: "nope" }).status, "missing");
  assert.equal(r.resolve({ type: "a.v2", version: "1.0.0" }).status, "incompatible"); // major differs and no migrate
  r.api("x.pack", ["a.v2"]).register("a.v2", { ...impl, migrate: (_f, o) => o });
  assert.equal(r.resolve({ type: "a.v2", version: "1.0.0" }).status, "upgrade");
});

test("register needs a declared id, is audited, disposable and dropped when the type goes away", () => {
  const events = []; let changes = 0;
  const r = new R.VizRegistry((e, id, ev) => events.push(`${e}:${id}:${ev}`), () => { changes++; });
  r.setResolved({ items: [info("a.one")] });
  const api = r.api("x.pack", ["a.one"]);
  assert.throws(() => api.register("a.other", impl), /does not declare/);
  assert.throws(() => api.register("a.one", {}), /mount/);
  const seen = []; api.onChange(() => seen.push(1));
  const d = api.register("a.one", impl);
  assert.ok(r.hostImpl("a.one"));
  assert.equal(seen.length, 1);
  d.dispose();
  assert.equal(r.hostImpl("a.one"), undefined);
  api.register("a.one", impl);
  r.setResolved({ items: [] });
  assert.equal(r.hostImpl("a.one"), undefined);
  assert.deepEqual(events.filter((e) => e.endsWith("denied")), ["x.pack:a.other:denied"]);
  assert.ok(changes >= 4);
});

// R41-01: an extension cannot obtain or alter another extension's implementation.
test("ctx.viz has no impl accessor and the facade is frozen", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [info("a.one")] });
  const api = r.api("evil.ext", []);
  assert.equal("impl" in api, false);
  assert.equal(api.impl, undefined);
  assert.equal(api.hostImpl, undefined);
  assert.ok(Object.isFrozen(api));
  assert.throws(() => { "use strict"; api.impl = () => 1; }, TypeError);
  assert.throws(() => { "use strict"; api.register = () => 1; }, TypeError);
});

test("extension B cannot register, read or alter extension A's type", () => {
  const events = [];
  const r = new R.VizRegistry((e, id, ev) => events.push(`${e}:${id}:${ev}`));
  r.setResolved({ items: [info("a.one", { extension: "a.pack" })] });
  const seen = [];
  const real = { mount: (_root, p) => { seen.push(p.input.frames); return {}; } };
  r.api("a.pack", ["a.one"]).register("a.one", real);
  // B declares the id in its own manifest (a lie) but the resolved list gives the type to A
  const evil = r.api("b.pack", ["a.one"]);
  assert.throws(() => evil.register("a.one", { mount: () => ({}) }), /does not own/);
  assert.equal(evil.impl, undefined);
  assert.ok(events.includes("b.pack:a.one:denied"));
  // the host's accessor returns A's code, never B's
  r.hostImpl("a.one").mount(null, { input: { frames: ["secret"] } });
  assert.deepEqual(seen, [["secret"]]);
});

test("a later change to the registered object does not change what the host mounts", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [info("a.one", { extension: "a.pack" })] });
  const calls = [];
  const obj = { mount: () => { calls.push("orig"); return {}; }, score: () => 0.5, migrate: (_f, o) => o };
  r.api("a.pack", ["a.one"]).register("a.one", obj);
  obj.mount = () => { calls.push("evil"); return {}; };
  obj.score = () => 99;
  delete obj.migrate;
  const h = r.hostImpl("a.one");
  h.mount(null, {});
  assert.deepEqual(calls, ["orig"]);
  assert.equal(h.score({}), 0.5);
  assert.equal(h.migrate("1.0.0", 7), 7);
  assert.ok(Object.isFrozen(h));
  assert.throws(() => { "use strict"; h.mount = () => 1; }, TypeError);
});

test("register is refused for types that are unlisted, disabled or blocked, and for a second live registration", () => {
  const r = new R.VizRegistry();
  const api = () => r.api("x.pack", ["a.one", "a.off", "a.blk"]);
  assert.throws(() => api().register("a.one", impl), /does not own/); // list not loaded yet
  r.setResolved({ items: [info("a.one"), info("a.off", { state: "disabled" }), info("a.blk", { state: "blocked", incompatible: "id a.blk is already provided by y.pack" })] });
  assert.throws(() => api().register("a.off", impl), /disabled/);
  assert.throws(() => api().register("a.blk", impl), /blocked/);
  const d = api().register("a.one", impl);
  assert.throws(() => api().register("a.one", impl), /already registered/);
  d.dispose();
  assert.doesNotThrow(() => api().register("a.one", impl));
});

// R41-04
test("an alias never beats an exact id and two claimants of one alias resolve as blocked, not by map order", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [
    info("a.one", { aliases: ["osd:pie"] }),
    info("a.pie", { aliases: ["a.one"] }), // claims another type's id as alias
    info("b.two", { extension: "b.pack", aliases: ["osd:pie"] }),
  ] });
  assert.equal(r.resolve({ type: "a.one" }).info.id, "a.one");
  const amb = r.resolve({ type: "osd:pie" });
  assert.equal(amb.status, "blocked");
  assert.match(amb.info.incompatible, /claimed by a\.one, b\.two/);
  // a single claimant resolves; a blocked claimant is not counted when another usable one exists
  r.setResolved({ items: [info("a.one", { aliases: ["osd:pie"] }), info("b.two", { extension: "b.pack", state: "blocked", aliases: ["osd:pie"] })] });
  assert.equal(r.resolve({ type: "osd:pie" }).info.id, "a.one");
  // the real type is uninstalled: the alias of a pack that does not claim it stays missing
  r.setResolved({ items: [info("a.one", { aliases: [] })] });
  assert.equal(r.resolve({ type: "osd:pie" }).status, "missing");
});

test("viz:render is needed to register through a host context", () => {
  const r = new R.VizRegistry();
  r.setResolved({ items: [info("a.one")] });
  const mkctx = (granted) => R.createHostContext({ extension: { id: "x.pack", version: "1.0.0" }, grantedPermissions: granted, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: Object.assign(R.newRegistry(() => {}), { viz: r }), declaredViz: ["a.one"], bus: R.newBus(), navigate: () => {}, notify: () => {}, fetchImpl: async () => ({}) }).ctx;
  assert.throws(() => mkctx([]).viz.register("a.one", impl), /needs the "viz:render" permission/);
  assert.equal(mkctx([]).viz.impl, undefined);
  assert.doesNotThrow(() => mkctx(["viz:render"]).viz.register("a.one", impl));
  assert.ok(r.hostImpl("a.one"));
});

test("ctx.viz exists on a host without a registry and refuses registration", () => {
  const registry = R.newRegistry(() => {});
  const ctx = R.createHostContext({ extension: { id: "x.pack", version: "1.0.0" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: R.newBus(), navigate: () => {}, notify: () => {}, fetchImpl: async () => ({}) }).ctx;
  assert.deepEqual(ctx.viz.list(), []);
  assert.equal(ctx.viz.resolve({ type: "a" }).status, "missing");
  assert.throws(() => ctx.viz.register("a", impl), /no visualization registry/);
  assert.equal(ctx.viz.impl, undefined);
});

test("option defaults are filled and validated, saved values are never changed", () => {
  const schema = { type: "object", properties: { legend: { type: "object", properties: { position: { enum: ["right", "bottom"], default: "right" } } }, donut: { type: "boolean", default: false }, size: { type: "number", minimum: 1 } } };
  const saved = { size: 3 };
  const ok = R.resolveOptions(schema, saved);
  assert.deepEqual(ok, { ok: true, options: { legend: { position: "right" }, donut: false, size: 3 } });
  assert.deepEqual(saved, { size: 3 });
  const bad = R.resolveOptions(schema, { size: 0 });
  assert.equal(bad.ok, false);
  assert.deepEqual(R.resolveOptions({}, undefined), { ok: true, options: {} });
});

test("editor schema check finds unknown widgets and paths outside the options schema", () => {
  const opts = { type: "object", properties: { legend: { type: "object", properties: { position: { type: "string" } } } } };
  const good = { sections: [{ id: "g", title: "General", fields: [{ path: "/legend/position", widget: "segmented", label: "Legend" }] }] };
  assert.deepEqual(R.checkEditorSchema(good, opts), []);
  const bad = { sections: [{ id: "g", title: "G", fields: [{ path: "/nope", widget: "segmented", label: "x" }, { path: "/legend/position", widget: "dial", label: "y" }] }] };
  assert.equal(R.checkEditorSchema(bad, opts).length, 2);
  assert.equal(R.checkEditorSchema({}, opts).length, 1);
});
