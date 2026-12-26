// Extension point registry (ADR 0001): delivery, isolation between extensions, schema re-check, lifecycle.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-points-")), "host.mjs");
await build({ stdin: { contents: 'export * from "./host"; export * from "./points";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const H = await import(pathToFileURL(out).href);

const SCHEMA = { type: "object", required: ["id", "kind"], properties: { id: { type: "string" }, kind: { enum: ["logs", "metrics"] } }, additionalProperties: false };
const point = (contributions, over = {}) => ({ id: "owner.source", version: "1.2.0", owner: "x.owner", ownerVersion: "1.0.0", schema: SCHEMA, contributions, ...over });
const contrib = (extension, index, data, version = "1.0.0") => ({ extension, version, index, data });

function world() {
  const registry = H.newRegistry(() => {});
  H.attachPoints(registry);
  const mk = (id, declaredPoints) => H.createHostContext({
    extension: { id, version: "1.0.0" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}),
    registry, bus: H.newBus(), navigate: () => {}, notify: () => {}, declaredPoints, fetchImpl: async () => ({}),
  });
  return { registry, mk };
}

test("owner receives validated contributions, frozen and private", () => {
  const { registry, mk } = world();
  const owner = mk("x.owner", { provides: ["owner.source"] });
  const got = [];
  owner.ctx.points.provide("owner.source", { onContribution: (c) => { got.push(c); } });
  const raw = { id: "splunk", kind: "logs" };
  registry.points.setResolved([point([contrib("x.splunk", 0, raw)])]);
  assert.equal(got.length, 1);
  assert.deepEqual({ ...got[0].data }, raw);
  assert.equal(got[0].extension, "x.splunk");
  assert.equal(got[0].pointVersion, "1.2.0");
  assert.equal(got[0].key, "splunk");
  assert.ok(Object.isFrozen(got[0].data));
  assert.throws(() => { "use strict"; got[0].data.kind = "metrics"; }, TypeError);
  raw.kind = "metrics"; // the server's copy is not shared with the owner
  assert.equal(got[0].data.kind, "logs");
});

test("an extension can only provide the points it declares, and only one owner per point", () => {
  const { registry, mk } = world();
  const intruder = mk("x.intruder", { provides: [] });
  assert.throws(() => intruder.ctx.points.provide("owner.source", { onContribution() {} }), /does not declare the point/);
  const liar = mk("x.liar", { provides: ["owner.source"] });
  const owner = mk("x.owner", { provides: ["owner.source"] });
  owner.ctx.points.provide("owner.source", { onContribution() {} });
  assert.throws(() => liar.ctx.points.provide("owner.source", { onContribution() {} }), /already does/);
  assert.ok(registry.audit.some((a) => a.kind === "point" && a.event === "denied" && a.extension === "x.intruder"));
});

test("a declared owner that is not the one the server resolved receives nothing", () => {
  const { registry, mk } = world();
  const other = mk("x.other", { provides: ["owner.source"] });
  const got = [];
  other.ctx.points.provide("owner.source", { onContribution: (c) => { got.push(c); } });
  registry.points.setResolved([point([contrib("x.a", 0, { id: "a", kind: "logs" })])]); // owner is x.owner
  assert.equal(got.length, 0);
});

test("contributions that break the schema are dropped and audited, valid ones still arrive", () => {
  const { registry, mk } = world();
  const got = [];
  mk("x.owner", { provides: ["owner.source"] }).ctx.points.provide("owner.source", { onContribution: (c) => { got.push(c.key); } });
  registry.points.setResolved([point([contrib("x.a", 0, { id: "ok", kind: "logs" }), contrib("x.a", 1, { id: "bad", kind: "traces" }), contrib("x.a", 2, { id: "extra", kind: "logs", evil: 1 })])]);
  assert.deepEqual(got, ["ok"]);
  assert.equal(registry.audit.filter((a) => a.event === "denied" && a.kind === "point").length, 2);
});

test("late handlers get existing contributions, later updates dispose and deliver the difference", () => {
  const { registry, mk } = world();
  registry.points.setResolved([point([contrib("x.a", 0, { id: "a", kind: "logs" })])]);
  const log = [];
  mk("x.owner", { provides: ["owner.source"] }).ctx.points.provide("owner.source", { onContribution: (c) => { log.push("add " + c.key); return { dispose: () => log.push("drop " + c.key) }; } });
  assert.deepEqual(log, ["add a"]);
  registry.points.setResolved([point([contrib("x.a", 0, { id: "a", kind: "logs" }), contrib("x.b", 0, { id: "b", kind: "metrics" })])]);
  assert.deepEqual(log, ["add a", "add b"]); // unchanged contribution is not redelivered
  registry.points.setResolved([point([contrib("x.b", 0, { id: "b", kind: "metrics" })])]);
  assert.deepEqual(log, ["add a", "add b", "drop a"]);
  registry.points.setResolved([]); // the owner was disabled
  assert.deepEqual(log, ["add a", "add b", "drop a", "drop b"]);
});

test("disposing the owner disposes every delivered contribution and lets another extension take over", () => {
  const { registry, mk } = world();
  const log = [];
  const owner = mk("x.owner", { provides: ["owner.source"] });
  owner.ctx.points.provide("owner.source", { onContribution: (c) => ({ dispose: () => log.push("drop " + c.key) }) });
  registry.points.setResolved([point([contrib("x.a", 0, { id: "a", kind: "logs" })])]);
  owner.dispose();
  assert.deepEqual(log, ["drop a"]);
  const next = mk("x.owner2", { provides: ["owner.source"] });
  next.ctx.points.provide("owner.source", { onContribution() {} }); // no longer "already provided"
});

test("implementations: only the declaring contributor attaches them, the owner sees them through the contribution", async () => {
  const { registry, mk } = world();
  const owner = mk("x.owner", { provides: ["owner.source"] });
  const seen = [];
  owner.ctx.points.provide("owner.source", { onContribution: (c) => { seen.push(c); }, onImplementation: (c) => seen.push("impl " + c.key) });
  registry.points.setResolved([point([contrib("x.a", 0, { id: "a", kind: "logs" })])]);
  const waiting = seen[0].whenImpl();
  assert.equal(seen[0].impl, undefined);

  const a = mk("x.a", { contributes: ["owner.source"] });
  const impl = { run: () => 42 };
  a.ctx.points.contribute("owner.source", "a", impl);
  assert.equal(seen[0].impl, impl);
  assert.equal(await waiting, impl);
  assert.ok(seen.includes("impl a"));

  const thief = mk("x.thief", { contributes: ["owner.source"] });
  assert.throws(() => thief.ctx.points.contribute("owner.source", "a", {}), /no active contribution/); // not its contribution
  const undeclared = mk("x.undeclared", {});
  assert.throws(() => undeclared.ctx.points.contribute("owner.source", "a", {}), /has not declared/);
  assert.throws(() => a.ctx.points.contribute("owner.source", "a", "string"), /object or a function/);
  assert.throws(() => a.ctx.points.contribute("owner.source", "nope", {}), /no active contribution/);
});

test("an extension cannot read another extension's contributions or the registry", () => {
  const { mk } = world();
  const a = mk("x.a", { contributes: ["owner.source"] });
  assert.deepEqual(Object.keys(a.ctx.points).sort(), ["contribute", "provide", "version"]);
  assert.equal(a.ctx.points.version("owner.source"), undefined); // only owners see a point's version
  assert.equal(a.ctx.points.points, undefined);
});

test("json schema subset used for the re-check", async () => {
  const jout = join(mkdtempSync(join(tmpdir(), "sdk-js-")), "j.mjs");
  await build({ entryPoints: [resolve(here, "../src/jsonschema.ts")], outfile: jout, bundle: true, format: "esm", logLevel: "silent" });
  const { validateJsonSchema: v } = await import(pathToFileURL(jout).href);
  const ok = (s, x) => assert.equal(v(s, x), undefined, JSON.stringify(x));
  const bad = (s, x, re) => assert.match(v(s, x) ?? "VALID", re, JSON.stringify(x));
  ok({ type: "object", required: ["a"], properties: { a: { type: "string", minLength: 1, maxLength: 3 } }, additionalProperties: false }, { a: "xy" });
  bad({ type: "object", required: ["a"] }, {}, /missing "a"/);
  bad({ type: "object", properties: { a: { type: "string" } } }, { a: 1 }, /\$\.a: expected string/);
  bad({ type: "object", properties: {}, additionalProperties: false }, { z: 1 }, /not allowed/);
  bad({ type: "string", maxLength: 2 }, "abc", /longer/);
  bad({ type: "string", pattern: "^[a-z]+$" }, "A1", /does not match/);
  bad({ type: "integer", minimum: 2 }, 1, /below/);
  bad({ type: "integer" }, 1.5, /expected integer/);
  ok({ type: "number" }, 1.5);
  bad({ type: "array", items: { type: "string" }, maxItems: 2 }, ["a", 1], /\[1\]/);
  bad({ type: "array", maxItems: 1 }, [1, 2], /more than/);
  bad({ enum: ["a", "b"] }, "c", /allowed values/);
  ok({ anyOf: [{ type: "string" }, { type: "number" }] }, 3);
  bad({ anyOf: [{ type: "string" }, { type: "number" }] }, true, /anyOf/);
  bad({ oneOf: [{ type: "number" }, { type: "integer" }] }, 3, /exactly one/);
  bad({ type: "null" }, 0, /expected null/);
  ok({ unknownKeyword: 1, type: "object" }, {}); // unknown keywords are the server's business
});
