// The first-party journey wrapper (extensions/_shared/src/telemetry.ts, X33.2e): off mode leaves a function untouched, steps carry what the
// spec says and nothing else, errors become codes, a failing recorder never changes the action.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "ext-telemetry-")), "t.mjs");
await build({ stdin: { contents: 'export * from "./extensions/_shared/src/telemetry"; export * from "./packages/sdk/src/journey";', resolveDir: root, loader: "ts" }, outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const T = await import(pathToFileURL(out).href);

const ctxWith = (mode) => { const svc = T.newJourneyService({ mode, meta: () => ({ route: "/traces" }) }); return { ctx: { journey: svc.handle({ id: "nebula.trace", version: "1.0.0" }, true) }, svc }; };

test("off mode runs the function unchanged and records nothing", () => {
  const { ctx, svc } = ctxWith("off");
  const f = (a, b) => a + b;
  assert.equal(T.track(ctx, { kind: "click", target: "x" }, f)(1, 2), 3);
  assert.deepEqual(svc.local(), []);
});

test("a step records target, expectation, observation and a bucketed count; the arguments are never recorded", async () => {
  const { ctx, svc } = ctxWith("local");
  const run = T.track(ctx, { kind: "click", target: "search", expect: { kind: "count", target: "rows", value: "some" } }, async (text) => { return text.length; },
    () => ({ observed: { kind: "count", target: "rows", value: "none" } }));
  assert.equal(await run("SECRET-TEXT"), 11);
  const st = svc.local()[0].steps[0];
  assert.equal(st.outcome, "mismatch");
  assert.equal(st.action.target, "search");
  assert.ok(!JSON.stringify(svc.local()).includes("SECRET"));
});

test("errors become codes and are rethrown", async () => {
  const { ctx, svc } = ctxWith("local");
  const run = T.track(ctx, { kind: "click", target: "x" }, async () => { const e = new Error("SECRET message"); e.code = "HTTP_500"; throw e; });
  await assert.rejects(run(), /SECRET message/);
  const st = svc.local()[0].steps[0];
  assert.equal(st.outcome, "error");
  assert.equal(st.errorCode, "http_500");
  assert.ok(!JSON.stringify(svc.local()).includes("SECRET"));
});

test("only relative ranges are recorded, buckets hide counts", () => {
  assert.equal(T.relRange({ from: "now-1h", to: "now" }), "now-1h");
  assert.equal(T.relRange({ from: "2026-01-01T00:00:00Z", to: "now" }), undefined);
  assert.equal(T.relRange({ from: "now-1h", to: "2026-01-01T00:00:00Z" }), undefined);
  assert.deepEqual([0, 3, 50].map(T.bucket), ["none", "some", "many"]);
});

test("a recorder that throws never changes the action", () => {
  const ctx = { journey: { mode: "local", step() { throw new Error("recorder down"); } } };
  assert.equal(T.track(ctx, { kind: "click", target: "x" }, () => 42)(), 42);
});
