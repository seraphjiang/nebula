// ctx.time: shared range, unlink, defaults, validation, persistence (X24.0).
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-time-")), "host.mjs");
await build({ stdin: { contents: 'export * from "./host"; export * from "./time";', resolveDir: resolve(here, "../src"), loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const H = await import(pathToFileURL(out).href);

const ctxFor = (registry, id) => H.createHostContext({
  extension: { id, version: "1.0.0" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}),
  registry, bus: H.newBus(), navigate: () => {}, notify: () => {}, fetchImpl: async () => ({}),
});

test("resolveTimeRange accepts relative and RFC 3339, refuses the rest", () => {
  const now = Date.parse("2026-03-04T10:00:00Z");
  assert.deepEqual(H.resolveTimeRange({ from: "now-15m", to: "now" }, now), { from: now - 15 * 60000, to: now });
  assert.ok(H.resolveTimeRange({ from: "2026-03-04T09:00:00Z", to: "2026-03-04T09:30:00+00:00" }, now));
  for (const bad of [{ from: "now", to: "now-1h" }, { from: "yesterday", to: "now" }, { from: "now-5x", to: "now" }, { from: "now-1h" }, null, { from: "2026-03-04", to: "now" }]) assert.equal(H.resolveTimeRange(bad, now), null, JSON.stringify(bad));
});

test("a range set by one extension reaches every linked extension; ranges are copies and frozen", () => {
  const registry = H.newRegistry(() => {});
  const a = ctxFor(registry, "x.a").ctx, b = ctxFor(registry, "x.b").ctx;
  assert.deepEqual({ ...a.time.range }, { from: "now-1h", to: "now" });
  const seen = [];
  b.time.subscribe((s) => seen.push(s.range.from));
  a.time.set({ from: "now-6h", to: "now" });
  assert.equal(b.time.range.from, "now-6h");
  assert.deepEqual(seen, ["now-6h"]);
  assert.throws(() => { "use strict"; b.time.range.from = "now-1m"; }, TypeError);
  const input = { from: "now-2h", to: "now" };
  a.time.set(input); input.from = "now-9h";
  assert.equal(b.time.range.from, "now-2h");
});

test("invalid ranges are refused and change nothing", () => {
  const registry = H.newRegistry(() => {});
  const a = ctxFor(registry, "x.a").ctx;
  assert.throws(() => a.time.set({ from: "now", to: "now-1h" }), /invalid time range/);
  assert.throws(() => a.time.set({ from: "x", to: "now" }), /invalid time range/);
  assert.equal(a.time.range.from, "now-1h");
});

test("unlink keeps a range of the page's own, in both directions; link follows again", () => {
  const registry = H.newRegistry(() => {});
  const a = ctxFor(registry, "x.a").ctx, b = ctxFor(registry, "x.b").ctx;
  a.time.set({ from: "now-6h", to: "now" });
  b.time.unlink();
  assert.equal(b.time.linked, false);
  assert.equal(b.time.range.from, "now-6h"); // starts from what was shared
  a.time.set({ from: "now-24h", to: "now" });
  assert.equal(b.time.range.from, "now-6h"); // shared change does not reach it
  b.time.set({ from: "now-5m", to: "now" });
  assert.equal(a.time.range.from, "now-24h"); // and its own change does not leak
  b.time.link();
  assert.equal(b.time.linked, true);
  assert.equal(b.time.range.from, "now-24h");
});

test("setDefault applies only until a range was chosen, and does not count as chosen", () => {
  const registry = H.newRegistry(() => {});
  const a = ctxFor(registry, "x.a").ctx, b = ctxFor(registry, "x.b").ctx;
  a.time.setDefault({ from: "now-15m", to: "now" });
  assert.equal(b.time.range.from, "now-15m");
  b.time.setDefault({ from: "now-1h", to: "now" }); // a later page may still set its natural default
  assert.equal(a.time.range.from, "now-1h");
  a.time.set({ from: "now-7d", to: "now" });
  b.time.setDefault({ from: "now-15m", to: "now" });
  assert.equal(a.time.range.from, "now-7d");
});

test("the shared range is remembered through the persistence hook; a broken store is not fatal", () => {
  let saved = null;
  const svc = H.newTimeService({ load: () => saved, save: (r) => { saved = r; } });
  svc.set({ from: "now-6h", to: "now" });
  assert.deepEqual(saved, { from: "now-6h", to: "now" });
  const again = H.newTimeService({ load: () => saved, save: () => {} });
  assert.equal(again.range.from, "now-6h");
  assert.equal(again.chosen, true);
  again.setDefault({ from: "now-15m", to: "now" });
  assert.equal(again.range.from, "now-6h");
  const bad = H.newTimeService({ load: () => { throw new Error("blocked"); }, save: () => { throw new Error("blocked"); } });
  bad.set({ from: "now-2h", to: "now" });
  assert.equal(bad.range.from, "now-2h");
  assert.equal(H.newTimeService({ load: () => ({ from: "junk", to: "now" }), save() {} }).range.from, "now-1h");
});

test("disposing an extension drops its subscriptions", () => {
  const registry = H.newRegistry(() => {});
  const a = ctxFor(registry, "x.a"), b = ctxFor(registry, "x.b");
  let n = 0;
  b.ctx.time.subscribe(() => { n++; });
  b.dispose();
  a.ctx.time.set({ from: "now-3h", to: "now" });
  assert.equal(n, 0);
});
