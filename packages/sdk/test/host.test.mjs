import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const out = join(mkdtempSync(join(tmpdir(), "sdk-host-")), "host.mjs");
await build({ entryPoints: [resolve(here, "../src/host.ts")], outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const H = await import(pathToFileURL(out).href);

const mk = (over = {}) => {
  const calls = [];
  const registry = H.newRegistry(() => calls.push("change"));
  const bus = H.newBus();
  const hc = H.createHostContext({
    extension: { id: "a.b", version: "1.0.0" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: ["admin"] },
    basePath: "/base", headers: () => ({ Authorization: "Bearer x" }), registry, bus, navigate: (p) => calls.push("nav:" + p), notify: () => {},
    fetchImpl: async (url, init) => ({ url, init }), firstParty: true, ...over, // these tests are about the registry; the third-party guards have their own tests (R186-01, R187-01..03)
  });
  return { hc, registry, bus, calls };
};

test("api.fetch only reaches /v1 and the extension's own /x/<id>, never other hosts or traversal", async () => {
  const { hc } = mk();
  const r = await hc.ctx.api.fetch("/v1/boot");
  assert.equal(r.url, "/base/v1/boot");
  assert.equal(new Headers(r.init.headers).get("authorization"), "Bearer x");
  assert.equal((await hc.ctx.api.fetch("/x/a.b/things")).url, "/base/x/a.b/things");
  for (const bad of ["https://evil.example/v1/boot", "//evil.example/v1/x", "/x/other.ext/y", "/v1/../ext/a", "v1/boot", "/v1/%2e%2e/x".replace("%2e%2e", ".."), "/\\evil", "/ext/a.b/1.0.0/web/index.js"]) {
    assert.throws(() => hc.ctx.api.fetch(bad), /ctx\.api\.fetch/, bad);
  }
});

test("dispose removes everything registered and aborts the signal; it is idempotent", () => {
  const { hc, registry } = mk();
  hc.ctx.ui.registerRoute({ path: "/a", mount() {} });
  hc.ctx.ui.registerNav({ id: "a.b.n", title: "N", route: "/a" });
  hc.ctx.ui.registerCommand({ id: "a.b.c", title: "C", run() {} });
  assert.equal(registry.routes.size + registry.nav.size + registry.commands.size, 3);
  hc.dispose(); hc.dispose();
  assert.equal(registry.routes.size + registry.nav.size + registry.commands.size, 0);
  assert.equal(hc.ctx.signal.aborted, true);
});

test("an extension cannot take over another extension's route", () => {
  const { hc, registry } = mk();
  hc.ctx.ui.registerRoute({ path: "/a", mount() {} });
  const other = H.createHostContext({ ...{ extension: { id: "c.d", version: "1" }, grantedPermissions: [], firstParty: true, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {} } });
  assert.throws(() => other.ctx.ui.registerRoute({ path: "/a", mount() {} }), /already registered by a\.b/);
});

// R169-04: the router drops empty segments, so `//pages/x` is the same route as `/pages/x`; the registry keys on the collapsed form.
test("a route with empty segments cannot dodge another extension's route", () => {
  const { hc, registry } = mk();
  hc.ctx.ui.registerRoute({ path: "/pages/a.b", mount() {} });
  const other = H.createHostContext({ ...{ extension: { id: "c.d", version: "1" }, grantedPermissions: [], firstParty: true, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {} } });
  for (const p of ["//pages/a.b", "///pages//a.b"]) assert.throws(() => other.ctx.ui.registerRoute({ path: p, mount() {} }), /already registered by a\.b/, p);
  assert.deepEqual([...registry.routes.keys()], ["/pages/a.b"]);
  other.ctx.ui.registerRoute({ path: "//mine//x", mount() {} });
  assert.ok(registry.routes.has("/mine/x"));
});

// R170-04: a parameter route registered first cannot answer a path a literal route owns.
test("a literal route beats a parameter route that registered first; a trailing slash is the same key", () => {
  const { hc, registry } = mk();
  const other = H.createHostContext({ ...{ extension: { id: "c.d", version: "1" }, grantedPermissions: [], firstParty: true, tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {} } });
  other.ctx.ui.registerRoute({ path: "/:a/x.y", mount() {} });
  hc.ctx.ui.registerRoute({ path: "/pages/x.y/", mount() {} });
  assert.ok(registry.routes.has("/pages/x.y"), "trailing slash collapsed");
  assert.equal(H.bestRoute(registry.routes.values(), "/pages/x.y").def.extensionId, "a.b");
  assert.equal(H.bestRoute(registry.routes.values(), "/other/x.y").def.extensionId, "c.d");
  assert.equal(H.bestRoute(registry.routes.values(), "/nothing"), null);
  assert.throws(() => other.ctx.ui.registerRoute({ path: "/pages/x.y//", mount() {} }), /already registered by a\.b/);
});

test("events: own and core topics are free, foreign topics need the events:<topic> permission", () => {
  const { hc } = mk();
  const seen = [];
  hc.ctx.events.on("a.b.ping", (p) => seen.push(p));
  hc.ctx.events.emit("a.b.ping", 1);
  assert.deepEqual(seen, [1]);
  assert.throws(() => hc.ctx.events.on("c.d.secret", () => {}), /needs the "events:c\.d\.secret" permission/);
  const granted = mk({ grantedPermissions: ["events:c.d.secret"] });
  granted.hc.ctx.events.on("c.d.secret", () => seen.push("ok"));
  granted.bus.emit("c.d.secret");
  assert.deepEqual(seen, [1, "ok"]);
  hc.dispose();
  hc.ctx.events.emit("a.b.ping", 2);
  assert.deepEqual(seen, [1, "ok"], "listeners are removed on dispose");
});

test("matchRoute", () => {
  assert.deepEqual(H.matchRoute("/s/:id", "/s/a%20b"), { id: "a b" });
  assert.equal(H.matchRoute("/s/:id", "/s"), null);
  assert.equal(H.matchRoute("/s", "/t"), null);
  assert.deepEqual(H.matchRoute("/", "/"), {});
});

// ---- ctx.data, ctx.storage, frame helpers ----
const ok = (body, status = 200) => ({ ok: status < 400, status, json: async () => body });
const recorder = (routes) => {
  const calls = [];
  const fetchImpl = async (url, init = {}) => {
    calls.push({ url, method: init.method ?? "GET", body: init.body && JSON.parse(init.body), headers: new Headers(init.headers) });
    for (const [re, fn] of routes) if (re.test((init.method ?? "GET") + " " + url)) return fn(url, init);
    return ok({ code: "not_found", message: "nope" }, 404);
  };
  return { calls, fetchImpl };
};

test("ctx.data lists datasources (all pages, filtered by granted type) and queries with a resolved time range", async () => {
  const r = recorder([
    [/GET \/base\/v1\/datasources\?/, (u) => u.includes("cursor=c2")
      ? ok({ items: [{ id: "p1", name: "P", type: "prometheus" }] })
      : ok({ items: [{ id: "s1", name: "S", type: "static" }], nextCursor: "c2" })],
    [/POST \/base\/v1\/datasources\/s1\/query/, () => ok({ frames: [{ fields: [], values: [] }], warnings: ["w"] })],
    [/GET \/base\/v1\/datasources\/s1$/, () => ok({ id: "s1", name: "S", type: "static" })],
  ]);
  const { hc } = mk({ grantedPermissions: ["datasource:static"], fetchImpl: r.fetchImpl });
  const list = await hc.ctx.data.listDatasources();
  assert.deepEqual(list.map((x) => x.id), ["s1"], "prometheus is not granted");
  const res = await hc.ctx.data.query("s1", { query: { mode: "echo" }, timeRange: { from: "now-15m", to: "now" }, maxRows: 10 });
  assert.deepEqual(res.warnings, ["w"]);
  const q = r.calls.find((c) => c.method === "POST");
  assert.deepEqual(q.body.query, { mode: "echo" });
  assert.equal(q.body.maxRows, 10);
  assert.match(q.body.timeRange.from, /^\d{4}-\d\d-\d\dT.*Z$/, "relative time must be resolved to RFC 3339");
  assert.ok(Date.parse(q.body.timeRange.to) - Date.parse(q.body.timeRange.from) === 15 * 60000);
  assert.equal(q.headers.get("authorization"), "Bearer x");
});

test("ctx.data without the permission rejects and never calls the API", async () => {
  const r = recorder([]);
  const { hc } = mk({ grantedPermissions: [], fetchImpl: r.fetchImpl });
  await assert.rejects(hc.ctx.data.listDatasources(), /needs a "datasource/);
  const { hc: h2 } = mk({ grantedPermissions: ["datasource:prometheus"], fetchImpl: recorder([[/GET \/base\/v1\/datasources\/s1$/, () => ok({ id: "s1", type: "static" })]]).fetchImpl });
  await assert.rejects(h2.ctx.data.query("s1", { query: {} }), /datasource:static/);
  assert.equal(r.calls.length, 0);
});

test("ctx.data surfaces API errors with status and code", async () => {
  const r = recorder([[/GET \/base\/v1\/datasources\/x$/, () => ok({ id: "x", type: "static" })], [/POST/, () => ok({ code: "validation_failed", message: "bad query", hint: "fix it" }, 422)]]);
  const { hc } = mk({ grantedPermissions: ["datasource:*"], fetchImpl: r.fetchImpl });
  await assert.rejects(hc.ctx.data.query("x", { query: 1 }), (e) => e.status === 422 && e.code === "validation_failed" && e.hint === "fix it" && e.message === "bad query");
});

test("ctx.storage get/set/delete/list use this extension's namespace and need kv", async () => {
  const mem = new Map();
  const fetchImpl = async (url, init = {}) => {
    const m = /\/v1\/ext-storage\/([^/]+)\/(user|tenant)(?:\/([^?]+))?(?:\?(.*))?/.exec(url);
    const method = init.method ?? "GET";
    if (!m) return ok({}, 404);
    const [, ext, scope, rawKey, qs] = m;
    const key = rawKey && decodeURIComponent(rawKey);
    if (method === "PUT") { mem.set(`${ext}/${scope}/${key}`, JSON.parse(init.body).value); return ok({ key }); }
    if (method === "DELETE") { mem.delete(`${ext}/${scope}/${key}`); return ok(null, 204); }
    if (key) return mem.has(`${ext}/${scope}/${key}`) ? ok({ key, value: mem.get(`${ext}/${scope}/${key}`), updatedAt: "t" }) : ok({ code: "not_found", message: "no" }, 404);
    const prefix = new URLSearchParams(qs).get("prefix") ?? "";
    return ok({ items: [...mem].filter(([k]) => k.startsWith(`${ext}/${scope}/${prefix}`)).map(([k, v]) => ({ key: k.split("/").slice(2).join("/"), value: v, updatedAt: "t" })) });
  };
  const { hc } = mk({ grantedPermissions: ["kv", "kv:read:c.d"], fetchImpl });
  const s = hc.ctx.storage;
  assert.equal(await s.get("user", "a:1"), undefined);
  await s.set("user", "a:1", { n: 1 });
  await s.set("user", "b:1", 2);
  assert.deepEqual(await s.get("user", "a:1"), { n: 1 });
  assert.deepEqual((await s.list("user", "a:")).map((e) => e.key), ["a:1"]);
  await s.delete("user", "a:1");
  assert.equal(await s.get("user", "a:1"), undefined);
  // another extension's data: only with kv:read:<id>, and only reading
  mem.set("c.d/user/z", "zz");
  assert.deepEqual((await s.listFrom("c.d", "user")).map((e) => e.value), ["zz"]);
  await assert.rejects(s.listFrom("e.f", "user"), /kv:read:e\.f/);
  const { hc: nokv } = mk({ grantedPermissions: [], fetchImpl });
  await assert.rejects(nokv.ctx.storage.get("user", "k"), /"kv"/);
  await assert.rejects(nokv.ctx.storage.set("user", "k", 1), /"kv"/);
});

test("api.fetch cannot reach another extension's storage", async () => {
  const { hc } = mk();
  assert.throws(() => hc.ctx.api.fetch("/v1/ext-storage/x.y/user/k"), /another extension/);
  assert.throws(() => hc.ctx.api.fetch("/v1/ext-storage/x.y/user"), /another extension/);
  const r = await hc.ctx.api.fetch("/v1/ext-storage/a.b/user/k");
  assert.equal(r.url, "/base/v1/ext-storage/a.b/user/k");
});

test("frame helpers: series, objects, times", async () => {
  const out = join(mkdtempSync(join(tmpdir(), "sdk-frames-")), "f.mjs");
  await build({ entryPoints: [resolve(here, "../src/frames.ts")], outfile: out, bundle: true, format: "esm", logLevel: "silent" });
  const F = await import(pathToFileURL(out).href);
  const frame = { name: "s", fields: [{ name: "time", type: "time" }, { name: "value", type: "number", labels: { series: "demo" } }, { name: "bad", type: "number" }],
    values: [["2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z", "nonsense"], [1, "2", 3], [null, 5, 6]] };
  const [a, b] = F.toSeries(frame);
  assert.equal(a.name, 'value{series="demo"}');
  assert.deepEqual(a.points.map((p) => p.v), [1, 2], "unparseable time dropped, numeric string coerced");
  assert.deepEqual(b.points.map((p) => p.v), [5]);
  assert.equal(F.frameLength(frame), 3);
  assert.deepEqual(F.frameToObjects(frame, 1), [{ time: "2026-01-01T00:00:00Z", value: 1, bad: null }]);
  assert.equal(F.isTimeSeries({ fields: [{ name: "t", type: "string" }], values: [["x"]] }), false);
  assert.equal(F.toEpochMs(1700000000), 1700000000000);
  assert.equal(F.resolveTime("now-1h", 10_000_000), 10_000_000 - 3_600_000);
  assert.throws(() => F.resolveTime("yesterday"), /invalid time/);
  assert.throws(() => F.resolveRange({ from: "now", to: "now-1h" }), /after/);
  assert.deepEqual(F.uniqueNames([{ name: "a" }, { name: "a" }]), ["a", "a_2"]);
});

test("ctx.page and ctx.ui.openDialog (X26): each page call needs its permission; a host without the service refuses clearly", async () => {
  const seen = [];
  const page = { capture: async (id) => (seen.push("cap:" + id), { dataUrl: "data:image/png;base64,AA==", width: 1, height: 1, method: "dom", blanked: 0 }), context: (id, o) => (seen.push("ctx:" + id + ":" + !!o?.includeSensitive), { entries: [], data: {} }) };
  const opened = [];
  const openDialog = (id, def) => { opened.push([id, def.title]); return { close: () => opened.push("closed"), dispose() {} }; };
  const { hc } = mk({ page, openDialog, grantedPermissions: [] });
  await assert.rejects(hc.ctx.page.capture(), /needs the "page:capture" permission/);
  await assert.rejects(hc.ctx.page.context(), /needs the "page:context" permission/);
  const ok = mk({ page, openDialog, grantedPermissions: ["page:capture", "page:context"] });
  assert.equal((await ok.hc.ctx.page.capture()).method, "dom");
  await ok.hc.ctx.page.context({ includeSensitive: true });
  assert.deepEqual(seen, ["cap:a.b", "ctx:a.b:true"]);
  const h = ok.hc.ctx.ui.openDialog({ title: "T", mount() {} });
  assert.deepEqual(opened[0], ["a.b", "T"]);
  ok.hc.dispose();
  assert.equal(opened.at(-1), "closed", "disposing the extension closes its dialog");
  assert.throws(() => ok.hc.ctx.ui.openDialog({ title: "", mount() {} }), /title and mount/);
  const bare = mk({ grantedPermissions: ["page:capture", "page:context"] });
  await assert.rejects(bare.hc.ctx.page.capture(), /cannot capture/);
  await assert.rejects(bare.hc.ctx.page.context(), /cannot describe/);
  assert.throws(() => bare.hc.ctx.ui.openDialog({ title: "x", mount() {} }), /cannot show dialogs/);
  void h;
});

// R51-06: an extension in the shell realm cannot change who may reach a document through ctx.api unless it holds access:share.
test("api.fetch refuses sharing writes without access:share (hostile extension), reads and other calls stay free", async () => {
  const { hc } = mk();
  const grants = "/v1/resources/nebula.dashboards.dashboard/dashboards%3Amine/grants";
  for (const method of ["PUT", "DELETE", "POST", "PATCH", "put"]) {
    assert.throws(() => hc.ctx.api.fetch(grants, { method, body: "{}" }), /access:share/, method);
  }
  for (const sneaky of [grants + "?x=1", grants + "/", "/v1/resources/t/a%2Fb/grants".replace("%2F", "/").replace("a/b", "id"), "/v1/resources/nebula.dashboards.dashboard//dashboards:mine/grants".replace("//", "/x/").replace("/x/", "/"), "/v1/resources/T/%64ashboards/grants"]) {
    assert.throws(() => hc.ctx.api.fetch(sneaky, { method: "PUT" }), /access:share/, sneaky);
  }
  // R52-03: the path is judged as the browser will resolve it: dot segments (plain and encoded), encoded slashes, double slashes, backslashes
  for (const p of ["/v1/x/../resources/t/i/grants", "/v1/x/%2e%2e/resources/t/i/grants", "/v1/x/%2E%2E/resources/t/i/grants", "/v1/x/./../resources/t/i/grants",
    "/v1/resources/t/i/./grants", "/v1//resources/t/i//grants", "/v1/resources%2Ft%2Fi%2Fgrants", "/v1/resources/t%2Fi/x/../grants", "/v1/resources/t/i/grants#x", "/v1/resources/t/i/grants?a=/../b", "/v1/resources\\t\\i\\grants"]) {
    assert.equal(H.isSharingWrite(p, "PUT"), true, p);
  }
  for (const p of ["/v1/resources/t/i/access", "/v1/resources/t/i/grants/../access", "/v1/x/resources/t/i/grants", "/v1/boot"]) {
    assert.equal(H.isSharingWrite(p, "PUT"), false, p);
  }
  assert.equal(H.isSharingWrite("/v1/resources/t/i/grants", "GET"), false);
  assert.equal((await hc.ctx.api.fetch("/v1/resources/nebula.dashboards.dashboard/dashboards%3Amine/access")).url.endsWith("/access"), true);
  assert.equal((await hc.ctx.api.fetch(grants)).url, "/base" + grants); // reading is allowed
  await hc.ctx.api.fetch("/v1/boot", { method: "POST" });
  const sharer = mk({ grantedPermissions: ["access:share"] });
  assert.equal((await sharer.hc.ctx.api.fetch(grants, { method: "PUT", body: "{}" })).url, "/base" + grants);
});

// X36.4: an extension cannot change groups, roles or role assignments through ctx.api without access:admin; reads stay free.
test("api.fetch refuses /v1/access writes without access:admin, reads and other calls stay free", async () => {
  const { hc } = mk();
  for (const p of ["/v1/access/groups", "/v1/access/groups/local%3Aops/members/u_1", "/v1/access/roles/x", "/v1/access/bindings?role=a", "/v1/access"]) {
    for (const method of ["PUT", "POST", "PATCH", "DELETE"]) assert.throws(() => hc.ctx.api.fetch(p, { method }), /access:admin/, method + " " + p);
  }
  for (const p of ["/v1/access/groups", "/v1/access/types", "/v1/access/bindings"]) assert.equal((await hc.ctx.api.fetch(p)).url, "/base" + p);
  for (const p of ["/v1/x/../access/bindings", "/v1/x/%2e%2e/access/roles/a", "/v1//access//bindings", "/v1/access%2Fgroups"]) assert.equal(H.isAccessAdminWrite(p, "PUT"), true, p);
  assert.equal(H.isAccessAdminWrite("/v1/accessx/foo", "PUT"), false);
  assert.equal(H.isAccessAdminWrite("/v1/resources/t/i/grants", "PUT"), false); // that one is access:share
  const adm = mk({ grantedPermissions: ["access:admin"] });
  assert.equal((await adm.hc.ctx.api.fetch("/v1/access/groups", { method: "POST", body: "{}" })).url, "/base/v1/access/groups");
});

// R92-04: the extension center is its own authority: access:admin (roles) does not open /v1/center, center:admin does, and center:admin does not open /v1/access.
test("api.fetch guards every /v1/center call, reads included, under center:admin and not under access:admin", async () => {
  const paths = ["/v1/center", "/v1/center/publishers", "/v1/center/submissions/s1/approve", "/v1/center/keys", "/v1//center/publishers"];
  const adm = mk({ grantedPermissions: ["access:admin", "access:share", "agent:admin"] });
  for (const p of paths) for (const method of ["GET", "POST", "PUT", "DELETE"]) assert.throws(() => adm.hc.ctx.api.fetch(p, { method }), /center:admin/, method + " " + p);
  for (const p of paths) assert.equal(H.isAccessAdminWrite(p, "POST"), false, "the center is not part of access:admin: " + p);
  assert.equal(H.isCenterCall("/v1/center/publishers"), true);
  assert.equal(H.isCenterCall("/v1/x/../center/publishers"), true);
  assert.equal(H.isCenterCall("/v1/centerx"), false);
  assert.equal(H.isCenterCall("/v1/access/groups"), false);
  const c = mk({ grantedPermissions: ["center:admin"] });
  for (const p of paths.slice(0, 3)) assert.equal((await c.hc.ctx.api.fetch(p, { method: "POST", body: "{}" })).url, "/base" + p);
  assert.equal((await c.hc.ctx.api.fetch("/v1/center/publishers")).url, "/base/v1/center/publishers");
  assert.throws(() => c.hc.ctx.api.fetch("/v1/access/groups", { method: "POST" }), /access:admin/);
});

// ---- X43.2: correlation id and trace context on every API call ----
test("api.fetch adds a correlation id and traceparent the extension cannot forge, one id per action", async () => {
  const seen = [];
  const { hc } = mk({ fetchImpl: async (url, init) => { seen.push(new Headers(init.headers)); return { status: 200, headers: new Headers({ "X-Nebula-Correlation": "c_" + "a".repeat(26), "Traceresponse": "00-" + "1".repeat(32) + "-" + "2".repeat(16) + "-00", "X-Request-Id": "0123456789abcdef" }) }; } });
  await hc.ctx.api.fetch("/v1/boot", { headers: { "X-Nebula-Correlation": "c_forgedforgedforgedforgedaa", traceparent: "00-bad", tracestate: "x=y" } });
  const a = seen[0];
  assert.match(a.get("x-nebula-correlation"), /^c_[a-z2-7]{26}$/);
  assert.notEqual(a.get("x-nebula-correlation"), "c_forgedforgedforgedforgedaa");
  assert.match(a.get("traceparent"), /^00-[0-9a-f]{32}-[0-9a-f]{16}-00$/, "flags 00: the server decides sampling");
  assert.equal(a.get("tracestate"), null);
  // two calls outside an action get two ids; inside one action both calls share the id
  await hc.ctx.api.fetch("/v1/boot");
  assert.notEqual(seen[1].get("x-nebula-correlation"), a.get("x-nebula-correlation"));
});

test("runInAction shares one correlation id between the calls of an action", async () => {
  const seen = [];
  const { hc } = mk({ fetchImpl: async (url, init) => { seen.push(new Headers(init.headers).get("x-nebula-correlation")); return { status: 200 }; } });
  const { runInAction, newCorrelationId, isCorrelationId, currentAction } = H;
  const id = newCorrelationId();
  assert.ok(isCorrelationId(id) && id.length === 28);
  assert.ok(!isCorrelationId(id.toUpperCase()) && !isCorrelationId(id + "x") && !isCorrelationId("c_" + "1".repeat(26)));
  runInAction(() => { hc.ctx.api.fetch("/v1/a"); hc.ctx.api.fetch("/v1/b"); assert.equal(currentAction(), id); }, id);
  assert.equal(currentAction(), undefined, "the action ends with its function");
  await hc.ctx.api.fetch("/v1/c");
  assert.deepEqual(seen.slice(0, 2), [id, id]);
  assert.notEqual(seen[2], id);
});

test("onTrace gets only well formed ids from the response, and its failure never breaks the call", async () => {
  const got = [];
  const { hc } = mk({
    fetchImpl: async () => ({ status: 401, headers: new Headers({ "X-Nebula-Correlation": "<script>", "Traceresponse": "junk", "X-Request-Id": "0123456789abcdef" }) }),
    onTrace: (i) => { got.push(i); throw new Error("observer bug"); },
  });
  const r = await hc.ctx.api.fetch("/v1/boot");
  assert.equal(r.status, 401);
  await new Promise((res) => setTimeout(res, 5));
  assert.deepEqual(got, [{ correlation: "", traceresponse: "", requestId: "0123456789abcdef", status: 401, extensionId: "a.b" }]);
});

// R60-01: the guarded set is DERIVED from the session-only operations of api/openapi.yaml, so a new session-only route cannot be forgotten.
// Exempt: operations that are the caller's own act, not a change of who holds access (feedback, journeys).
test("every session-only write of the API is guarded by access:share or access:admin in ctx.api", async () => {
  const { parse } = await import("yaml");
  const { readFileSync } = await import("node:fs");
  const spec = parse(readFileSync(resolve(here, "../../../api/openapi.yaml"), "utf8"));
  // X35.6a: deleting a report and downloading its file are the person's own act on data they may read, not a change of who holds access.
  const exempt = [/^\/v1\/feedback/, /^\/v1\/journeys/, /^\/v1\/reports\/[^/]+$/, /^\/v1\/report-runs\//];
  const seen = [];
  for (const [path, item] of Object.entries(spec.paths)) for (const [method, op] of Object.entries(item)) {
    if (!op || typeof op !== "object" || !op["x-nebula-session-only"] || exempt.some((r) => r.test(path))) continue;
    const concrete = path.replace(/\{[^}]+\}/g, "x1");
    seen.push(method + " " + path);
    assert.ok(H.isSharingWrite(concrete, method) || H.isAccessAdminWrite(concrete, method) || H.isCenterCall(concrete), `${method.toUpperCase()} ${path} (${op.operationId}) is session-only but no ctx.api guard covers it`);
    // and it is refused through the host without the permission
    const { hc } = mk();
    assert.throws(() => hc.ctx.api.fetch(concrete, { method: method.toUpperCase() }), /(access:(admin|share)|center:admin)/, `${method} ${path}`);
  }
  assert.ok(seen.length >= 15, "the derivation found the operations: " + seen.length);
  assert.ok(seen.some((x) => x.includes("/v1/service-identities")), "service identity operations are in the derived set");
  // the legacy routes under the same normalisation as the new ones: dot segments, %2e, doubled and encoded slashes, case
  for (const p of ["/v1/auth/users", "/v1/auth/users/u_1", "/v1/auth/roles/r", "/v1/auth/group-mappings", "/v1/x/../auth/users", "/v1/x/%2e%2e/auth/roles/r", "/v1/x/%2E%2E/auth/group-mappings",
    "/v1//auth//users", "/v1/auth%2Fusers", "/v1/auth%2fgroup-mappings", "/V1/AUTH/Users/u_1", "/v1/auth/users?x=1", "/v1/auth/roles/r#f"]) {
    assert.equal(H.isAccessAdminWrite(p, "POST"), true, p);
  }
  for (const p of ["/v1/auth/tokens", "/v1/auth/login", "/v1/authx/users", "/v1/x/auth/users"]) assert.equal(H.isAccessAdminWrite(p, "POST"), false, p);
  for (const p of ["/v1/auth/users", "/v1/auth/roles/r", "/v1/auth/group-mappings"]) assert.equal(H.isAccessAdminWrite(p, "GET"), false, "reads stay free " + p);
});

// R75-01: an operation that returns a secret, and every operation of the service identity family, is guarded under access:admin, derived from the spec.
test("secret returning and service identity operations are guarded by access:admin in ctx.api", async () => {
  const { parse } = await import("yaml");
  const { readFileSync } = await import("node:fs");
  const spec = parse(readFileSync(resolve(here, "../../../api/openapi.yaml"), "utf8"));
  // exempt: a person's own API tokens (self service), the extension's own sandbox token. The agent provider key is guarded by agent:admin (R77-01). A new secret returning operation must be guarded or listed here on purpose.
  const ownSecret = [/^\/v1\/tokens/, /^\/v1\/auth\/tokens/, /^\/v1\/extensions\/\{id\}\/sandbox-token$/];
  const seen = [];
  for (const [path, item] of Object.entries(spec.paths)) for (const [method, op] of Object.entries(item)) {
    if (!op || typeof op !== "object" || !op.operationId) continue;
    const family = /^\/v1\/service-identities/.test(path);
    const agentKey = /^\/v1\/agent\//.test(path); // R77-01: guarded by agent:admin, see the next test
    const secret = op["x-nebula-secret-response"] === true && !agentKey && !ownSecret.some((r) => r.test(path));
    if (!family && !secret) continue;
    const concrete = path.replace(/\{[^}]+\}/g, "x1");
    const writes = method !== "get";
    const credentialList = /\/credentials$/.test(path);
    if (family && !writes && !credentialList) continue; // listing and reading identity metadata is free
    seen.push(op.operationId);
    assert.ok(H.isAccessAdminWrite(concrete, method), `${method.toUpperCase()} ${path} (${op.operationId}) has no ctx.api guard`);
    const { hc } = mk();
    assert.throws(() => hc.ctx.api.fetch(concrete, { method: method.toUpperCase() }), /access:admin/, `${method} ${path}`);
  }
  for (const id of ["createServiceIdentity", "updateServiceIdentity", "setServiceIdentityState", "issueServiceIdentityCredential", "listServiceIdentityCredentials"]) assert.ok(seen.includes(id), id);
  for (const p of ["/v1/service-identities", "/v1/service-identities/si_x/credentials", "/v1/x/../service-identities/si_x/state", "/v1//service-identities"]) assert.equal(H.isAccessAdminWrite(p, "POST"), true, p);
  assert.equal(H.isAccessAdminWrite("/v1/service-identities/si_x", "GET"), false); // metadata reads stay free
  assert.equal(H.isAccessAdminWrite("/v1/service-identities/si_x/credentials", "GET"), true);
  assert.equal(H.isAccessAdminWrite("/v1/service-identitiesx", "POST"), false);
});

// R77-01: where the agent sends data and which key it holds is guarded by agent:admin, derived from the spec: every admin-scope write under
// /v1/agent/ plus writes to /v1/config that name an agent.* key.
test("agent provider, key, MCP server and agent.* config writes are guarded by agent:admin in ctx.api", async () => {
  const { parse } = await import("yaml");
  const { readFileSync } = await import("node:fs");
  const spec = parse(readFileSync(resolve(here, "../../../api/openapi.yaml"), "utf8"));
  const seen = [];
  for (const [path, item] of Object.entries(spec.paths)) for (const [method, op] of Object.entries(item)) {
    if (!op || typeof op !== "object" || !op.operationId || !/^\/v1\/agent\//.test(path)) continue;
    if (op["x-nebula-scope"] !== "admin" || method === "get") continue;
    const concrete = path.replace(/\{[^}]+\}/g, "x1");
    seen.push(op.operationId);
    assert.ok(H.isAgentAdminWrite(concrete, method), `${method.toUpperCase()} ${path} (${op.operationId}) has no agent:admin guard`);
    const { hc } = mk();
    assert.throws(() => hc.ctx.api.fetch(concrete, { method: method.toUpperCase() }), /agent:admin/, `${method} ${path}`);
  }
  for (const id of ["putAgentProviderKey", "deleteAgentProviderKey", "putAgentMcpServer", "deleteAgentMcpServer"]) assert.ok(seen.includes(id), id);
  // a secret-returning or admin operation under /v1/agent/ that is not guarded must be added on purpose
  for (const [path, item] of Object.entries(spec.paths)) for (const [method, op] of Object.entries(item)) {
    if (!op || typeof op !== "object" || !/^\/v1\/agent\//.test(path) || method === "get") continue;
    if (op["x-nebula-secret-response"] === true) assert.ok(H.isAgentAdminWrite(path.replace(/\{[^}]+\}/g, "x1"), method), op.operationId);
  }
});

test("agent:admin guard: path forms of the key route", () => {
  const forms = ["/v1/agent/provider/key", "/V1/Agent/Provider/KEY", "/v1//agent//provider/key", "/v1/x/../agent/provider/key", "/v1/x/%2e%2e/agent/provider/key",
    "/v1/agent/%70rovider/key", "/v1/agent/provider/key/", "/v1/agent/provider/key?x=1", "/v1/agent/provider/key#f", "http://h/v1/agent/provider/key", "/v1/agent/provider%2Fkey", "/v1/agent/./provider/key"];
  for (const p of forms) for (const m of ["PUT", "put", "DELETE", "POST"]) assert.equal(H.isAgentAdminWrite(p, m), true, m + " " + p);
  for (const p of forms) assert.equal(H.isAgentAdminWrite(p, "GET"), false, "read " + p);
  assert.equal(H.isAgentAdminWrite("/v1/agentx/provider/key", "PUT"), false);
  assert.equal(H.isAgentAdminWrite("/v1/agent/sessions", "POST"), false);
  // the host refuses the same forms without the permission
  for (const p of forms.filter((f) => !f.startsWith("http") && !f.startsWith("/V1") && !f.includes("..") && !f.includes("/./"))) {
    const { hc } = mk();
    assert.throws(() => hc.ctx.api.fetch(p, { method: "PUT", body: "{}" }), /agent:admin/, p);
  }
});

test("agent:admin guard: every /v1/config write (R78-01: duplicate key bodies cannot slip through)", () => {
  const b = (o) => JSON.stringify(o);
  const bad = [b({ set: { "agent.base_url": "https://x" } }), b({ set: { "Agent.Provider": "x" } }), b({ set: { " agent.base_url_allow_hosts": ["x"] } }), b({ unset: ["agent.base_url"] }),
    b({ set: { "ui.a": 1, "agent.provider": "p" } }), "not json", b([1]), b({ set: "agent.x" }), b({ other: 1 }), new Uint8Array([1]), b({ unset: [1] }),
    '{"set":{"agent.base_url":"https://x"},"set":{"x.y":1}}', '{"set":{"x.y":1},"set":{"agent.base_url":"https://x"}}', b({ set: { "ui.theme": "dark" } }), b({ set: {} }), undefined];
  for (const body of bad) for (const p of ["/v1/config", "/v1/config/", "/V1//Config", "/v1/x/../config", "/v1/%63onfig", "/v1/config?a=1", "http://h/v1/config"]) {
    assert.equal(H.isAgentAdminWrite(p, "PATCH", body), true, p + " " + String(body).slice(0, 30));
  }
  assert.equal(H.isAgentAdminWrite("/v1/config", "GET"), false);
  const { hc } = mk();
  assert.throws(() => hc.ctx.api.fetch("/v1/config", { method: "PATCH", body: b({ set: { "agent.base_url": "https://x" } }) }), /agent:admin/);
});

// X35.3d: binding routes. Writes are guarded by access:admin through ctx.api (the spec derived tests above cover the operations; this covers the forms).
test("service identity binding writes are guarded by access:admin in ctx.api, reads are free", () => {
  for (const p of ["/v1/service-identity-bindings/workflow/nightly", "/v1/service-identity-bindings/job/j1/review", "/v1//service-identity-bindings/workflow/x", "/v1/x/../service-identity-bindings/job/x", "/v1/service-identity-bindings%2Fworkflow/x", "/v1/Service-Identity-Bindings/job/x/"]) {
    for (const m of ["PUT", "POST", "DELETE", "put"]) assert.equal(H.isAccessAdminWrite(p, m), true, m + " " + p);
    assert.equal(H.isAccessAdminWrite(p, "GET"), false, "read " + p);
  }
  assert.equal(H.isAccessAdminWrite("/v1/service-identity-bindingsx/workflow/x", "PUT"), false);
  const { hc } = mk();
  assert.throws(() => hc.ctx.api.fetch("/v1/service-identity-bindings/workflow/nightly", { method: "PUT", body: "{}" }), /access:admin/);
  assert.throws(() => hc.ctx.api.fetch("/v1/service-identities/si_aaaaaaaaaaaaaaaaaaaaaaaaaa/disable", { method: "POST" }), /access:admin/);
});

test("ctx.notify needs notify:send and goes through the notify routes (X34.2b)", async () => {
  const seen = [];
  const fetchImpl = async (url, init) => { seen.push((init?.method ?? "GET") + " " + url); return { ok: true, status: 200, headers: new Headers({ "content-type": "application/json" }), json: async () => ({ items: [], id: "d1", status: "queued" }), text: async () => "{}" }; };
  const none = mk({ fetchImpl }).hc.ctx;
  await assert.rejects(() => none.notify.send({ template: "report.ready", vars: {}, target: { channel: "nc_x" }, idempotencyKey: "k", purpose: "p" }), /notify:send/);
  await assert.rejects(() => none.notify.channels(), /notify:send/);
  const ok = mk({ fetchImpl, grantedPermissions: ["notify:send"] }).hc.ctx;
  assert.deepEqual(await ok.notify.channels(), []);
  assert.equal((await ok.notify.send({ template: "report.ready", vars: {}, target: { channel: "nc_x" }, idempotencyKey: "k", purpose: "p" })).status, "queued");
  await ok.notify.status("d 1");
  assert.deepEqual(seen, ["GET /base/v1/notify/channels", "POST /base/v1/notify/send", "GET /base/v1/notify/deliveries/d%201"]);
  // channel writes through ctx.api need access:admin
  await assert.rejects(async () => ok.api.fetch("/v1/notify/channels", { method: "POST", body: "{}" }), /access:admin|permission/i);
});

test("ctx.alerts and the alerting routes of ctx.api need the alerts permissions (X34.2d-3)", async () => {
  const seen = [];
  const fetchImpl = async (url, init) => { seen.push((init?.method ?? "GET") + " " + url); return { ok: true, status: init?.method === "DELETE" || /\/ack$/.test(url) ? 204 : 200, headers: new Headers({ "content-type": "application/json" }), json: async () => ({ items: [{ id: "ar_x", state: "firing", fingerprint: "f" }], id: "as_x" }), text: async () => "{}" }; };
  const none = mk({ fetchImpl }).hc.ctx;
  await assert.rejects(() => none.alerts.rules(), /alerts:read/);
  assert.throws(() => none.api.fetch("/v1/alerting/rules"), /alerts:read/);
  assert.throws(() => none.api.fetch("/v1/alerting/rules/ar_x/instances/f/ack", { method: "POST" }), /alerts:write/);
  const rd = mk({ fetchImpl, grantedPermissions: ["alerts:read"] }).hc.ctx;
  assert.equal((await rd.alerts.rules()).length, 1);
  await assert.rejects(() => rd.alerts.createRule({ group: "ag_x", name: "abc", expr: { kind: "query", datasource: "d", query: "q" }, condition: { op: "absent" } }), /alerts:write/);
  await assert.rejects(() => rd.alerts.createSilence({ matchers: [], startsAt: "x", endsAt: "y", reason: "abc" }), /alerts:silence/);
  assert.throws(() => rd.api.fetch("/v1/alerting/silences", { method: "POST", body: "{}" }), /alerts:silence/);
  // write carries read; silence does not read; admin is never an extension permission
  const wr = mk({ fetchImpl, grantedPermissions: ["alerts:write"] }).hc.ctx;
  await wr.alerts.groups();
  await wr.alerts.createRule({ group: "ag_x", name: "abc", expr: { kind: "query", datasource: "d", query: "q" }, condition: { op: "absent" } }, { dryRun: true });
  await wr.alerts.ack("ar_x", "f", "looking");
  const sl = mk({ fetchImpl, grantedPermissions: ["alerts:silence"] }).hc.ctx;
  await assert.rejects(() => sl.alerts.rules(), /alerts:read/);
  await sl.alerts.createSilence({ matchers: [], startsAt: "x", endsAt: "y", reason: "abc" });
  await sl.alerts.expireSilence("as_x");
  assert.deepEqual(seen.slice(-7), ["GET /base/v1/alerting/rules", "GET /base/v1/alerting/groups", "POST /base/v1/alerting/rules?dryRun=true", "POST /base/v1/alerting/rules/ar_x/instances/f/ack", "POST /base/v1/alerting/silences", "DELETE /base/v1/alerting/silences/as_x"].slice(-7));
  // R95-01: a query through ctx.api.fetch needs a datasource grant like ctx.data.query
  for (const p of ["/v1/query", "/v1/query/", "/v1/datasources/ds_1/query", "/v1/%71uery", "/v1//query"]) {
    assert.equal(H.isDatasourceQuery(p), true, p);
    assert.throws(() => mk().hc.ctx.api.fetch(p, { method: "POST", body: "{}" }), /datasource:<type>/, p);
    for (const g of ["datasource:*", "datasource:opensearch"]) await mk({ grantedPermissions: [g] }).hc.ctx.api.fetch(p, { method: "POST", body: "{}" });
  }
  // R96-04: the forms that slipped: path parameters and an encoded slash inside an id
  for (const p of ["/v1/query;a=b", "/v1/query;a=b/", "/v1/datasources/a%2Fb/query", "/v1/datasources/ds_1;x=y/query", "/v1/%2576uery"]) {
    if (p === "/v1/%2576uery") { assert.equal(H.isDatasourceQuery(p), false, "a double encoded name is not decoded twice"); continue; }
    assert.equal(H.isDatasourceQuery(p), true, p);
    assert.throws(() => mk().hc.ctx.api.fetch(p, { method: "POST", body: "{}" }), /datasource:<type>/, p);
  }
  // R94-02: send and deliveries need notify:send
  for (const [p, m] of [["/v1/notify/send", "POST"], ["/v1/notify/send/", "POST"], ["/v1/notify/send;a=b", "POST"], ["/v1/notify/%73end", "POST"], ["/v1/notify/deliveries/nd_1", "GET"], ["/v1/notify/deliveries/nd%2F1", "GET"], ["/v1/notify/deliveries", "POST"], ["/v1//notify//send", "POST"]]) {
    assert.ok(H.notifyPermission(p, m), p);
    assert.throws(() => mk().hc.ctx.api.fetch(p, { method: m, body: m === "GET" ? undefined : "{}" }), /notify:send/, p + " without a grant");
    await mk({ grantedPermissions: ["notify:send"] }).hc.ctx.api.fetch(p, { method: m, body: m === "GET" ? undefined : "{}" });
  }
  // access:admin may read a delivery (the test of a channel in Access) but never send
  await mk({ grantedPermissions: ["access:admin"] }).hc.ctx.api.fetch("/v1/notify/deliveries/nd_1");
  assert.throws(() => mk({ grantedPermissions: ["access:admin"] }).hc.ctx.api.fetch("/v1/notify/send", { method: "POST", body: "{}" }), /notify:send/);
  // R98-01: reading channels needs notify:send or access:admin; writes keep the access:admin guard
  for (const p of ["/v1/notify/channels", "/v1/notify/channels/nc_1", "/v1/notify/channels;a=b", "/v1/notify/channels/nc%2F1"]) {
    assert.equal(H.notifyPermission(p, "GET"), "notify:send|access:admin", p);
    assert.throws(() => mk().hc.ctx.api.fetch(p), /notify:send/, p);
    await mk({ grantedPermissions: ["notify:send"] }).hc.ctx.api.fetch(p);
    await mk({ grantedPermissions: ["access:admin"] }).hc.ctx.api.fetch(p);
  }
  assert.equal(H.notifyPermission("/v1/notify/channels", "POST"), null, "a write is the access:admin guard's");
  assert.throws(() => mk({ grantedPermissions: ["notify:send"] }).hc.ctx.api.fetch("/v1/notify/channels", { method: "POST", body: "{}" }), /access:admin/);
  for (const p of ["/v1/notify/sender"]) assert.equal(H.notifyPermission(p, "GET"), null, p);
  for (const p of ["/v1/query/analyze", "/v1/datasources", "/v1/datasources/ds_1"]) assert.equal(H.isDatasourceQuery(p), false, p);
  assert.equal(H.alertingPermission("/v1/alerting/policy", "PUT"), null); // X25.p12-03: access:admin alone, like approving a group
  assert.equal(H.alertingPermission("/v1/alerting/policy/dry-run", "POST"), null);
  // R94-03: the routing policy names channels and recipients, so a READ needs access:admin as well (alerts:read alone must not get it)
  for (const p of ["/v1/alerting/policy", "/v1/alerting/policy/versions", "/v1/alerting//policy", "/v1/alerting/%70olicy"]) {
    assert.equal(H.alertingPermission(p, "GET"), null, p);
    for (const m of ["GET", "HEAD", "OPTIONS", undefined]) assert.equal(H.isAccessAdminWrite(p, m), true, p + " " + m);
    assert.throws(() => mk({ fetchImpl, grantedPermissions: ["alerts:read"] }).hc.ctx.api.fetch(p), /access:admin/, p);
    assert.throws(() => mk({ fetchImpl, grantedPermissions: ["alerts:write"] }).hc.ctx.api.fetch(p), /access:admin/, p);
    await mk({ fetchImpl, grantedPermissions: ["access:admin"] }).hc.ctx.api.fetch(p);
  }
  assert.equal(H.isAccessAdminWrite("/v1/alerting/policyx", "GET"), false);
  assert.equal(H.isAccessAdminWrite("/v1/alerting/rules", "GET"), false);
  assert.equal(H.isAccessAdminWrite("/v1/alerting/policy", "PUT"), true);
  assert.equal(H.alertingPermission("/v1/alerting/system-silence", "POST"), "alerts:write");
  assert.equal(H.alertingPermission("/v1/alerting/silences/as_x", "DELETE"), "alerts:silence");
  assert.equal(H.alertingPermission("/v1/alerting/groups", "GET"), "alerts:read");
  assert.equal(H.alertingPermission("/v1/x/%2e%2e/alerting//rules", "GET"), "alerts:read");
  assert.equal(H.alertingPermission("/v1/notify/channels", "GET"), null);
  assert.equal(H.alertingPermission("/v1/alertingx", "POST"), null);
  // X34.3a: approving a group is gated by access:admin alone (Access holds alerts:read, not alerts:write); every other write there still needs alerts:write
  assert.equal(H.alertingPermission("/v1/alerting/groups/ag_x/approve", "POST"), null);
  assert.equal(H.alertingPermission("/v1/alerting/groups/ag_x/approve?dryRun=true", "POST"), null);
  assert.equal(H.alertingPermission("/v1/alerting/groups/ag_x/pause", "POST"), "alerts:write");
  assert.equal(H.alertingPermission("/v1/alerting/groups/ag%2Fx/approve", "POST"), "alerts:write");
  assert.equal(H.isAccessAdminWrite("/v1/alerting/groups/ag_x/approve", "POST"), true);
  // an extension holding only alerts:admin gets nothing: it is not an extension permission and carries nothing here
  assert.equal(H.holdsAlerts(["alerts:admin"], "alerts:read"), false);
});

test("ctx.permissions reports the granted permissions, frozen, and is a copy (X25.p13-9)", () => {
  const given = ["alerts:read", "kv"];
  const { hc } = mk({ grantedPermissions: given });
  assert.deepEqual([...hc.ctx.permissions], ["alerts:read", "kv"]);
  assert.ok(Object.isFrozen(hc.ctx.permissions));
  given.push("alerts:write");
  assert.deepEqual([...hc.ctx.permissions], ["alerts:read", "kv"], "a later change of the host list does not leak into what the extension holds");
  assert.throws(() => { "use strict"; hc.ctx.permissions.push("x"); });
});

// M6.2: the MCP proxy routes need the manifest permission mcp:<server> through ctx.api, and are not an agent:admin write.
test("MCP proxy routes are guarded by mcp:<server> in ctx.api", () => {
  const ok = ["/v1/agent/mcp-servers/docs/tools", "/v1/agent/mcp-servers/docs/call", "/v1//agent//mcp-servers/docs/call", "/v1/x/../agent/mcp-servers/docs/tools", "/v1/agent/mcp-servers/docs/call?x=1", "/v1/agent/mcp%2dservers/docs/call"];
  for (const p of ok) assert.equal(H.mcpProxyServer(p), "docs", p);
  for (const p of ["/v1/agent/mcp-servers", "/v1/agent/mcp-servers/docs", "/v1/agent/mcp-servers/docs/tools/x", "/v1/agentx/mcp-servers/docs/call", "/v1/agent/sessions"]) assert.equal(H.mcpProxyServer(p), null, p);
  assert.equal(H.isAgentAdminWrite("/v1/agent/mcp-servers/docs/call", "POST"), false);
  assert.equal(H.isAgentAdminWrite("/v1/agent/mcp-servers/docs", "PUT"), true);
  const { hc } = mk();
  assert.throws(() => hc.ctx.api.fetch("/v1/agent/mcp-servers/docs/call", { method: "POST", body: "{}" }), /mcp:<server>/);
  assert.throws(() => hc.ctx.api.fetch("/v1/agent/mcp-servers/docs/tools"), /mcp:<server>/);
  const other = mk({ grantedPermissions: ["mcp:wiki"] });
  assert.throws(() => other.hc.ctx.api.fetch("/v1/agent/mcp-servers/docs/tools"), /mcp:<server>/);
  const good = mk({ grantedPermissions: ["mcp:docs"] });
  assert.doesNotThrow(() => good.hc.ctx.api.fetch("/v1/agent/mcp-servers/docs/tools"));
});

// M6.3: outbound integrations and webhooks are an authority change: writes (and authorize, test, revoke) need access:admin through ctx.api, reads are free.
test("integrations and webhooks writes are guarded by access:admin in ctx.api", () => {
  for (const p of ["/v1/integrations/gh", "/v1/integrations/gh/authorize", "/v1/webhooks/ops", "/v1/webhooks/ops/test", "/v1//integrations/gh", "/v1/x/../webhooks/ops"]) {
    for (const m of ["PUT", "POST", "DELETE"]) assert.equal(H.isAccessAdminWrite(p, m), true, m + " " + p);
    assert.equal(H.isAccessAdminWrite(p, "GET"), false, "read " + p);
  }
  assert.equal(H.isAccessAdminWrite("/v1/integrationsx", "PUT"), false);
});

// X25.p16-9, p17-10: the wait the server asks for reaches the page.
test("parseRetryAfter: absent, zero, huge (capped at 60 s) and non numeric", () => {
  assert.equal(H.parseRetryAfter(null), undefined);
  assert.equal(H.parseRetryAfter(undefined), undefined);
  assert.equal(H.parseRetryAfter(""), undefined);
  assert.equal(H.parseRetryAfter("0"), 0);
  assert.equal(H.parseRetryAfter("20"), 20);
  assert.equal(H.parseRetryAfter(" 7 "), 7);
  assert.equal(H.parseRetryAfter("86400"), 60, "a day is capped at a minute");
  assert.equal(H.parseRetryAfter("99999999999999999999"), 60);
  assert.equal(H.parseRetryAfter("soon"), undefined);
  assert.equal(H.parseRetryAfter("Wed, 21 Oct 2026 07:28:00 GMT"), undefined, "an HTTP date is ignored");
  assert.equal(H.parseRetryAfter("-5"), undefined);
  assert.equal(H.parseRetryAfter("1.5"), undefined);
});
test("a 429 with Retry-After reaches the caller as error.retryAfter; without the header it is undefined", async () => {
  const mkRes = (status, body, headers) => ({ ok: false, status, headers: new Headers(headers), json: async () => body });
  let h = { "Retry-After": "20" };
  const { hc } = mk({ grantedPermissions: ["datasource:static"], fetchImpl: async (u) => (/\/query/.test(u) ? mkRes(429, { code: "rate_limited", message: "this tenant exceeded its query rate" }, h) : { ok: true, status: 200, headers: new Headers(), json: async () => ({ id: "s1", name: "S", type: "static" }) }) });
  const e1 = await hc.ctx.data.query("s1", { query: {}, timeRange: { from: "now-15m", to: "now" } }).catch((e) => e);
  assert.equal(e1.status, 429); assert.equal(e1.retryAfter, 20);
  h = {};
  const e2 = await hc.ctx.data.query("s1", { query: {}, timeRange: { from: "now-15m", to: "now" } }).catch((e) => e);
  assert.equal(e2.retryAfter, undefined);
});

// R171-06: a malformed % escape matches nothing instead of throwing, and a tie between routes with the same number of parameters does not depend on registration order.
test("matchRoute: a malformed percent escape in a parameter segment is no match, not an exception", () => {
  for (const bad of ["/dash/%E0%A4%A", "/dash/%", "/dash/%zz", "/dash/%E0%A4%A/", "/dash/a%"]) assert.equal(H.matchRoute("/dash/:id", bad), null, bad);
  assert.deepEqual(H.matchRoute("/dash/:id", "/dash/a%20b"), { id: "a b" });
  assert.equal(H.matchRoute("/dash/x", "/dash/x%"), null, "a literal segment never decoded");
  assert.equal(H.bestRoute([{ path: "/dash/:id" }, { path: "/other/:id" }], "/dash/%E0%A4%A"), null, "bestRoute does not throw either");
  assert.equal(H.bestRoute([{ path: "/:a/b", id: 1 }, { path: "/x/:b", id: 2 }], "/x/%zz"), null);
});

test("bestRoute: the same answer in any registration order, the literal further left wins a tie", () => {
  const A = { path: "/:a/b", id: "a" }, B = { path: "/x/:b", id: "b" };
  assert.equal(H.bestRoute([A, B], "/x/b").def.id, "b");
  assert.equal(H.bestRoute([B, A], "/x/b").def.id, "b");
  const C = { path: "/:p/:q/z", id: "c" }, D = { path: "/y/:q/:r", id: "d" }, E = { path: "/:p/y/:r", id: "e" };
  for (const order of [[C, D, E], [E, D, C], [D, C, E], [C, E, D], [D, E, C], [E, C, D]]) assert.equal(H.bestRoute(order, "/y/y/z").def.id, "d", order.map((x) => x.id).join());
  const P = { path: "/:b/x", id: "p" }, Q = { path: "/:a/x", id: "q" };
  assert.equal(H.bestRoute([P, Q], "/k/x").def.id, "q");
  assert.equal(H.bestRoute([Q, P], "/k/x").def.id, "q", "same pattern shape: the pattern text decides, not the order");
  const same = [{ path: "/a/:x", id: 1 }, { path: "/a/:x", id: 2 }];
  assert.equal(H.bestRoute(same, "/a/q").def.id, 1, "an identical pattern keeps the first registered");
  assert.equal(H.bestRoute([{ path: "/pages/x.y", id: "lit" }, { path: "/:a/x.y", id: "par" }], "/pages/x.y").def.id, "lit", "R170-04 still holds");
  assert.deepEqual(H.bestRoute([A], "/q/b").params, { a: "q" });
});

test("ctx.settings reads and writes only this extension's settings, needs the settings permission and tells onChange", async () => {
  let stored = "Hi"; // what the server holds
  const r = recorder([
    [/GET \/base\/v1\/ext-settings\/a\.b(\?.*)?$/, (u) => ok({ values: u.includes("datasource=ds1") ? { region: "eu-1", title: "Hi" } : { title: stored, ["__proto__"]: 1 } })],
    [/PUT \/base\/v1\/ext-settings\/a\.b$/, (_u, init) => { stored = JSON.parse(init.body).values.title; return ok({ values: { title: stored } }); }],
  ]);
  const { hc } = mk({ grantedPermissions: ["settings"], fetchImpl: r.fetchImpl });
  const s = hc.ctx.settings;
  const v = await s.get();
  assert.equal(v.title, "Hi");
  assert.equal(Object.getPrototypeOf(v), null, "values are a null-prototype object: no key can reach Object.prototype");
  assert.ok(Object.isFrozen(v));
  assert.equal((await s.get({ datasource: "ds1" })).region, "eu-1");
  assert.ok(r.calls.some((c) => c.url.endsWith("?datasource=ds1")));
  const heard = [];
  const sub = s.onChange((x) => heard.push(x.title));
  const nv = await s.set({ title: "New" });
  assert.equal(nv.title, "New");
  await new Promise((r2) => setTimeout(r2, 10));
  assert.deepEqual(heard, ["New"], "onChange hands on what the server holds, read again after the signal");
  assert.deepEqual(r.calls.find((c) => c.method === "PUT").body, { values: { title: "New" } });
  sub.dispose();
  await s.set({ title: "Again" });
  await new Promise((r2) => setTimeout(r2, 10));
  assert.deepEqual(heard, ["New"], "a disposed listener hears nothing");
  const { hc: no } = mk({ grantedPermissions: ["kv"], fetchImpl: r.fetchImpl });
  const before = r.calls.length;
  await assert.rejects(no.ctx.settings.get(), /"settings"/);
  await assert.rejects(no.ctx.settings.set({ a: 1 }), /"settings"/);
  assert.throws(() => no.ctx.settings.onChange(() => {}), /"settings"/);
  assert.equal(r.calls.length, before, "no call without the permission");
  assert.throws(() => hc.ctx.api.fetch("/v1/ext-settings/x.y"), /another extension/);
  assert.ok(await hc.ctx.api.fetch("/v1/ext-settings/a.b"));
});

// R177-04: settings.changed is not a topic an extension can forge or read by prefix, and onChange never trusts the payload it is signalled with.
test("R177-04: a forged settings.changed does not reach onChange with its payload, cannot be emitted, and a prefix does not listen to another extension's", async () => {
  let stored = "real";
  const r = recorder([[/GET \/base\/v1\/ext-settings\/a\.b(\?.*)?$/, () => ok({ values: { title: stored } })]]);
  const { hc, bus } = mk({ grantedPermissions: ["settings"], fetchImpl: r.fetchImpl });
  const heard = [];
  hc.ctx.settings.onChange((x) => heard.push(x.title));
  bus.emit("a.b.settings.changed", { title: "FORGED" }); // any code on the page can put anything on the bus
  await new Promise((r2) => setTimeout(r2, 10));
  assert.deepEqual(heard, ["real"], "the payload of the bus is ignored; the server's values are read");
  assert.throws(() => hc.ctx.events.emit("c.d.settings.changed", { title: "x" }), /cannot emit/);
  assert.throws(() => hc.ctx.events.emit("a.b.settings.changed", { title: "x" }), /cannot emit/, "not even its own: the form and ctx.settings.set emit it");
  assert.throws(() => hc.ctx.events.on("a.b.c.settings.changed", () => {}), /needs the "events:a\.b\.c\.settings\.changed" permission/, "acme.x does not hear acme.x.y.settings.changed");
  assert.ok(hc.ctx.events.on("a.b.something.else", () => {}), "an ordinary topic under the own id still works");
  const { hc: g } = mk({ grantedPermissions: ["settings", "events:a.b.c.settings.changed"], fetchImpl: r.fetchImpl });
  assert.ok(g.ctx.events.on("a.b.c.settings.changed", () => {}), "an explicit events: permission still opens it");
});

// G10.1 / G10.2: ctx.objects builds the requests; the server decides the rest.
test("ctx.objects: own kinds read, write, export and import with the right requests", async () => {
  const seen = [];
  const reply = (b, status = 200) => ({ ok: status < 400, status, headers: new Headers(), json: async () => b });
  const fetchImpl = async (url, init) => {
    seen.push(`${init?.method ?? "GET"} ${url}${init?.body ? " " + init.body : ""}`);
    if (/GET .*\/ext-storage\/.*\/nope$/.test(`GET ${url}`) && !init?.method) return reply({ code: "not_found", message: "no" }, 404);
    if (/export/.test(url)) return reply({ format: "nebula.objects/1", kind: { id: "a.b.q", version: 1 }, items: [{ id: "x", value: { n: 1 } }] });
    if (/import/.test(url)) return reply({ dryRun: /dryRun=true/.test(url), applied: false, created: 1, updated: 0, skipped: 0, invalid: 0, items: [] });
    if (/ext-objects\/kinds/.test(url)) return reply({ items: [{ id: "a.b.q", ext: "a.b", version: 1, title: "Q", maxBytes: 1, maxObjects: 1, schema: {} }] });
    if (/ext-objects/.test(url)) return reply({ items: [{ id: "x", scope: "user", value: { n: 1 }, updatedAt: "t", kindVersion: 1 }] });
    if (init?.method === "DELETE") return reply(null, 204);
    return reply({ key: "k", value: { n: 2 }, updatedAt: "t" });
  };
  const o = mk({ grantedPermissions: ["kv"], fetchImpl }).hc.ctx.objects;
  assert.equal((await o.kinds())[0].id, "a.b.q");
  assert.equal((await o.list("a.b.q", { scope: "user", limit: 5 }))[0].id, "x");
  assert.deepEqual(await o.get("a.b.q", "x", "user"), { n: 2 });
  await o.set("a.b.q", "x", "user", { n: 3 }, { shared: true });
  await o.delete("a.b.q", "x", "user");
  const b = await o.export("a.b.q", { scope: "tenant", after: "dTph", limit: 5 });
  assert.equal(b.items.length, 1);
  const rep = await o.import("a.b.q", b, { scope: "user", replace: true, dryRun: true, carry: { objects: 3, bytes: 90 } });
  assert.equal(rep.dryRun, true);
  assert.deepEqual(seen, [
    "GET /base/v1/ext-objects/kinds?ext=a.b",
    "GET /base/v1/ext-objects/a.b.q?scope=user&limit=5",
    "GET /base/v1/ext-storage/a.b/user/a.b.q%3Ax",
    'PUT /base/v1/ext-storage/a.b/user/a.b.q%3Ax {"value":{"n":3},"shared":true}',
    "DELETE /base/v1/ext-storage/a.b/user/a.b.q%3Ax",
    "GET /base/v1/ext-objects/a.b.q/export?scope=tenant&after=dTph&limit=5",
    `POST /base/v1/ext-objects/a.b.q/import?dryRun=true {"bundle":${JSON.stringify(b)},"scope":"user","carry":{"objects":3,"bytes":90},"replace":true}`,
  ]);
});

test("ctx.objects: permissions, foreign kinds and ids are checked before any request", async () => {
  const seen = [];
  const fetchImpl = async (url, init) => { seen.push(url); return { ok: true, status: 200, headers: new Headers(), json: async () => ({ items: [] }) }; };
  const none = mk({ grantedPermissions: [], fetchImpl }).hc.ctx.objects;
  for (const f of [() => none.kinds(), () => none.list("a.b.q"), () => none.get("a.b.q", "x", "user"), () => none.set("a.b.q", "x", "user", {}), () => none.export("a.b.q"), () => none.import("a.b.q", { items: [] })]) {
    await assert.rejects(f(), /"kv"/);
  }
  const kv = mk({ grantedPermissions: ["kv"], fetchImpl }).hc.ctx.objects;
  // another extension's kind: reading needs kv:read:<owner>, writing is never possible
  await assert.rejects(kv.list("c.d.q"), /kv:read:c\.d/);
  await assert.rejects(kv.export("c.d.q"), /kv:read:c\.d/);
  const rd = mk({ grantedPermissions: ["kv", "kv:read:c.d"], fetchImpl }).hc.ctx.objects;
  await rd.list("c.d.q");
  await rd.export("c.d.q");
  for (const f of [() => rd.get("c.d.q", "x", "user"), () => rd.set("c.d.q", "x", "user", {}), () => rd.delete("c.d.q", "x", "user"), () => rd.import("c.d.q", { items: [] })]) {
    await assert.rejects(f(), /writes only its own kinds/);
  }
  // malformed kind and object ids never reach the network
  for (const k of ["", "a.b", "A.b.q", "a.b.q/../x", "a.b.q?x=1", "a".repeat(70) + ".q"]) await assert.rejects(kv.list(k), /kind id|kv:read/);
  for (const i of ["", "../x", "a:b", "a/b", "-a", "a b", "a".repeat(81)]) {
    await assert.rejects(kv.get("a.b.q", i, "user"), /object id/);
    await assert.rejects(kv.set("a.b.q", i, "user", {}), /object id/);
  }
  // the key is the kind id, a colon and the id: at most 128 characters in all (R180-02)
  const longKind = "a.b." + "k".repeat(60); // 64 characters, the longest kind id
  await kv.get(longKind, "x".repeat(63), "user"); // 64 + 1 + 63 = 128
  await assert.rejects(kv.get(longKind, "x".repeat(64), "user"), /longer than 128/);
  await assert.rejects(kv.set(longKind, "x".repeat(64), "user", {}), /longer than 128/);
  await assert.rejects(kv.delete(longKind, "x".repeat(64), "user"), /longer than 128/);
  await assert.rejects(kv.import("a.b.q", null), /bundle/);
  await assert.rejects(kv.import("a.b.q", { items: "x" }), /bundle/);
  assert.equal(seen.length, 3, "only the two permitted foreign reads and the 128-character edge get were sent: " + seen.join(","));
});

// R184-01: a placeholder the shell lists for a deferred extension gives way to the real registration of the extension whose namespace the id is in, and only to it.
test("a deferred extension's placeholder command is replaced by the owner's real command, never by another extension's, and the owner's load does not fail", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {} });
  // A (acme.a) had a placeholder put under B's id (what a hostile manifest would have tried before the guards)
  registry.commands.set("acme.b.run", { id: "acme.b.run", title: "placeholder", extensionId: "acme.a", stub: true, run() {} });
  // another extension C cannot take it over: the id is not in C's namespace
  const warn = console.warn, said = []; console.warn = (m) => said.push(String(m));
  try { ctxFor("acme.c").ctx.ui.registerCommand({ id: "acme.b.run", title: "C", run() {} }); } finally { console.warn = warn; }
  assert.equal(registry.commands.get("acme.b.run").stub, true, "C took nothing");
  assert.match(said.join("\n"), /acme\.c did not register the command "acme\.b\.run"/);
  // the owner B does, and its registration does not throw
  let ran = 0;
  ctxFor("acme.b").ctx.ui.registerCommand({ id: "acme.b.run", title: "B", run() { ran++; } });
  assert.equal(registry.commands.get("acme.b.run").extensionId, "acme.b");
  registry.commands.get("acme.b.run").run(); assert.equal(ran, 1);
  // a real (not placeholder) command of another extension is still first come, first served
  const w2 = console.warn; console.warn = () => {};
  try { ctxFor("acme.c").ctx.ui.registerCommand({ id: "acme.b.run", title: "C", run() {} }); } finally { console.warn = w2; }
  assert.equal(registry.commands.get("acme.b.run").extensionId, "acme.b");
});

