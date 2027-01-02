// flake-b216: the harness retries with a new port when the picked one was taken before the server bound it.
import { test } from "node:test";
import assert from "node:assert/strict";
import { startOnFreePort, isPortClash } from "../harness/ports.mjs";

test("a port clash is retried on a new port", async () => {
  const ports = [1, 2, 3]; const seen = [];
  const r = await startOnFreePort(async (p) => { seen.push(p); if (p < 3) throw new Error("server did not start: listen tcp 127.0.0.1:" + p + ": bind: address already in use"); return p; }, { pick: async () => ports.shift() });
  assert.equal(r, 3); assert.deepEqual(seen, [1, 2, 3]);
});
test("the retry is bounded to three tries", async () => {
  let n = 0;
  await assert.rejects(startOnFreePort(async () => { n++; throw new Error("address already in use"); }, { pick: async () => 1 }), /address already in use/);
  assert.equal(n, 3);
});
test("any other failure is not retried", async () => {
  let n = 0;
  await assert.rejects(startOnFreePort(async () => { n++; throw new Error("server did not start: bad flag"); }, { pick: async () => 1 }), /bad flag/);
  assert.equal(n, 1);
  assert.ok(isPortClash(new Error("EADDRINUSE")) && !isPortClash(new Error("x")));
});

import { createServer } from "node:http";
import { EventEmitter } from "node:events";
import { waitHealthy } from "../harness/ports.mjs";

test("a healthy answer from another process does not count when our child exited (bind failed)", async () => {
  const other = createServer((q, r) => r.end("ok")); // someone else's server holds the port and answers /healthz
  await new Promise((r) => other.listen(0, "127.0.0.1", r));
  const url = "http://127.0.0.1:" + other.address().port;
  const child = Object.assign(new EventEmitter(), { exitCode: null, signalCode: null, kill() {} });
  setTimeout(() => { child.exitCode = 1; }, 50); // our server dies: address already in use
  try {
    await assert.rejects(waitHealthy(url, child, () => "listen tcp: bind: address already in use", { graceMs: 150 }), /address already in use/);
  } finally { other.close(); }
});
test("a live child with a healthy answer is accepted", async () => {
  const mine = createServer((q, r) => r.end("ok"));
  await new Promise((r) => mine.listen(0, "127.0.0.1", r));
  try { await waitHealthy("http://127.0.0.1:" + mine.address().port, { exitCode: null, signalCode: null, kill() {} }, () => "", { graceMs: 20 }); } finally { mine.close(); }
});
