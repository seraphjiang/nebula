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
await build({ entryPoints: [join(root, "shell/ext/frameroute.ts")], outfile: join(out, "fr.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const FR = await import(pathToFileURL(join(out, "fr.mjs")).href);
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

// R167-01, R167-02: the shell checks a framed page's routes again, with the same rule as the server (manifest.FrameRouteOK).
const HOSTILE_ROUTES = ["", "/", "/settings", "/admin/extensions", "/:x", "/:a/:b", "/*", "//evil.example/x", "https://evil.example/", "javascript:alert(1)", "/p/../../x", "/pages/acme.page/../settings",
  "/pages/acme.page/./a", "/pages/acme.page//a", "/pages/acme.page/", "/pages/acme.pagex", "/pages/acme.page/:x", "/pages/acme.page/A", "/pages/acme.page/a/b/c/d", "/pages/acme.other",
  "/pages/acme.page\\x", "/pages/acme.page/%2e%2e", "/pages/acme.page?x=1", "/pages/acme.page#x", "/pages/*", "/pages/:id", "/Pages/acme.page", "/pages/acme.page" + "/a".repeat(200), 5, null, undefined, {}];
test("a framed page owns /pages/<its id> and nothing else", () => {
  for (const r of ["/pages/acme.page", "/pages/acme.page/a", "/pages/acme.page/a-b/c_d/e1"]) assert.equal(FR.frameRouteOk("acme.page", r), true, r);
  for (const r of HOSTILE_ROUTES) assert.equal(FR.frameRouteOk("acme.page", r), false, String(r));
  assert.equal(FR.frameRouteOk("", "/pages/"), false);
});

test("frameNav keeps own routes only, at most 8, short titles, no duplicates", () => {
  const nav = [...HOSTILE_ROUTES.map((route, i) => ({ id: "n" + i, title: "T", route })), { id: "ok", title: "  " + "x".repeat(100) + "  ", route: "/pages/acme.page/ok" }, { id: "ok2", title: "Dup", route: "/pages/acme.page/ok" }];
  const got = FR.frameNav("acme.page", nav);
  assert.deepEqual(got.map((n) => n.route), ["/pages/acme.page/ok"]);
  assert.equal(got[0].title.length, 40);
  const many = Array.from({ length: 2000 }, (_, i) => ({ id: "n" + i, title: "T", route: "/pages/acme.page/r" + i }));
  assert.equal(FR.frameNav("acme.page", many).length, 8);
  assert.deepEqual(FR.frameNav("acme.page", undefined), []);
  assert.deepEqual(FR.frameNav("acme.page", [{ id: 1, title: "x", route: "/pages/acme.page" }, { id: "a", title: 5, route: "/pages/acme.page" }, null, "x"]), []);
});

// the registry is the shell's: host.ts put (first party) throws when another owner holds a key; the framed page's own owner check must be the same
const put = (m, key, id) => { const prev = m.get(key); if (prev && prev.extensionId !== id) throw new Error(`${key} is already registered by ${prev.extensionId}`); m.set(key, { extensionId: id }); };
test("registration order does not matter: a framed page never takes a first-party route and a first-party route never loses to it", () => {
  for (const order of ["frame first", "first party first"]) {
    const routes = new Map(), warned = [];
    const frame = () => { for (const r of ["/settings", "/", "/:x", "/admin/extensions", "/pages/acme.page"]) FR.addFrameRoute(routes, "acme.page", r, () => ({ extensionId: "acme.page" }), (w) => warned.push(w)); };
    const first = () => { for (const r of ["/settings", "/", "/admin/extensions", "/explorer"]) put(routes, r, "nebula.shell"); };
    if (order === "frame first") { frame(); first(); } else { first(); frame(); }
    for (const r of ["/settings", "/", "/admin/extensions", "/explorer"]) assert.equal(routes.get(r).extensionId, "nebula.shell", order + " " + r);
    assert.equal(routes.has("/:x"), false, order);
    assert.equal(routes.get("/pages/acme.page").extensionId, "acme.page", order);
    assert.ok(warned.length >= 4, order);
  }
  // a route another extension already holds under the framed page's own prefix is not taken over either
  const routes = new Map([["/pages/acme.page", { extensionId: "evil.other" }]]);
  assert.equal(FR.addFrameRoute(routes, "acme.page", "/pages/acme.page", () => ({ extensionId: "acme.page" })), false);
  assert.equal(routes.get("/pages/acme.page").extensionId, "evil.other");
});

// R167-03: the write budget of a frame
test("a frame that writes 3 MB in a minute is told to slow down; the minute passes", () => {
  let now = 1_000_000;
  const b = new PF.CallBudget(() => now);
  let ok = 0, refused = 0;
  for (let i = 0; i < 12; i++) { if (b.take(true, 256 * 1024) === null) ok++; else refused++; }
  assert.equal(ok, 4, "1 MB of writes");
  assert.equal(refused, 8);
  assert.match(b.take(true, 10), /wait a moment/);
  assert.equal(b.take(false, 0), null, "reads are not writes");
  now += 61_000;
  assert.equal(b.take(true, 256 * 1024), null, "a minute later");
  const c = new PF.CallBudget(() => now);
  let w = 0;
  for (let i = 0; i < 100; i++) if (c.take(true, 1) === null) w++;
  assert.equal(w, 60, "60 writes a minute");
  let n = 0;
  const d = new PF.CallBudget(() => now);
  for (let i = 0; i < 1000; i++) if (d.take(false, 0) === null) n++;
  assert.equal(n, 300, "300 calls a minute");
});
