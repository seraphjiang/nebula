// G5.1: the reading of manifest `activationEvents` and the route match (shell/ext/activation.ts). Anything odd loads at boot, as before.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";

const root = resolve(import.meta.dirname, "../..");
const out = mkdtempSync(join(tmpdir(), "activation-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
await build({ entryPoints: [join(root, "shell/ext/activation.ts")], outfile: join(out, "a.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const A = await import(pathToFileURL(join(out, "a.mjs")).href);

test("absent, empty, * or nothing usable loads at boot (old manifests keep working)", () => {
  for (const v of [undefined, null, [], "onRoute:/a", {}, ["*"], ["onRoute:/a", "*"], ["onTuesday:x"], ["onRoute:a"], ["onRoute:/a/../b"], ["onCommand:Bad Id"], [1], ["onRoute:/a", "nonsense"]]) {
    assert.equal(A.planOf(v).eager, true, JSON.stringify(v));
  }
  assert.equal(A.planOf(Array.from({ length: 17 }, (_, i) => "onCommand:c" + i)).eager, true, "too many");
});

test("known events become triggers", () => {
  const p = A.planOf(["onRoute:/reports", "onCommand:acme.export", "onDatasourceType:loki"]);
  assert.equal(p.eager, false);
  assert.deepEqual(p.triggers, [{ kind: "route", prefix: "/reports" }, { kind: "command", id: "acme.export" }, { kind: "datasource", type: "loki" }]);
});

test("an extension that provides extension points is always loaded at boot", () => {
  assert.equal(A.planOf(["onRoute:/reports"], true).eager, true);
});

test("a route prefix matches itself and what is under it, by whole segments", () => {
  assert.equal(A.routeMatches("/reports", "/reports"), true);
  assert.equal(A.routeMatches("/reports", "/reports/42"), true);
  assert.equal(A.routeMatches("/reports", "/reports/"), true);
  assert.equal(A.routeMatches("/reports", "/reports?x=1"), true);
  assert.equal(A.routeMatches("/reports", "/reports2"), false);
  assert.equal(A.routeMatches("/reports", "/"), false);
  assert.equal(A.routeMatches("/r/:id", "/r/7/edit"), true);
  assert.equal(A.routeMatches("/r/:id", "/r"), false);
});

test("R184-03: empty segments are dropped like the router does", () => {
  assert.equal(A.routeMatches("/reports", "//reports"), true);
  assert.equal(A.routeMatches("/reports", "/reports//x"), true);
  assert.equal(A.routeMatches("/reports//x", "/reports/x"), true);
  assert.equal(A.routeMatches("/reports", "//"), false);
  assert.equal(A.routeMatches("/r/:id", "/r//"), false);
});

test("R184-01: a deferred extension is listed only under a command it declares itself, in its own namespace, unless it is first-party", () => {
  assert.equal(A.mayStub("acme.a", false, "acme.a.run", ["acme.a.run"]), true);
  assert.equal(A.mayStub("acme.a", false, "acme.b.run", ["acme.b.run"]), false, "declared but not its own namespace");
  assert.equal(A.mayStub("acme.a", false, "acme.a.run", []), false, "in its namespace but not declared");
  assert.equal(A.mayStub("acme.a", false, "nebula.dashboards.new", []), false);
  assert.equal(A.mayStub("nebula.x", true, "dash.new", ["dash.new"]), true, "first-party may name its declared command");
  assert.equal(A.mayStub("nebula.x", true, "dash.new", []), false, "but not an undeclared one");
});

test("R185-01/02: the canonical route, namespace, plain-route and under rules give the answers of the shared table the Go side reads", () => {
  const T = JSON.parse(readFileSync(join(root, "core/server/manifest/testdata/surface-canon.json"), "utf8"));
  for (const [i, o] of T.canon) assert.equal(A.canonRoute(i), o, JSON.stringify(i));
  for (const [e, k, ok] of T.namespace) assert.equal(A.inNamespace(e, k), ok, e + " " + k);
  for (const [r, ok] of T.clean) assert.equal(A.routeClean(r), ok, r);
  for (const [r, b, ok] of T.under) assert.equal(A.routeUnder(A.canonRoute(r), A.canonRoute(b)), ok, r + " " + b);
  for (const [a, b, ok] of T.overlap) { assert.equal(A.routesOverlap(a, b), ok, a + " " + b); assert.equal(A.routesOverlap(b, a), ok, b + " " + a); }
  for (const [k, ids, o] of T.owner) assert.equal(A.ownerOf(k, ids), o, k);
});

test("R185-02a: mayStub uses the id and a dot, not a string prefix", () => {
  assert.equal(A.mayStub("acme.rep", false, "acme.reports.export", ["acme.reports.export"]), false);
  assert.equal(A.mayStub("acme.rep", false, "acme.rep.export", ["acme.rep.export"]), true);
  assert.equal(A.mayStub("acme.rep", false, "acme.rep", ["acme.rep"]), true);
});

test("R185-02c: an onRoute the extension's own pages do not cover is dropped; nothing left means load at boot; first party is exempt", () => {
  const plan = A.planOf(["onRoute:/dashboards", "onRoute:/reports/:k/y", "onCommand:acme.a.go"]);
  const t = A.tieRoutes(plan, ["/Reports/:id"], false);
  assert.deepEqual(t.dropped, ["/dashboards"]);
  assert.deepEqual(t.triggers.map((x) => x.kind + ":" + (x.prefix ?? x.id)), ["route:/reports/:k/y", "command:acme.a.go"]);
  assert.equal(t.eager, false);
  const only = A.tieRoutes(A.planOf(["onRoute:/dashboards"]), ["/reports"], false);
  assert.equal(only.eager, true);
  assert.equal(A.tieRoutes(A.planOf(["onRoute:/dashboards"]), [], true).eager, false);
});

test("R185-03: two commands that compute the same automation id both keep a listing, in either order, and the others keep their ids", async () => {
  await build({ entryPoints: [join(root, "shell/ext/autoid.ts")], outfile: join(out, "autoid.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  const I = await import(pathToFileURL(join(out, "autoid.mjs")).href);
  for (const pairs of [[["a.b", "c.d"], ["a.b.c", "d"], ["x.y", "x.y.go"]], [["x.y", "x.y.go"], ["a.b.c", "d"], ["a.b", "c.d"]]]) {
    const clash = I.autoClashes(pairs), ids = pairs.map(([e, c]) => I.autoId(e, c, clash));
    assert.equal(new Set(ids).size, 3, "three distinct ids: " + ids);
    assert.equal(I.autoId("x.y", "x.y.go", clash), "ext.x.y.x.y.go", "an id nobody else computes is unchanged");
    assert.ok(I.autoId("a.b", "c.d", clash).includes("/") && I.autoId("a.b.c", "d", clash).includes("/"));
  }
  assert.equal(I.autoClashes([["a.b", "c"], ["a.b", "c"]]).size, 0, "the same command twice is not a clash");
});

test("R187-04: the slug of an automation id is ASCII fold only and gives the answers of the shared table the Go side reads", async () => {
  await build({ entryPoints: [join(root, "shell/ext/autoid.ts")], outfile: join(out, "autoid2.mjs"), bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  const I = await import(pathToFileURL(join(out, "autoid2.mjs")).href);
  const T = JSON.parse(readFileSync(join(root, "core/server/manifest/testdata/surface-canon.json"), "utf8"));
  for (const [i, o] of T.slug) assert.equal(I.slug(i), o, JSON.stringify(i));
});

test("R187-01: an id that two manifests both declare is trusted for neither extension; first-party exempt elsewhere", () => {
  assert.deepEqual(A.exclusive(["home", "acme.a.x"], [["acme.b.y"], ["home"]]), ["acme.a.x"]);
  assert.deepEqual(A.exclusive(["home"], []), ["home"]);
});

test("R188-01: the reserved-namespace test gives the answers of the shared table the Go side reads", () => {
  const T = JSON.parse(readFileSync(join(root, "core/server/manifest/testdata/surface-canon.json"), "utf8"));
  for (const [id, ok] of T.reserved) assert.equal(A.reservedNamespace(id), ok, JSON.stringify(id));
});
