// G3.1 (X32.2b, X32.2c): the shell side of the page frame's call proxy. Everything a frame sends is untrusted. `buildCall` turns one `api` message into a
// request only for an operation in the permission map the token mint returned, with the extension id set by the shell and every other path parameter
// one plain segment; the bridge validator refuses a malformed `api` message before it gets that far.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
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

// R172-02: a framed page's `when` is kept so the shell can hide the entry (and loads the evaluator); one that is not a short string fails closed
test("frameNav keeps the when of an entry and marks a bad one invalid", () => {
  const r = "/pages/acme.page";
  const got = FR.frameNav("acme.page", [{ id: "a", title: "A", route: r, when: "user.roles contains \"admin\"" }, { id: "b", title: "B", route: r + "/b" }, { id: "c", title: "C", route: r + "/c", when: 5 }, { id: "d", title: "D", route: r + "/d", when: "x".repeat(513) }]);
  assert.equal(got[0].when, "user.roles contains \"admin\"");
  assert.equal("when" in got[1], false);
  assert.equal(got[2].when, "(invalid)");
  assert.equal(got[3].when, "(invalid)");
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

// R168-01, R168-05: ctx.storage goes through the same gate as api (budget in UTF-8 bytes, one in-flight cap), and a call refused for too many in flight takes no slot.
const sput = (value, op = "put") => ({ t: "storage", id: 1, op, key: "k", value });
const never = () => new Promise(() => {});

test("storage writes are counted against the minute budget: 100 puts of 100 KB stop after about ten", async () => {
  const now = 1_000_000, g = new PF.CallGate(new PF.CallBudget(() => now));
  const big = "x".repeat(100_000);
  let ok = 0, refused = [];
  for (let i = 0; i < 100; i++) { const o = await g.run(true, PF.storageBytes(sput(big)), async () => null); if (o.ok) ok++; else refused.push(o.error); }
  assert.ok(ok >= 9 && ok <= 10, "ok " + ok);
  assert.match(refused[0], /saved a lot in the last minute/);
  assert.equal(PF.storageBytes(sput(big, "delete")), 0, "a delete writes no bytes");
  assert.equal(PF.storageBytes({ t: "storage", id: 1, op: "get", key: "k" }), 0);
});

test("the budget counts UTF-8 bytes, not characters: 100,000 CJK characters are about 300 KB", async () => {
  const cjk = "\u6f22".repeat(100_000), emoji = "\u{1f600}".repeat(50_000);
  assert.ok(PF.storageBytes(sput(cjk)) >= 300_000);
  assert.ok(PF.storageBytes(sput(emoji)) >= 200_000);
  assert.equal(PF.wireBytes("\u6f22"), 3);
  const now = 1_000_000, g = new PF.CallGate(new PF.CallBudget(() => now));
  let ok = 0;
  for (let i = 0; i < 10; i++) if ((await g.run(true, PF.storageBytes(sput(cjk)), async () => null)).ok) ok++;
  assert.equal(ok, 3, "3 values of 300 KB fit in 1 MB; counting characters would have let 10 through");
});

test("many concurrent calls: the cap of calls in flight holds, and a call refused for it takes no budget slot", async () => {
  const now = 1_000_000, g = new PF.CallGate(new PF.CallBudget(() => now, { calls: 10, writes: 10, bytes: 1 << 20 }), 3);
  const held = [];
  const runs = Array.from({ length: 20 }, () => g.run(false, 0, () => new Promise((r) => held.push(r))));
  await Promise.resolve();
  assert.equal(held.length, 3, "only 3 reached the network");
  assert.equal(g.inFlight, 3);
  held.splice(0).forEach((r) => r("done"));
  const results = await Promise.all(runs);
  assert.equal(results.filter((r) => r.ok).length, 3);
  assert.equal(results.filter((r) => !r.ok && /in flight/.test(r.error)).length, 17);
  assert.equal(g.inFlight, 0, "released");
  // the 17 refused calls used no slot: 7 of the 10 calls a minute are still there (3 were used)
  let more = 0;
  for (let i = 0; i < 20; i++) if ((await g.run(false, 0, async () => 1)).ok) more++;
  assert.equal(more, 7);
});

test("api and storage share one in-flight cap and one budget", async () => {
  const now = 1_000_000, g = new PF.CallGate(new PF.CallBudget(() => now), 2);
  const held = [];
  void g.run(true, 10, () => new Promise((r) => held.push(r)));   // an api write
  void g.run(true, 10, () => new Promise((r) => held.push(r)));   // a storage put
  const third = await g.run(true, 10, async () => 1);
  assert.deepEqual(third, { ok: false, error: "too many calls in flight" });
  held.forEach((r) => r());
});

test("a failed call releases its slot, and the frame's storage case goes through the gate (source guard)", async () => {
  const g = new PF.CallGate(new PF.CallBudget(() => 1_000_000), 1);
  await assert.rejects(g.run(false, 0, async () => { throw new Error("boom"); }), /boom/);
  assert.equal(g.inFlight, 0);
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8");
  const storageCase = src.slice(src.indexOf('case "storage":'), src.indexOf('case "api":'));
  assert.match(storageCase, /gate\.run\(/, "ctx.storage must take the budget and the in-flight cap");
  assert.match(storageCase, /storageBytes\(m\)/);
  assert.doesNotMatch(src.slice(src.indexOf("const apiCall")), /\.length \?\? 0\)/, "api bytes are UTF-8 bytes, not .length");
});

// X25.p29-1: stopped and failed framed pages are told in plain words; the raw reason stays out of the sentence
test("a stopped or failed framed page says what happened and what to do, with no protocol word, route or limit in the sentence", () => {
  const reasons = ["malformed message: bad api params", "no heartbeat", "not ready in time", "did not draw in time", "too many violations (x)", "calls to operations it was not granted", "unsolicited export", "the frame navigated", "links too fast", "This extension may not register the route /pages/acme.page", "did not register", "acme.page was stopped twice on this page and is off until you reload.", "", "something unexpected"];
  for (const r of reasons) {
    const t = PF.plainFrameText("Acme page", r);
    assert.match(t, /^Acme page /, r);
    assert.doesNotMatch(t, /malformed|heartbeat|violation|unsolicited|register|route|\/pages\/|api params|operations|granted|channel|frame/i, r + " -> " + t);
    assert.match(t, /Reload|administrator|reload/, "it says what to do: " + t);
  }
  assert.match(PF.plainFrameText("Acme page", "malformed message: bad api params"), /did something Nebula does not allow/);
  assert.match(PF.plainFrameText("Acme page", "no heartbeat"), /stopped answering/);
  assert.match(PF.plainFrameText("Acme page", "calls to operations it was not granted"), /not been given permission/);
  assert.match(PF.plainFrameText("Acme page", "This extension may not register the route /pages/x"), /never announced/);
});

// G3.1 slice 2: commands of a framed page.
test("frameCommands keeps id and title only: usual ids, short titles, at most 8, no repeats", () => {
  const got = FR.frameCommands([{ id: "sync", title: "  Sync now  ", run: "evil()", keybinding: "ctrl+k" }, { id: "sync", title: "again" }, { id: "Bad Id", title: "x" }, { id: "ok", title: "" }, { id: "t", title: "y".repeat(80) }, null, "x", { id: 5, title: "n" }]);
  assert.deepEqual(got.map((c) => c.id), ["sync", "t"]);
  assert.equal(got[0].title, "Sync now");
  assert.equal(got[1].title.length, 40);
  assert.ok(!("run" in got[0]) && !("keybinding" in got[0]), "nothing but id, title and when is read");
  assert.equal(FR.frameCommands(Array.from({ length: 20 }, (_, i) => ({ id: "c" + i, title: "C" + i }))).length, 8);
  assert.deepEqual(FR.frameCommands(undefined), []);
});

test("command.done is a closed shape: the id the shell chose, a yes or no, a short reason", () => {
  const v = (m) => P.validateFromFrame({ v: 1, t: "command.done", seq: 1, ...m }, 0);
  assert.equal(v({ id: 3, ok: true }).ok, true);
  assert.equal(v({ id: 3, ok: false, error: "nope" }).ok, true);
  for (const bad of [{ id: "3", ok: true }, { id: 3 }, { id: 3, ok: 1 }, { id: -1, ok: true }, { id: 3, ok: true, extra: 1 }, { id: 3, ok: false, error: "x".repeat(201) }, { id: 3, ok: false, error: { a: 1 } }]) assert.equal(v(bad).ok, false, JSON.stringify(bad));
});

test("a framed command runs only through the shell's runner: with no page open it refuses and says so", async () => {
  const r = await PF.runFramedCommand("acme.page", "sync");
  assert.equal(r.ok, false);
  assert.match(r.error, /Open its page first/);
  assert.equal(PF.framedLive("acme.page"), false);
});

test("CommandSlot: one command at a time, only the id the shell chose is answered, a late reply is ignored once, an unsolicited one is refused", () => {
  const s = new PF.CommandSlot(), got = [];
  const id = s.begin((r) => got.push(r));
  assert.equal(typeof id, "number");
  assert.equal(s.begin(() => {}), null, "a second command waits for the first");
  assert.equal(s.answer(id + 1, { ok: true }), "unsolicited", "an id the shell did not choose");
  assert.equal(got.length, 0);
  assert.equal(s.answer(id, { ok: true }), "ok");
  assert.deepEqual(got, [{ ok: true }]);
  assert.equal(s.answer(id, { ok: true }), "unsolicited", "the same reply twice is unsolicited");
  assert.equal(new PF.CommandSlot().answer(1, { ok: true }), "unsolicited", "nothing was asked");
  const id2 = s.begin((r) => got.push(r));
  assert.equal(s.expire(id2 + 5, { ok: false, error: "x" }), false, "a timeout of an old command does not cancel a new one");
  assert.equal(s.expire(id2, { ok: false, error: "slow" }), true);
  assert.equal(s.answer(id2, { ok: true }), "late", "R173-03: the honest answer after the deadline is ignored, not a violation");
  assert.equal(s.answer(id2, { ok: true }), "unsolicited", "but only once");
  const id3 = s.begin(() => {});
  assert.equal(s.abandon(id3, { ok: false, error: "closed" }), true);
  assert.equal(s.answer(id3, { ok: true }), "unsolicited", "a closed frame's command is not a late one");
  const first = s.begin(() => {}); s.expire(first, { ok: false, error: "slow" });
  for (let i = 0; i < 70; i++) { const k = s.begin(() => {}); s.expire(k, { ok: false, error: "slow" }); }
  assert.equal(s.answer(first, { ok: true }), "late", "R174-04: an honest answer to an id older than the remembered window is ignored, not a violation");
  assert.equal(s.answer(100000, { ok: true }), "unsolicited", "an id the shell never issued still is");
  assert.equal(s.answer(0, { ok: true }), "unsolicited");
});

test("R173-01: framed command keys and automation ids cannot collide with each other or with a first-party id", async () => {
  const a = FR.framedAutomationId("acme.reports", "export.csv"), b = FR.framedAutomationId("acme.reports.export", "csv");
  assert.notEqual(a, b, "the pair the reviewer named");
  assert.notEqual(FR.framedCommandKey("acme.reports", "export.csv"), FR.framedCommandKey("acme.reports.export", "csv"));
  assert.equal(a, "ext.acme.reports/export.csv");
  // two honest extensions declaring the same command id stay apart; a first-party id has no "/" so it can never be taken over
  assert.notEqual(FR.framedCommandKey("acme.one", "open"), FR.framedCommandKey("acme.two", "open"));
  assert.ok(!FR.framedCommandKey("acme.page", "nebula.alerting.open").startsWith("nebula."));
  assert.ok(FR.framedCommandKey("acme.page", "x").includes("/"));
  // the command registry accepts exactly this shape of id
  await build({ entryPoints: [join(root, "shell/automation/commands.ts")], outfile: join(out, "cm.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  const CM = await import(pathToFileURL(join(out, "cm.mjs")).href);
  const reg = CM.createCommands ? CM.createCommands({}) : null;
  assert.ok(reg, "createCommands is exported");
  for (const id of [a, b]) reg.register({ id, description: "x", input: { type: "object" }, run: async () => null });
  assert.throws(() => reg.register({ id: "ext.acme.page/Bad Id", description: "x", input: { type: "object" }, run: async () => null }), /area\.verb/);
  assert.throws(() => reg.register({ id: "ext.acme.page/a/b", description: "x", input: { type: "object" }, run: async () => null }), /area\.verb/);
});


test("R174-03: the error text of a framed command keeps letters and single spaces only", () => {
  const probe = "no\u200bpe \u061c\u2060\ufeff x\u2028y\u2029z\u00adw \u{E0041}\u{E0042}q \u0007\u202e <b>ok</b>\t\n  end";
  const t = PF.plainCommandError("Acme", probe);
  assert.equal(t, "Acme says: no pe x y z w q <b>ok</b> end");
  assert.ok(!/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/u.test(t));
  assert.equal(PF.plainCommandError("Acme", "\u200b\u2060"), "Acme could not do that.");
  assert.ok(PF.plainCommandError("A", "x".repeat(900)).length <= 240);
});


test("R175-04: the error text of a framed command passes an allowlist: invisible fillers, stacked marks, private use and unassigned characters are gone", () => {
  const bad = ["\u3164", "\u115F", "\u1160", "\uFFA0", "\u2800", "\u034F", "\u17B4", "\u180B", "\uFE0F", "\uE000", "\u0378", "\u20DD", "\uFFFC"]; // U+FFFC (R177-07) draws a box
  for (const ch of bad) assert.equal(PF.plainCommandError("A", "x" + ch + "y"), "A says: x y", "U+" + ch.codePointAt(0).toString(16));
  assert.equal(PF.plainCommandError("A", "e" + "\u0336".repeat(40) + "z"), "A says: e\u0336\u0336z", "stacked marks are capped at 2");
  assert.equal(PF.plainCommandError("A", "\u0301lead"), "A says: lead", "a mark with no base is dropped");
  assert.equal(PF.plainCommandError("A", "\u3164\u2800\u115F"), "A could not do that.");
  // honest text in other scripts and with ordinary punctuation survives
  assert.equal(PF.plainCommandError("A", "Fehler: Datei nicht gefunden (404) \u00e9\u00fc \u4e2d\u6587 \u0645\u0631\u062d\u0628\u0627 <ok> 50% done!"), "A says: Fehler: Datei nicht gefunden (404) \u00e9\u00fc \u4e2d\u6587 \u0645\u0631\u062d\u0628\u0627 <ok> 50% done!");
  assert.equal(PF.plainCommandError("A", "caf\u00e9 e\u0301"), "A says: caf\u00e9 e\u0301");
});

test("R175-05: a page that keeps answering old command ids is not honest: only the first few are ignored", () => {
  const s = new PF.CommandSlot();
  for (let i = 0; i < 70; i++) { const k = s.begin(() => {}); s.expire(k, { ok: false, error: "slow" }); }
  const r = [1, 2, 3, 4, 5].map((id) => s.answer(id, { ok: true }));
  assert.deepEqual(r, ["late", "late", "late", "unsolicited", "unsolicited"]);
});

test("R175-03: the consent key changes with the extension version and its permissions, not with their order", () => {
  const k = (v, p) => FR.framedConsentKey("t", "u", "acme.page", "go", v, p);
  assert.equal(k("1.0.0", ["kv", "alerts:read"]), k("1.0.0", ["alerts:read", "kv"]));
  assert.notEqual(k("1.0.0", ["kv"]), k("1.0.1", ["kv"]), "an update asks again");
  assert.notEqual(k("1.0.0", ["kv"]), k("1.0.0", ["kv", "alerts:read"]), "a new permission asks again");
  assert.notEqual(k("1.0.0", []), k("1.0.0", ["kv"]));
  assert.notEqual(FR.framedConsentKey("t", "u", "acme.page", "go", "1", []), FR.framedConsentKey("t", "v", "acme.page", "go", "1", []), "per person");
});


test("R175-03 (source guard): only an automation run skips the first-run question", async () => {
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(join(root, "shell/app.ts"), "utf8");
  assert.match(src, /cx\?\.source === "automation" && rc \? rc\(\) : c\.run\(\)/, "the ui source runs c.run (with the first-run dialog)");
  assert.doesNotMatch(src, /\?\? c\.run\)\(\)/, "no unconditional runConfirmed");
});

test("G3.1 slice 3: framePanels keeps the sidebar slot, usual ids outside the reserved namespaces, short titles, at most 4, no repeats", () => {
  const p = (id, title = "T", slot = "sidebar", extra = {}) => ({ id, title, slot, ...extra });
  assert.deepEqual(PF.framePanels([p("side", "  Side notes  ")]), [{ id: "side", title: "Side notes" }]);
  assert.deepEqual(PF.framePanels([p("a", "T", "dashboard-panel"), p("b", "T", "bottom"), { id: "c", title: "T" }, p("Bad Id"), p("a/b"), p("nebula.agent"), p("core"), p("CORE.x"), p("d", ""), p("e", 7), null, "x", p("ok", "x".repeat(99), "sidebar", { mount: "evil" })]).map((x) => x.id), ["ok"]);
  assert.equal(PF.framePanels([p("ok", "x".repeat(99))])[0].title.length, 40);
  assert.equal(PF.framePanels(["a", "b", "c", "d", "e", "f"].map((x) => p(x))).length, PF.MAX_FRAME_PANELS);
  assert.deepEqual(PF.framePanels([p("a", "One"), p("a", "Two")]), [{ id: "a", title: "One" }]);
  assert.deepEqual(PF.framePanels(undefined), []);
  assert.deepEqual(PF.framePanels({ length: 1, 0: p("a") }), [], "not a list");
});

test("G3.1 slice 3: a framed panel's registry key and frame key cannot be another extension's panel, a first-party panel or a route", () => {
  assert.equal(PF.framedPanelKey("acme.reports", "side"), "acme.reports/side");
  assert.notEqual(PF.framedPanelKey("acme.reports", "x.side"), PF.framedPanelKey("acme.reports.x", "side"));
  assert.equal(PF.panelTypeId("side"), "panel:side");
  assert.ok(!PF.panelTypeId("x").startsWith("/"), "never a route: the frame keys routes by their path");
  assert.match(PF.plainFrameText("Acme", "did not register", "panel"), /could not show this panel: it tried to open a panel it never announced/);
  assert.match(PF.plainFrameText("Acme", ""), /could not show this page/);
});

test("G3.1 slice 3 (source guard): a panel frame gets no route and never becomes the command runner; the runtime keys panels apart from routes", async () => {
  const { readFileSync } = await import("node:fs");
  const src = readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8");
  assert.match(src, /isPage \? \{ path: props\.route\.path, params: props\.route\.params, query: props\.route\.query\.toString\(\) \} : \{ path: "", params: \{\}, query: "" \}/);
  assert.match(src, /if \(isPage && ext\.commands\?\.length\) liveRunners\.set/);
  const rt = readFileSync(join(root, "core/server/sbx/frame-runtime.js"), "utf8");
  assert.match(rt, /panelDeclared\.indexOf\(def\.id\) < 0/, "only a declared panel");
  assert.match(rt, /types\["panel:" \+ def\.id\]/);
  assert.match(rt, /route: \{ path: "", params: \{\}, query: new URLSearchParams\(""\) \}/, "the panel's mount sees no address");
});

// ---- G3.1 slice 4: commands from a panel (docs/ISOLATION.md "Commands from a panel"). Hostile first: the panel's frame may ask to run only a command its own
// extension declared, by id, with small plain arguments, a few times a minute, after a person said yes in the shell's dialog.
const cenv = (m, seq = 1) => ({ v: 1, seq, ...m });
const run = (over) => cenv({ t: "command.run", id: 1, cmd: "export.csv", ...over });

test("command.run: the message shape is closed (id, cmd, args) and only a command-shaped id passes", () => {
  assert.equal(P.validateFromFrame(run(), 0).ok, true);
  assert.equal(P.validateFromFrame(run({ args: { n: 1, s: "x", b: true, z: null } }), 0).ok, true);
  for (const bad of [
    run({ cmd: "" }), run({ cmd: "Export" }), run({ cmd: "a/b" }), run({ cmd: "../x" }), run({ cmd: "x".repeat(65) }), run({ cmd: 5 }), run({ cmd: "__proto__" }),
    run({ id: -1 }), run({ id: 1.5 }), run({ id: "1" }), run({ extra: 1 }), run({ ext: "other.ext" }), run({ extId: "other.ext" }),
  ]) assert.equal(P.validateFromFrame(bad, 0).ok, false, JSON.stringify(bad).slice(0, 80));
});

test("command.run: arguments are small plain primitives", () => {
  const big = (over) => P.validateFromFrame(run({ args: over }), 0).ok;
  assert.equal(big({ s: "x".repeat(2000) }), false, "oversized string");
  assert.equal(big(Object.fromEntries(Array.from({ length: 9 }, (_, i) => ["k" + i, 1]))), false, "too many keys");
  assert.equal(big({ nested: { a: 1 } }), false, "no nesting");
  assert.equal(big({ list: [1] }), false, "no arrays");
  assert.equal(big({ "bad key": 1 }), false);
  assert.equal(big({ n: NaN }), false);
  assert.equal(P.validateFromFrame(run({ args: [1] }), 0).ok, false, "args is an object");
  assert.equal(P.validateFromFrame(run({ args: "x" }), 0).ok, false);
  assert.equal(P.validateFromFrame(run({ args: JSON.parse('{"__proto__":{"a":1}}') }), 0).ok, false);
  assert.equal(P.validateFromFrame(run({ args: Object.create({ inherited: 1 }) }), 0).ok, false, "not a plain object");
  const getter = { get s() { throw new Error("getter ran"); } };
  assert.doesNotThrow(() => P.validateFromFrame(run({ args: getter }), 0));
  assert.equal(new Proxy({}, { ownKeys() { throw new Error("trap"); } }) && true, true);
  assert.equal(P.validateFromFrame(run({ args: new Proxy({}, { ownKeys() { throw new Error("trap"); } }) }), 0).ok, false, "a Proxy is refused, not run");
});

test("command.done: a result is a string of at most 1000 characters", () => {
  const done = (over) => P.validateFromFrame(cenv({ t: "command.done", id: 1, ok: true, ...over }), 0);
  assert.equal(done({ result: "42 rows" }).ok, true);
  assert.equal(done({}).ok, true);
  for (const r of ["x".repeat(1001), 5, { a: 1 }, ["x"], null, true]) assert.equal(done({ result: r }).ok, false, String(typeof r));
});

test("panelRunCheck: only an id this extension declared; prototype names and other extensions' ids are unknown", () => {
  const declared = ["export.csv", "refresh"];
  assert.deepEqual(PF.panelRunCheck(declared, "export.csv"), { ok: true });
  for (const cmd of ["constructor", "toString", "__proto__", "hasOwnProperty", "valueOf", "length", "0", "acme.other/export.csv", "export.csv ", "EXPORT.CSV", "wipe", ""]) {
    const r = PF.panelRunCheck(declared, cmd);
    assert.equal(r.ok, false, cmd); assert.match(r.error, /does not declare/); assert.equal(r.strike, true);
  }
  assert.equal(PF.panelRunCheck([], "refresh").ok, false, "an extension with no commands");
  assert.equal(PF.panelRunCheck(undefined, "refresh").ok, false);
});

test("PanelRunBudget: a flood is refused after a few calls a minute, and the minute passes", () => {
  let t = 1000;
  const b = new PF.PanelRunBudget(() => t);
  for (let i = 0; i < PF.PANEL_RUNS_PER_MIN; i++) assert.equal(b.take(), null, "call " + i);
  for (let i = 0; i < 50; i++) assert.match(b.take(), /too fast/);
  t += 61_000;
  assert.equal(b.take(), null);
});

test("cleanResult: a result is data, clipped and stripped to text", () => {
  assert.equal(PF.cleanResult("42 rows exported"), "42 rows exported");
  assert.equal(PF.cleanResult("x".repeat(100000)).length, 500);
  assert.equal(PF.cleanResult("a\u202Eb\u0000c\n\td"), "a b c d");
  assert.equal(PF.cleanResult(undefined), "");
  assert.equal(PF.cleanResult({ toString() { throw new Error("ran"); } }), "");
  assert.equal(PF.cleanResult(new Proxy({}, { get() { throw new Error("trap"); } })), "");
});

test("source guards: the panel door is the panel's only, goes through the approval dialog, the gate, the slot and the budget; the runtime keeps it narrow", () => {
  const src = readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8");
  assert.match(src, /case "command\.run":[\s\S]{0,200}isPage/, "a page never asks to run");
  assert.match(src, /panelRunCheck\(ext\.commands/);
  assert.match(src, /const confirm = d\.confirm/, "the person's yes comes from the shell's dialog");
  assert.match(src, /if \(!d\.confirm \|\|/, "no dialog, no run (fails closed)");
  assert.match(src, /panelRunBudget/);
  const rt = readFileSync(join(root, "core/server/sbx/frame-runtime.js"), "utf8");
  assert.match(rt, /runCommand: panelRunCommand/, "the panel gets runCommand");
  assert.match(rt, /case "command\.reply"/);
  assert.match(rt, /function coerceResult/);
  const app = readFileSync(join(root, "shell/app.ts"), "utf8");
  assert.match(app, /confirm: confirmReq, notify, registry,/);
});

// ---- G3.1 slice 5: ctx.ui.notify and ctx.ui.navigate from a frame (page and panel) ----
const BIDI = "\u202e\u2066\u200f\u0000\u001b\u009f\u2028";
test("ui.notify / ui.navigate: the message shapes are closed and small (shape only; levels and routes are the host's to judge)", () => {
  const ok = (m) => P.validateFromFrame(cenv(m), 0);
  assert.equal(ok({ t: "ui.notify", level: "info", text: "hi" }).ok, true);
  assert.equal(ok({ t: "ui.notify", level: "bogus", text: "hi" }).ok, true, "an unknown level is a host refusal (counted), not a validator kill");
  for (const bad of [
    { t: "ui.notify", level: "info" }, { t: "ui.notify", text: "x" }, { t: "ui.notify", level: 1, text: "x" }, { t: "ui.notify", level: "info", text: { a: 1 } },
    { t: "ui.notify", level: "info", text: "x", html: "<b>" }, { t: "ui.notify", level: "info", text: "x".repeat(2001) }, { t: "ui.notify", level: "x".repeat(21), text: "x" },
    { t: "ui.navigate", route: "/pages/a" }, { t: "ui.navigate", id: 1 }, { t: "ui.navigate", id: -1, route: "/pages/a" }, { t: "ui.navigate", id: 1, route: "/pages/a", replace: true },
    { t: "ui.navigate", id: 1, route: "/".repeat(201) }, { t: "ui.navigate", id: 1, route: 5 }, { t: "ui.navigate", id: 1, route: ["/pages/a"] },
  ]) assert.equal(ok(bad).ok, false, JSON.stringify(bad).slice(0, 80));
  assert.equal(ok({ t: "ui.navigate", id: 1, route: "/pages/acme.page" }).ok, true);
});

test("noticeCheck: only the four levels; text is plain, stripped of control and bidi characters, links removed, clipped to 200", () => {
  for (const l of ["info", "success", "warning", "error"]) assert.equal(PF.noticeCheck(l, "Saved").ok, true);
  for (const l of ["INFO", "Info ", "debug", "fatal", "__proto__", "constructor", "toString", "", 5, null, undefined, {}, ["info"], "info\u0000"]) assert.equal(PF.noticeCheck(l, "x").ok, false, String(l));
  const r = PF.noticeCheck("info", "Done" + BIDI + " now");
  assert.equal(r.ok, true); assert.doesNotMatch(r.text, /[\u0000-\u001f\u007f-\u009f\u200b-\u200f\u2028-\u202e\u2060-\u2069]/); assert.match(r.text, /^Done/);
  assert.equal(PF.noticeCheck("info", "a".repeat(5000)).text.length, 200);
  assert.equal(PF.noticeCheck("info", "   ").ok, false); assert.equal(PF.noticeCheck("info", BIDI).ok, false);
  for (const t of [undefined, null, 5, {}, [], () => 1, Symbol("x")]) assert.equal(PF.noticeCheck("info", t).ok, false);
  const link = PF.noticeCheck("info", "Go to https://evil.example/x?y=1 or www.evil.example or javascript:alert(1) now");
  assert.equal(link.ok, true); assert.doesNotMatch(link.text, /evil|https?:|javascript:/i);
  const html = PF.noticeCheck("info", "<a href=x>click</a>");
  assert.equal(html.ok, true, "markup is just text here (the toast uses textContent)"); assert.equal(typeof html.text, "string");
});

test("noticeCheck: a getter or Proxy text is never read (structured clone removes them; the function still never calls one)", () => {
  let ran = false;
  const px = new Proxy({}, { get() { ran = true; throw new Error("trap"); }, has() { ran = true; throw new Error("trap"); }, ownKeys() { ran = true; throw new Error("trap"); } });
  assert.equal(PF.noticeCheck("info", px).ok, false);
  assert.equal(PF.noticeCheck(px, "x").ok, false);
  assert.equal(PF.noticeCheck("info", { toString() { ran = true; return "x"; } }).ok, false);
  assert.equal(ran, false);
});

test("noticeTitle: the extension's name with the (third-party) marker, control characters gone, at most 40 characters of name", () => {
  const t = PF.noticeTitle("Acme" + BIDI + "Reports " + "x".repeat(80));
  assert.match(t, / \(third-party\)$/); assert.doesNotMatch(t, /[\u202e\u2066\u200f\u0000]/); assert.ok(t.length <= 40 + " (third-party)".length + 1);
  assert.match(PF.noticeTitle(""), /\(third-party\)$/);
});

test("UiBudget: five notices a minute, then dropped; the minute passes; ten navigations a minute", () => {
  let t = 1000; const now = () => t;
  const b = new PF.UiBudget(5, now);
  for (let i = 0; i < 5; i++) assert.equal(b.take(), true);
  assert.equal(b.take(), false); assert.equal(b.take(), false);
  t += 59_000; assert.equal(b.take(), false);
  t += 2_000; assert.equal(b.take(), true);
  assert.equal(P.LIMITS.notifiesPerMin, 5); assert.equal(P.LIMITS.navsPerMin, 10);
});

const OWN = new Map([["/pages/acme.page", { extensionId: "acme.page" }], ["/pages/acme.page/two", { extensionId: "acme.page" }], ["/settings", { extensionId: "core" }], ["/pages/other.ext", { extensionId: "other.ext" }]]);
const DECL = ["/pages/acme.page", "/pages/acme.page/two"];
test("navCheck: only a route this extension declared, that the host's registry gives to this extension; nothing else", () => {
  assert.equal(PF.navCheck("acme.page", DECL, OWN, "/pages/acme.page").ok, true);
  assert.equal(PF.navCheck("acme.page", DECL, OWN, "/pages/acme.page/two").ok, true);
  for (const r of ["/pages/other.ext", "/settings", "/", "/admin/extensions", "https://evil.example/", "//evil.example/x", "/pages/acme.page/../../settings", "/pages/acme.page/..", "/pages/acme.page//two", "/pages/acme.page/", "/pages/acme.page?x=1", "/pages/acme.page#x",
    "javascript:alert(1)", "\\\\evil", "/pages/acme.page\\two", "constructor", "__proto__", "toString", "hasOwnProperty", "/pages/acme.page/%2e%2e/x", "/PAGES/acme.page", "/pages/acme.page/three", "", "/pages/acme.page\u0000", 5, null, undefined, {}, ["/pages/acme.page"]]) {
    const c = PF.navCheck("acme.page", DECL, OWN, r);
    assert.equal(c.ok, false, String(r)); assert.equal(c.strike, true);
  }
  // declared but not held by this extension in the registry (another extension took it): refused
  assert.equal(PF.navCheck("acme.page", ["/pages/other.ext"], OWN, "/pages/other.ext").ok, false);
  assert.equal(PF.navCheck("acme.page", DECL, undefined, "/pages/acme.page").ok, false, "no registry, no navigation");
  assert.equal(PF.navCheck("acme.page", undefined, OWN, "/pages/acme.page").ok, false);
});

test("navGate: never while a dialog is open, never on a hidden page, never without a user gesture, never when the frame's own iframe has no focus (R202-01)", () => {
  assert.equal(PF.navGate({ dialogOpen: false, visible: true, activated: true, focused: true }), null);
  assert.match(PF.navGate({ dialogOpen: true, visible: true, activated: true, focused: true }), /dialog/i);
  assert.match(PF.navGate({ dialogOpen: false, visible: false, activated: true, focused: true }), /./);
  assert.match(PF.navGate({ dialogOpen: false, visible: true, activated: false, focused: true }), /click/i);
  assert.match(PF.navGate({ dialogOpen: false, visible: true, activated: true, focused: false }), /click on this page first/i, "a click elsewhere in the shell activates the whole tab, but the frame is not focused");
  assert.match(PF.navGate({ dialogOpen: false, visible: true, activated: true }), /click on this page first/i, "a missing focus answer fails closed");
});

test("frameFocused: true only when the iframe is the active element of the root it sits in (document or the page's closed shadow root)", () => {
  const iframe = {}, other = {};
  const inRoot = (active) => ({ getRootNode: () => ({ activeElement: active }) });
  const f = (active) => PF.frameFocused(Object.assign(iframe, inRoot(active)));
  assert.equal(f(iframe), true);
  assert.equal(f(other), false);
  assert.equal(f(null), false);
  assert.equal(PF.frameFocused({ getRootNode() { throw new Error("x"); } }), false);
  assert.equal(PF.frameFocused({ getRootNode: () => undefined }), false);
  assert.equal(PF.frameFocused({ getRootNode: () => ({}) }), false);
});

test("NoticeDrops: over-budget notices are dropped without a strike; only a truly abusive count stops the frame (R202-03)", () => {
  const drops = new PF.NoticeDrops();
  let t = 1000; const budget = new PF.UiBudget(5, () => t);
  let shown = 0, killed = false;
  for (let i = 0; i < 20; i++) { if (budget.take()) shown++; else if (drops.drop()) killed = true; }
  assert.equal(shown, 5); assert.equal(killed, false, "an honest burst of twenty does not stop the frame");
  for (let i = 0; i < PF.NOTICE_DROP_CAP; i++) if (drops.drop()) killed = true;
  assert.equal(killed, true, "a frame that keeps flooding for its whole life is stopped");
});

test("source guard: an over-budget notice does not count as a refusal (R202-03)", () => {
  const src = readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8");
  assert.doesNotMatch(src, /uiRefuse\("notify: too many"\)/);
  assert.match(src, /noticeDrops\.drop\(\)/);
});

test("source guards: notify and navigate go through the checks, the budgets and the own-registry route; the runtime coerces without reading objects; no ctx.ui.openDialog or links", async () => {
  const src = readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8");
  assert.match(src, /case "ui\.notify"/); assert.match(src, /case "ui\.navigate"/);
  assert.match(src, /noticeCheck\(m\.level, m\.text\)/); assert.match(src, /navCheck\(ext\.id, routes, d\.registry\?\.routes, m\.route\)/);
  assert.match(src, /uiDenied/); assert.match(src, /noticeTitle\(ext\.name\)/);
  assert.match(src, /navGate\(/); assert.match(src, /d\.dialogOpen/); assert.match(src, /focused: d\.focused \? d\.focused\(\) : frameFocused\(iframe\)/);
  const rt = readFileSync(join(root, "core/server/sbx/frame-runtime.js"), "utf8");
  assert.match(rt, /notify: function \(level, text\)/); assert.match(rt, /navigate: function \(route\)/); assert.match(rt, /"ui\.notify"/); assert.match(rt, /"ui\.navigate"/);
  assert.match(rt, /case "ui\.navigate\.reply"/);
  assert.doesNotMatch(rt, /openDialog/);
  const app = readFileSync(join(root, "shell/app.ts"), "utf8");
  assert.match(app, /navigate, dialogOpen/);
});

// ---- R201-01: the approval dialog must show exactly what runs ----
test("R201-01: command.run refuses secret-looking key names and arguments the dialog would cut", () => {
  const v = (args) => P.validateFromFrame(cenv({ t: "command.run", id: 1, cmd: "export.csv", args }), 0);
  for (const k of ["token", "apikey", "api_key", "Password", "secret", "credential", "bearer", "dsn", "connection_string", "private_key", "myToken"]) assert.equal(v({ target: "db", [k]: "drop all tables" }).ok, false, k);
  const big = { target: "production-database" }; for (let i = 0; i < 7; i++) big["k" + i] = "x".repeat(125);
  assert.ok(JSON.stringify(big).length <= 1024, "a valid message under the old limit");
  assert.equal(v(big).ok, false, "pretty JSON longer than the dialog draws is refused");
  const fits = { target: "production-database", a: "x".repeat(200), b: true };
  assert.ok(JSON.stringify(fits, null, 2).length <= P.LIMITS.runArgsShown);
  assert.equal(v(fits).ok, true);
  assert.equal(P.LIMITS.runArgsShown, 600);
});
test("R201-01 (source guard): the confirm dialog says when it cuts", () => {
  const src = readFileSync(join(root, "shell/automation/confirm.ts"), "utf8");
  assert.match(src, /more characters/);
});

// ---- R201-06: a run and its timeout agree ----
test("R201-06: an approval that arrives after the panel's wait is over runs nothing", async () => {
  let t = 0; const now = () => t;
  const late = (ms, yes) => new Promise((r) => { setTimeout(() => { t += ms; r(yes); }, 1); });
  const ok = await PF.awaitApproval(() => late(10_000, true), now);
  assert.deepEqual(ok, { yes: true, late: false });
  const l = await PF.awaitApproval(() => late(PF.PANEL_APPROVAL_MS + 1, true), now);
  assert.deepEqual(l, { yes: false, late: true }, "a yes after the time is up is not a yes");
  const no = await PF.awaitApproval(() => late(1000, false), now);
  assert.deepEqual(no, { yes: false, late: false });
  const thr = await PF.awaitApproval(() => Promise.reject(new Error("x")), now);
  assert.deepEqual(thr, { yes: false, late: false });
  const rt = readFileSync(join(root, "core/server/sbx/frame-runtime.js"), "utf8");
  const ms = Number(/runPending = \{[\s\S]{0,400}?/.test(rt) && /\}, (\d+)\);\s*\n\s*runPending = \{/.exec(rt)?.[1]);
  assert.ok(ms >= PF.PANEL_APPROVAL_MS + 10_000 + 1000, "the frame waits longer than approval plus the command deadline: " + ms);
  assert.match(readFileSync(join(root, "shell/ext/pageframe.ts"), "utf8"), /awaitApproval\(/);
});