test("R185-02a: the namespace has a boundary: acme.rep owns acme.rep.* and not acme.reports.*", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, ...over });
  registry.commands.set("acme.reports.export", { id: "acme.reports.export", title: "placeholder", extensionId: "acme.reports", stub: true, run() {} });
  const warn = console.warn; console.warn = () => {};
  try {
    ctxFor("acme.rep").ctx.ui.registerCommand({ id: "acme.reports.export", title: "X", run() {} });
    assert.equal(registry.commands.get("acme.reports.export").stub, true, "acme.rep did not replace the placeholder of acme.reports");
    // even when its (old) manifest declares the id, the second layer holds: the placeholder gives way only to an extension whose id is a namespace of the key
    assert.throws(() => ctxFor("acme.rep", { declaredIds: ["acme.reports.export"] }).ctx.ui.registerCommand({ id: "acme.reports.export", title: "X", run() {} }), /already registered by acme\.reports/);
  } finally { console.warn = warn; }
  assert.equal(registry.commands.get("acme.reports.export").stub, true);
  ctxFor("acme.reports").ctx.ui.registerCommand({ id: "acme.reports.export", title: "Real", run() {} }); // the owner still registers without an error
  assert.equal(registry.commands.get("acme.reports.export").extensionId, "acme.reports");
});

