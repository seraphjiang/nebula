// ctx.journey: the emitter allowlist, modes, permission, batching, local ring (X33.2c).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-journey-")), "host.mjs");
await build({ stdin: { contents: 'export * from "./host"; export * from "./journey";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const J = await import(pathToFileURL(out).href);

const svc = (o = {}) => { let t = Date.parse("2026-12-27T12:00:00Z"); const s = J.newJourneyService({ mode: "local", now: () => t, meta: () => ({ route: "/explorer", app: "1.0" }), ...o }); s.tick = (ms) => { t += ms; }; return s; };
const EXT = { id: "nebula.explorer", version: "1.0.0" };

test("off records nothing and the ring stays empty", () => {
  const s = svc({ mode: "off" });
  const h = s.handle(EXT, true).step({ action: { kind: "click", target: "run" } });
  h.end();
  assert.equal(h.index, -1);
  assert.deepEqual(s.local(), []);
});

test("a step without the journey:emit permission records nothing", () => {
  const s = svc();
  const api = s.handle(EXT, false);
  assert.equal(api.mode, "off");
  api.step({ action: { kind: "click", target: "run" } }).end();
  assert.deepEqual(s.local(), []);
});

test("local mode keeps steps in the ring, with expected, observed and a mismatch outcome", () => {
  const s = svc();
  const api = s.handle(EXT, true);
  const h = api.step({ action: { kind: "click", target: "run-query", classHint: "read" }, expect: { kind: "count", value: 10 } });
  h.observe({ kind: "count", value: 3 });
  s.tick(40); h.end();
  const j = s.local();
  assert.equal(j.length, 1);
  const st = j[0].steps[0];
  assert.equal(st.outcome, "mismatch");
  assert.equal(st.durationMs, 40);
  assert.equal(st.route, "/explorer");
  assert.deepEqual(st.ext, EXT);
  assert.match(j[0].header.id, /^[0-9A-HJKMNP-TV-Z]{26}$/);
  assert.match(st.spanId, /^[0-9a-f]{16}$/);
});

test("params are deny by default: only registered fields, by class; banned names are never registered", () => {
  const s = svc();
  const api = s.handle(EXT, true);
  api.fields({ "/explorer": { range: { class: "enum", values: ["1h", "24h"] }, limit: { class: "number", max: 100 }, token: { class: "public" } } });
  api.step({ route: "/explorer", params: { range: "1h", limit: 500, token: "SECRET-A", q: "SECRET-B", other: "SECRET-C" }, queryKeys: ["range", "q"], action: { kind: "navigate", target: "nav" } }).end();
  const st = s.local()[0].steps[0];
  assert.deepEqual(st.params, { range: "1h", limit: "redacted" });
  assert.deepEqual([...st.paramsDropped].sort(), ["other", "q", "token"]);
  assert.ok(!JSON.stringify(s.local()).includes("SECRET"));
});

test("text input records the length only, never the value", () => {
  const s = svc();
  s.handle(EXT, true).step({ action: { kind: "input", target: "query", value: "SECRET-QUERY", inputLength: 12 } }).end();
  const a = s.local()[0].steps[0].action;
  assert.equal(a.valueClass, "redacted");
  assert.equal(a.value, undefined);
  assert.equal(a.inputLength, 12);
  assert.ok(!JSON.stringify(s.local()).includes("SECRET"));
});

test("id-hash never keeps the id in local mode and sends it only in server mode", async () => {
  const sent = [];
  const local = svc();
  const f = { "/traces/:id": { id: { class: "id-hash" } } };
  local.handle(EXT, true).fields(f);
  local.handle(EXT, true).step({ route: "/traces/:id", params: { id: "0af7651916cd43dd" }, action: { kind: "navigate", target: "nav" } }).end();
  assert.ok(!JSON.stringify(local.local()).includes("0af765"));
  const srv = svc({ mode: "server", send: async (b) => { sent.push(b); } });
  srv.handle(EXT, true).fields(f);
  srv.handle(EXT, true).step({ route: "/traces/:id", params: { id: "0af7651916cd43dd" }, action: { kind: "navigate", target: "nav" } }).end();
  await srv.flush();
  assert.equal(sent[0].steps[0].params.id, "id:0af7651916cd43dd");
});

test("server mode batches finished steps and nothing is sent in local mode", async () => {
  const sent = [];
  const loc = svc({ send: async (b) => { sent.push(b); } });
  loc.handle(EXT, true).step({ action: { kind: "click", target: "x" } }).end();
  await loc.flush();
  assert.equal(sent.length, 0, "local mode never sends");
  const srv = svc({ mode: "server", send: async (b) => { sent.push(b); } });
  const a = srv.handle(EXT, true);
  a.step({ action: { kind: "click", target: "a" } }).end();
  a.step({ action: { kind: "click", target: "b" } }).end("error", "api.403");
  await srv.flush();
  assert.equal(sent.length, 1);
  assert.equal(sent[0].schema, "1");
  assert.equal(sent[0].steps.length, 2);
  assert.equal(sent[0].steps[1].errorCode, "api.403");
  assert.equal(srv.local().length, 0, "server mode keeps no local copy");
});

test("pause stops recording and ends the journey; resume starts a new one", () => {
  const s = svc();
  const a = s.handle(EXT, true);
  a.step({ action: { kind: "click", target: "a" } }).end();
  s.setPaused(true);
  a.step({ action: { kind: "click", target: "b" } }).end();
  s.setPaused(false);
  a.step({ action: { kind: "click", target: "c" } }).end();
  const j = s.local();
  assert.equal(j.length, 2);
  assert.deepEqual(j.map((x) => x.steps.map((y) => y.action.target)), [["a"], ["c"]]);
});

test("setMode off clears the ring", () => {
  const s = svc();
  s.handle(EXT, true).step({ action: { kind: "click", target: "a" } }).end();
  s.setMode("off");
  assert.deepEqual(s.local(), []);
});

test("idle journey ends and a new one starts; the ring is bounded", () => {
  const s = svc({ idleMs: 1000, maxLocalJourneys: 3 });
  const a = s.handle(EXT, true);
  for (let i = 0; i < 6; i++) { a.step({ action: { kind: "click", target: "t" + i } }).end(); s.tick(2000); }
  assert.equal(s.local().length, 3);
  assert.equal(new Set(s.local().map((j) => j.header.id)).size, 3);
});

test("trackCommand records ok and error steps and rethrows", async () => {
  const s = svc();
  const a = s.handle(EXT, true);
  assert.equal(await a.trackCommand("ext.nebula.x", async () => 7), 7);
  await assert.rejects(a.trackCommand("ext.nebula.y", async () => { const e = new Error("boom SECRET"); e.code = "api.500"; throw e; }), /boom/);
  const st = s.local()[0].steps;
  assert.deepEqual(st.map((x) => x.outcome), ["ok", "error"]);
  assert.equal(st[1].errorCode, "api.500");
  assert.ok(!JSON.stringify(s.local()).includes("SECRET"));
});

test("an open step is the parent of API calls (current) and a step never ended times out", async () => {
  const s = svc({ stepTimeoutMs: 20 });
  const h = s.handle(EXT, true).step({ action: { kind: "click", target: "a" } });
  assert.equal(s.current().spanId, h.spanId);
  assert.match(s.current().traceId, /^[0-9a-f]{32}$/);
  await new Promise((r) => setTimeout(r, 60));
  assert.equal(s.local()[0].steps[0].outcome, "timeout");
  assert.equal(s.current(), null);
});

test("logs accept codes only", () => {
  const s = svc();
  s.log("ext.load_failed", "error");
  s.log("Free text with spaces SECRET");
  assert.deepEqual(s.local()[0].logs.map((l) => l.code), ["ext.load_failed"]);
});

test("createHostContext: ctx.journey is off without a service, and permission gated with one", () => {
  const mk = (extra) => J.createHostContext({ extension: { id: "x.a", version: "1.0.0" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry: J.newRegistry(() => {}), bus: J.newBus(), navigate: () => {}, notify: () => {}, fetchImpl: async () => ({}), ...extra });
  const bare = mk().ctx.journey;
  assert.equal(bare.mode, "off");
  assert.equal(bare.step({ action: { kind: "click", target: "a" } }).index, -1);
  const registry = J.newRegistry(() => {});
  const s = svc();
  registry.journey = s;
  mk({ registry, grantedPermissions: [] }).ctx.journey.step({ action: { kind: "click", target: "a" } }).end();
  assert.equal(s.local().length, 0);
  mk({ registry, grantedPermissions: ["journey:emit"] }).ctx.journey.step({ action: { kind: "click", target: "a" } }).end();
  assert.equal(s.local()[0].steps[0].ext.id, "x.a");
});
