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
    fetchImpl: async (url, init) => ({ url, init }), ...over,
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
  hc.ctx.ui.registerNav({ id: "n", title: "N", route: "/a" });
  hc.ctx.ui.registerCommand({ id: "c", title: "C", run() {} });
  assert.equal(registry.routes.size + registry.nav.size + registry.commands.size, 3);
  hc.dispose(); hc.dispose();
  assert.equal(registry.routes.size + registry.nav.size + registry.commands.size, 0);
  assert.equal(hc.ctx.signal.aborted, true);
});

test("an extension cannot take over another extension's route", () => {
  const { hc, registry } = mk();
  hc.ctx.ui.registerRoute({ path: "/a", mount() {} });
  const other = H.createHostContext({ ...{ extension: { id: "c.d", version: "1" }, grantedPermissions: [], tenant: { id: "t" }, user: { id: "u", roles: [] }, basePath: "", headers: () => ({}), registry, bus: H.newBus(), navigate() {}, notify() {} } });
  assert.throws(() => other.ctx.ui.registerRoute({ path: "/a", mount() {} }), /already registered by a\.b/);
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