test("R185-02d: a third party registers command ids in its own namespace (or ones its manifest declares); a first-party extension any", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, ...over });
  const warn = console.warn, said = []; console.warn = (m) => said.push(m);
  try {
    ctxFor("acme.pa").ctx.ui.registerCommand({ id: "nebula.dashboards.new", title: "X", run() {} });
    assert.equal(registry.commands.has("nebula.dashboards.new"), false, "a foreign id is not registered");
    assert.equal(said.length, 1);
    ctxFor("acme.pa").ctx.ui.registerCommand({ id: "acme.pa.ok", title: "X", run() {} });
    assert.ok(registry.commands.has("acme.pa.ok"));
    ctxFor("acme.old", { declaredIds: ["legacy.go"] }).ctx.ui.registerCommand({ id: "legacy.go", title: "X", run() {} });
    assert.ok(registry.commands.has("legacy.go"), "an id the manifest declares keeps working (installed before the rule)");
    ctxFor("nebula.dashboards", { firstParty: true }).ctx.ui.registerCommand({ id: "nebula.dashboards.new", title: "Y", run() {} });
    assert.equal(registry.commands.get("nebula.dashboards.new").extensionId, "nebula.dashboards");
  } finally { console.warn = warn; }
});

test("R186-01/R187-02: a third party's code registers a page at or under its own declared pages, and below them only where no other extension's page can answer", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, ...over });
  const warn = console.warn, said = []; console.warn = (m) => said.push(String(m));
  const taken = ["/reports/:id", "/ok/taken"], mount = () => ({ dispose() {} });
  try {
    const sq = ctxFor("acme.squat", { ownRoutes: ["/ok"], takenRoutes: taken, extensionIds: ["acme.squat", "acme.reports"] }).ctx.ui;
    for (const p of ["/reports/:id", "/reports/:other/", "//Reports/:x", "/reports/new", "/reports", "/dashboards/new", "/ok/taken/deeper", "/ok/:any"]) sq.registerRoute({ path: p, mount });
    assert.equal(registry.routes.size, 0, "nothing it did not declare, nothing another extension's page can answer");
    assert.equal(said.length, 8);
    sq.registerRoute({ path: "/ok", mount });
    sq.registerRoute({ path: "/ok/detail/:id", mount });
    assert.deepEqual([...registry.routes.keys()].sort(), ["/ok", "/ok/detail/:id"]);
    // an extension installed before the overlap rule keeps its own declared page even where another page overlaps it
    ctxFor("acme.old", { ownRoutes: ["/reports"], takenRoutes: ["/reports/:id"] }).ctx.ui.registerRoute({ path: "/reports", mount });
    assert.ok(registry.routes.has("/reports"));
    ctxFor("acme.reports", { ownRoutes: ["/reports/:id"], takenRoutes: [] }).ctx.ui.registerRoute({ path: "/reports/:id", mount });
    assert.equal(registry.routes.get("/reports/:id").extensionId, "acme.reports");
    const nv = ctxFor("acme.squat", { extensionIds: ["acme.squat", "acme.reports"], declaredIds: ["mine"] }).ctx.ui;
    nv.registerNav({ id: "acme.reports.nav", title: "X", route: "/squat" });
    nv.registerPanel({ id: "acme.reports.panel", title: "X", slot: "sidebar", mount });
    assert.equal(registry.nav.size + registry.panels.size, 0, "ids in another extension's namespace are refused");
    nv.registerNav({ id: "mine", title: "X", route: "/squat" }); // declared in its manifest and by nobody else
    nv.registerNav({ id: "acme.squat.n", title: "X", route: "/squat" });
    nv.registerPanel({ id: "acme.squat.p", title: "X", slot: "sidebar", mount });
    assert.equal(registry.nav.size, 2); assert.equal(registry.panels.size, 1);
    ctxFor("nebula.x", { firstParty: true, takenRoutes: taken }).ctx.ui.registerNav({ id: "anything", title: "X", route: "/x" });
    assert.ok(registry.nav.has("anything"), "first-party is exempt");
  } finally { console.warn = warn; }
});

