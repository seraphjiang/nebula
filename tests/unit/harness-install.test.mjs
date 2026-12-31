import test from "node:test";
import assert from "node:assert/strict";
import { installExtension } from "../harness/server.mjs";

// flake-31: installExtension is safe to repeat and survives one failed first call.
const res = (status, body = "{}") => ({ status, text: async () => body });
const script = (steps) => { const calls = []; const fetch = async (u, o) => { calls.push(o.method + " " + u); const s = steps.shift(); if (s instanceof Error) throw s; return s; }; return { fetch, calls }; };
const io = (f) => ({ fetch: f, wait: 1 });

test("a 409 already_installed counts as installed and the extension is still enabled", async () => {
  const { fetch, calls } = script([res(409, '{"code":"already_installed"}'), res(200)]);
  await installExtension("http://x", "t", "a.b", [], io(fetch));
  assert.deepEqual(calls, ["POST http://x/v1/extensions", "PATCH http://x/v1/extensions/a.b"]);
});

test("a fetch failure on the first POST is retried once", async () => {
  const { fetch, calls } = script([new TypeError("fetch failed"), res(201), res(200)]);
  await installExtension("http://x", "t", "a.b", [], io(fetch));
  assert.equal(calls.length, 3);
  const twice = script([new TypeError("fetch failed"), new TypeError("fetch failed")]);
  await assert.rejects(installExtension("http://x", "t", "a.b", [], io(twice.fetch)), /fetch failed/);
});

test("another 409, or any other status, still fails and names the status", async () => {
  await assert.rejects(installExtension("http://x", "t", "a.b", [], io(script([res(409, '{"code":"conflict"}')]).fetch)), /install a\.b: 409/);
  await assert.rejects(installExtension("http://x", "t", "a.b", [], io(script([res(500, "boom")]).fetch)), /install a\.b: 500/);
  await assert.rejects(installExtension("http://x", "t", "a.b", [], io(script([res(201), res(403, "no")]).fetch)), /enable a\.b: 403/);
});

import { fixtureEnv } from "../harness/server.mjs";
test("X25.p28-4: a hostile fixture starts the server with the scan in warn mode, unless the caller chose a mode", () => {
  assert.equal(fixtureEnv(["/x/page-sbx-hostile"], {}).NEBULA_EXTENSIONS_SCAN_MODE, "warn");
  assert.equal(fixtureEnv(["/x/page-sbx-benign"], {}).NEBULA_EXTENSIONS_SCAN_MODE, undefined);
  assert.equal(fixtureEnv(["/x/page-sbx-hostile"], { NEBULA_EXTENSIONS_SCAN_MODE: "enforce" }).NEBULA_EXTENSIONS_SCAN_MODE, "enforce");
  assert.deepEqual(fixtureEnv([], { A: "1" }), { A: "1" });
});
