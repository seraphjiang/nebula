// G5.1: the reading of manifest `activationEvents` and the route match (shell/ext/activation.ts). Anything odd loads at boot, as before.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, rmSync } from "node:fs";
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