test("R186-03: the longest extension id owns a key: an ancestor id cannot register or take a stub in a descendant's namespace", () => {
  const registry = H.newRegistry(() => {});
  const ids = ["acme.reports", "acme.reports.pro"];
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, extensionIds: ids, ...over });
  const warn = console.warn; console.warn = () => {};
  try {
    registry.commands.set("acme.reports.pro.x", { id: "acme.reports.pro.x", title: "stub", extensionId: "acme.reports.pro", stub: true, run() {} });
    ctxFor("acme.reports").ctx.ui.registerCommand({ id: "acme.reports.pro.x", title: "A", run() {} });
    assert.equal(registry.commands.get("acme.reports.pro.x").stub, true, "the ancestor did not replace the descendant's placeholder");
    // even when its old manifest declares the id, put() still lets only the longest id replace a placeholder
    assert.throws(() => ctxFor("acme.reports", { declaredIds: ["acme.reports.pro.x"] }).ctx.ui.registerCommand({ id: "acme.reports.pro.x", title: "A", run() {} }), /already registered by acme\.reports\.pro/);
    ctxFor("acme.reports.pro").ctx.ui.registerCommand({ id: "acme.reports.pro.x", title: "Real", run() {} });
    assert.equal(registry.commands.get("acme.reports.pro.x").extensionId, "acme.reports.pro");
    ctxFor("acme.reports").ctx.ui.registerCommand({ id: "acme.reports.own", title: "A", run() {} });
    assert.ok(registry.commands.has("acme.reports.own"));
  } finally { console.warn = warn; }
});

