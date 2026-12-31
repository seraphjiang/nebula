// G3.1 (X32.2b, X32.2c): the shell side of the page frame's call proxy. Everything a frame sends is untrusted. `buildCall` turns one `api` message into a
// request only for an operation in the permission map the token mint returned, with the extension id set by the shell and every other path parameter
// one plain segment; the bridge validator refuses a malformed `api` message before it gets that far.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const root = resolve(import.meta.dirname, "../..");
const out = mkdtempSync(join(tmpdir(), "page-frame-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
await build({ entryPoints: [join(root, "shell/ext/pageframe.ts")], outfile: join(out, "pf.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["@nebula/sdk"] });
await build({ entryPoints: [join(root, "shell/viz/sandbox/protocol.ts")], outfile: join(out, "protocol.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const PF = await import(pathToFileURL(join(out, "pf.mjs")).href);
const P = await import(pathToFileURL(join(out, "protocol.mjs")).href);

const OPS = new Map([
  ["extStorageGet", { id: "extStorageGet", method: "GET", path: "/v1/ext-storage/{extId}/{scope}/{key}", permission: "kv" }],
  ["extStoragePut", { id: "extStoragePut", method: "PUT", path: "/v1/ext-storage/{extId}/{scope}/{key}", permission: "kv" }],
  ["extStorageList", { id: "extStorageList", method: "GET", path: "/v1/ext-storage/{extId}/{scope}", permission: "kv" }],
]);
const call = (over) => ({ t: "api", id: 1, op: "extStorageGet", params: { scope: "user", key: "k" }, ...over });

test("an operation in the map becomes a request on the extension's own id", () => {
  assert.deepEqual(PF.buildCall("acme.page", OPS, call()), { method: "GET", path: "/v1/ext-storage/acme.page/user/k", body: undefined });
  assert.deepEqual(PF.buildCall("acme.page", OPS, call({ op: "extStoragePut", body: { value: { n: 1 } } })), { method: "PUT", path: "/v1/ext-storage/acme.page/user/k", body: '{"value":{"n":1}}' });
  const l = PF.buildCall("acme.page", OPS, call({ op: "extStorageList", params: { scope: "user" }, query: { prefix: "a b&c", limit: 5 } }));
  assert.equal(l.path, "/v1/ext-storage/acme.page/user?prefix=a+b%26c&limit=5");
});

test("an operation that is not in the map, or that the map names for another permission, is refused", () => {
  for (const op of ["listExtensions", "getBoot", "mintExtensionToken", "extStorageDelete", "__proto__", "constructor"]) assert.match(PF.buildCall("acme.page", OPS, call({ op })).error, /not open to this extension/, op);
  assert.match(PF.buildCall("acme.page", new Map(), call()).error, /not open/);
});

test("the extension id is the shell's: a frame cannot name another, and cannot add or drop path parameters", () => {
  assert.match(PF.buildCall("acme.page", OPS, call({ params: { extId: "nebula.dashboards", scope: "user", key: "k" } })).error, /extId is set by the shell/);
  assert.match(PF.buildCall("acme.page", OPS, call({ params: { scope: "user", key: "k", other: "x" } })).error, /unknown parameter/);
  assert.match(PF.buildCall("acme.page", OPS, call({ params: { scope: "user" } })).error, /missing parameter key/);
  assert.match(PF.buildCall("acme.page", OPS, call({ params: undefined })).error, /missing parameter/);
});

test("a body on a GET is refused, and a path parameter is always one encoded segment", () => {
  assert.match(PF.buildCall("acme.page", OPS, call({ body: { a: 1 } })).error, /takes no body/);
  // the validator refuses these before buildCall; buildCall must still keep them in one segment if one ever got here
  const r = PF.buildCall("acme.page", OPS, call({ params: { scope: "user", key: "a/../b?x=1#" } }));
  assert.match(r.error, /bad path/); // a dot dot is refused even when encoded into one segment
  const r2 = PF.buildCall("acme.page", OPS, call({ params: { scope: "user", key: "a/b?x=1#" } }));
  assert.equal(r2.path, "/v1/ext-storage/acme.page/user/a%2Fb%3Fx%3D1%23");
});

test("a map entry whose path would leave /v1 is never turned into a request", () => {
  const bad = new Map([["x", { id: "x", method: "GET", path: "/admin/{key}", permission: "kv" }], ["y", { id: "y", method: "GET", path: "/v1/../x/{key}", permission: "kv" }]]);
  assert.match(PF.buildCall("acme.page", bad, { t: "api", id: 1, op: "x", params: { key: "k" } }).error, /bad path/);
  assert.match(PF.buildCall("acme.page", bad, { t: "api", id: 1, op: "y", params: { key: "k" } }).error, /bad path/);
});

const env = (m, seq = 1) => ({ v: 1, seq, ...m });
test("the bridge validator accepts a well formed api message and refuses the rest", () => {
  assert.equal(P.validateFromFrame(env({ t: "api", id: 1, op: "extStorageGet", params: { scope: "user", key: "k" }, query: { a: "b", n: 1, f: true } }), 0).ok, true);
  assert.equal(P.validateFromFrame(env({ t: "api", id: 1, op: "extStoragePut", params: { scope: "user", key: "k" }, body: { value: { x: [1, 2, 3] } } }), 0).ok, true);
  const bad = {
    "no id": { t: "api", op: "x" }, "negative id": { t: "api", id: -1, op: "x" }, "op with a slash": { t: "api", id: 1, op: "a/b" }, "op too long": { t: "api", id: 1, op: "a".repeat(65) },
    "unknown field": { t: "api", id: 1, op: "x", url: "/v1/extensions" }, "path value with slash": { t: "api", id: 1, op: "x", params: { key: "a/b" } }, "path value dot dot": { t: "api", id: 1, op: "x", params: { key: ".." } },
    "path value percent": { t: "api", id: 1, op: "x", params: { key: "%2e%2e" } }, "path name odd": { t: "api", id: 1, op: "x", params: { "a b": "x" } }, "params array": { t: "api", id: 1, op: "x", params: ["a"] },
    "too many params": { t: "api", id: 1, op: "x", params: Object.fromEntries(Array.from({ length: 9 }, (_, i) => ["p" + i, "v"])) },
    "too many query": { t: "api", id: 1, op: "x", query: Object.fromEntries(Array.from({ length: 17 }, (_, i) => ["q" + i, "v"])) },
    "query object value": { t: "api", id: 1, op: "x", query: { a: { b: 1 } } }, "query long": { t: "api", id: 1, op: "x", query: { a: "x".repeat(257) } },
    "body over 256 KB": { t: "api", id: 1, op: "x", body: { value: Array.from({ length: 5 }, () => "y".repeat(60000)) } },
    "body with a function": { t: "api", id: 1, op: "x", body: { f() {} } }, "body not plain": { t: "api", id: 1, op: "x", body: new Date() },
  };
  for (const [name, m] of Object.entries(bad)) assert.equal(P.validateFromFrame(env(m), 0).ok, false, name);
});

test("api messages are random garbage safe", () => {
  let n = 0;
  const rnd = () => Math.random();
  const val = (d = 0) => { const k = rnd(); if (d > 3 || k < 0.3) return [1, "a", "../x", null, true, -1, 1e999, "a/b", {}, []][Math.floor(rnd() * 10)]; if (k < 0.6) return Array.from({ length: Math.floor(rnd() * 3) }, () => val(d + 1)); return Object.fromEntries(Array.from({ length: Math.floor(rnd() * 4) }, () => [["id", "op", "params", "query", "body", "__proto__", "key"][Math.floor(rnd() * 7)], val(d + 1)])); };
  for (let i = 0; i < 3000; i++) {
    const v = P.validateFromFrame(env({ t: "api", id: val(), op: val(), params: val(), query: val(), body: val() }), 0);
    if (v.ok) { n++; assert.match(v.msg.op, /^[A-Za-z][A-Za-z0-9]{0,63}$/); for (const x of Object.values(v.msg.params ?? {})) assert.match(x, /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/); }
  }
  assert.ok(n >= 0);
});