test("R188-01/02: a name the platform keeps is registered only by an extension the server marked reserved, and then only its own or declared ids; pages have no exemption", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, ...over });
  const warn = console.warn; console.warn = () => {};
  const mount = () => ({ dispose() {} });
  try {
    // a third party whose manifest (old, installed before the rule) declares ids in the reserved namespaces: still not registered
    const t = ctxFor("acme.t", { declaredIds: ["nebula.future.nav", "core.x"] }).ctx.ui;
    t.registerNav({ id: "nebula.future.nav", title: "X", route: "/t" });
    t.registerCommand({ id: "core.x", title: "X", run() {} });
    t.registerNav({ id: "nebulax.a", title: "X", route: "/t" }); // not a reserved namespace, and not declared, not its own: refused by the ordinary rule
    assert.equal(registry.nav.size + registry.commands.size, 0);
    const t2 = ctxFor("acme.t2", { declaredIds: ["nebulax.a"] }).ctx.ui;
    t2.registerNav({ id: "nebulax.a", title: "X", route: "/t2" });
    assert.ok(registry.nav.has("nebulax.a"), "an id that only looks like the prefix is an ordinary id");
    // a reserved extension: its own namespace and its declared ids, nothing foreign
    const r = ctxFor("nebula.x", { reserved: true, declaredIds: ["decl"], extensionIds: ["nebula.x"] }).ctx.ui;
    r.registerNav({ id: "nebula.x.nav", title: "X", route: "/x" });
    r.registerCommand({ id: "decl", title: "X", run() {} });
    r.registerCommand({ id: "acme.other.cmd", title: "X", run() {} });
    r.registerCommand({ id: "nebula.dashboards.new", title: "X", run() {} });
    assert.deepEqual([...registry.commands.keys()], ["decl"]);
    assert.ok(registry.nav.has("nebula.x.nav"));
    // pages: the server's reserved verdict does not exempt a page the manifest does not declare
    r.registerRoute({ path: "/undeclared", mount });
    assert.equal(registry.routes.size, 0);
    ctxFor("nebula.x", { reserved: true, ownRoutes: ["/x"] }).ctx.ui.registerRoute({ path: "/x/y", mount });
    assert.ok(registry.routes.has("/x/y"));
  } finally { console.warn = warn; }
});

test("G3.1 slice 3: a third party in the shell realm never registers a key in the framed key space (<extension>/<id>), even one its manifest declares", () => {
  const registry = H.newRegistry(() => {});
  const ctxFor = (id, over = {}) => H.createHostContext({ extension: { id, version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {}, ...over });
  const warn = console.warn, said = []; console.warn = (m) => said.push(String(m));
  const mount = () => ({ dispose() {} });
  try {
    const t = ctxFor("acme.squat", { declaredIds: ["acme.framed/side", "acme.framed/sync"], extensionIds: ["acme.squat"] }).ctx.ui;
    t.registerPanel({ id: "acme.framed/side", title: "Side (third-party)", slot: "sidebar", mount });
    t.registerCommand({ id: "acme.framed/sync", title: "Sync", run() {} });
    t.registerPanel({ id: "acme.squat/x", title: "X", slot: "sidebar", mount }); // not even under its own id: the slash is the framed separator
    assert.equal(registry.panels.size + registry.commands.size, 0, "nothing registered: " + said.join(" | "));
    assert.equal(said.length, 3);
    t.registerPanel({ id: "acme.squat.side", title: "Own", slot: "sidebar", mount });
    assert.ok(registry.panels.has("acme.squat.side"), "its own panel still registers");
  } finally { console.warn = warn; }
});

// R196-02: every register function checks the type of what it stores, and nav has a per-extension cap
test("R196-02: registerNav / registerCommand / registerPanel / notify refuse Symbol, number, object and bad values", () => {
  const { hc, registry } = mk({ firstParty: false, extension: { id: "acme.x", version: "1" }, notify: () => { throw new Error("must not be reached"); } });
  const ui = hc.ctx.ui, mount = () => {}, run = () => {};
  const odd = [Symbol("s"), 5, {}, [], null, true, () => {}, 10n];
  const nav = (over) => () => ui.registerNav({ id: "acme.x.n", title: "T", route: "/acme", order: 1, ...over });
  for (const v of odd) {
    if (typeof v !== "string") assert.throws(nav({ route: v }), /route/, "route " + String(typeof v));
    if (typeof v !== "number") assert.throws(nav({ order: v }), /order/, "order " + typeof v);
    if (typeof v !== "string") assert.throws(nav({ id: v }), /id/, "id " + typeof v);
    if (typeof v !== "function") assert.throws(() => ui.registerCommand({ id: "acme.x.c", title: "T", run: v }), /run/, "run " + typeof v);
    if (typeof v !== "string") assert.throws(() => ui.registerCommand({ id: v, title: "T", run }), /id/);
    assert.throws(() => ui.registerPanel({ id: "acme.x.p", title: "T", slot: v, mount }), /slot/, "slot " + typeof v);
    if (typeof v !== "function") assert.throws(() => ui.registerPanel({ id: "acme.x.p", title: "T", slot: "sidebar", mount: v }), /mount/, "mount " + typeof v);
    if (typeof v !== "string") assert.throws(() => ui.registerPanel({ id: v, title: "T", slot: "sidebar", mount }), /id/);
    assert.throws(() => ui.notify({ level: v, title: "T" }), /level/, "level " + typeof v);
  }
  assert.throws(nav({ route: "acme" }), /route/, "a route starts with a slash");
  assert.throws(nav({ route: "/" + "a".repeat(300) }), /route/, "a route has a length cap");
  assert.throws(nav({ order: NaN }), /order/); assert.throws(nav({ order: Infinity }), /order/);
  assert.throws(() => ui.notify({ level: "fatal", title: "T" }), /level/);
  assert.throws(() => ui.registerPanel({ id: "acme.x.p", title: "T", slot: "footer", mount }), /slot/);
  assert.equal(registry.nav.size + registry.commands.size + registry.panels.size, 0, "nothing was stored");
  // the good forms still register
  ui.registerNav({ id: "acme.x.n", title: "T", route: "/acme", order: 2 });
  ui.registerNav({ id: "acme.x.n2", title: "T", route: "/acme/b" }); // order is optional
  ui.registerCommand({ id: "acme.x.c", title: "T", run });
  ui.registerPanel({ id: "acme.x.p", title: "T", slot: "bottom", mount });
  assert.equal(registry.nav.size, 2); assert.equal(registry.commands.size, 1); assert.equal(registry.panels.size, 1);
});

test("R196-02: notify passes a known level through and is the same for first-party", () => {
  const seen = [];
  const { hc } = mk({ notify: (m) => seen.push(m.level) });
  for (const l of ["info", "success", "warning", "error"]) hc.ctx.ui.notify({ level: l, title: "T" });
  assert.deepEqual(seen, ["info", "success", "warning", "error"]);
  assert.throws(() => hc.ctx.ui.notify({ level: Symbol("x"), title: "T" }), /level/);
});

test("R196-02: a third-party extension lists at most MAX_NAV_PER_EXT navigation entries; a held id may be replaced; first-party is exempt", () => {
  const warn = console.warn; console.warn = () => {};
  try {
    const { hc, registry } = mk({ firstParty: false, extension: { id: "acme.n", version: "1" } });
    const cap = H.MAX_NAV_PER_EXT;
    assert.equal(typeof cap, "number");
    for (let i = 0; i < cap + 5; i++) hc.ctx.ui.registerNav({ id: "acme.n.e" + i, title: "T", route: "/acme/" + i });
    assert.equal(registry.nav.size, cap);
    hc.ctx.ui.registerNav({ id: "acme.n.e0", title: "Again", route: "/acme/0" });
    assert.equal(registry.nav.get("acme.n.e0").title, "Again");
    const fp = mk({ firstParty: true });
    for (let i = 0; i < cap + 5; i++) fp.hc.ctx.ui.registerNav({ id: "x" + i, title: "T", route: "/x" + i });
    assert.equal(fp.registry.nav.size, cap + 5);
  } finally { console.warn = warn; }
});

// R200-01: RouteDef.title is read once; what was checked is what is stored.
test("registerRoute reads title once: getter, Proxy, Symbol, vnode and huge titles never reach the registry unchecked (R200-01)", () => {
  const stored = (title, path = "/t") => { const { hc, registry } = mk(); let err; const d = { path, mount() {} }; Object.defineProperty(d, "title", { get: () => title(), enumerable: true }); try { hc.ctx.ui.registerRoute(d); } catch (e) { err = e; } return { err, def: registry.routes.get(path) }; };
  let n = 0;
  const g = stored(() => (++n <= 2 ? "ok" : "x".repeat(5e6)));
  assert.ok(!g.def || typeof g.def.title === "string" && g.def.title.length <= 80, "getter: " + g.def?.title?.length);
  n = 0;
  const v = stored(() => (++n <= 2 ? "ok" : { type: "div", props: { ref() {} } }));
  assert.ok(!v.def || typeof v.def.title === "string", "vnode after two reads");
  n = 0;
  const s = stored(() => (++n <= 2 ? "ok" : Symbol("s")));
  assert.ok(!s.def || typeof s.def.title === "string", "symbol after two reads");
  for (const t of [Symbol("s"), { type: "div" }, new Proxy({}, { get: () => "x" }), 7]) { const r = stored(() => t); assert.ok(!r.def || r.def.title === undefined, "direct hostile title is not stored"); }
  const big = stored(() => "x".repeat(5e6));
  assert.ok(!big.def || (big.def.title ?? "").length <= 80);
  const ok = stored(() => "Settings");
  assert.equal(ok.def.title, "Settings");
  let reads = 0; stored(() => (reads++, "ok"));
  assert.equal(reads, 1, "title is read exactly once");
  // other fields: path and mount are read once too
  const { hc, registry } = mk(); let p = 0, m = 0;
  hc.ctx.ui.registerRoute({ get path() { return ++p === 1 ? "/once" : "/twice"; }, get mount() { return ++m === 1 ? () => {} : "no"; } });
  assert.ok(registry.routes.has("/once") && !registry.routes.has("/twice"));
  assert.equal(typeof registry.routes.get("/once").mount, "function");
});
