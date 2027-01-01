// R198: the navigation caps live in four places (SDK registration, manifest schema, Go constants, shell nav-safe). One table,
// core/server/manifest/testdata/nav-caps.json, is checked against each copy here (Go side: core/server/manifest/navcaps_shared_test.go).
// Also R198-02: usableNav de-duplicates by (extension, id) before it counts and clips.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync, mkdirSync, rmSync, readFileSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const T = JSON.parse(readFileSync(join(root, "core/server/manifest/testdata/nav-caps.json"), "utf8"));
mkdirSync(join(root, "dist"), { recursive: true });
const out = mkdtempSync(join(root, "dist/nav-caps-unit-"));
process.on("exit", () => rmSync(out, { recursive: true, force: true }));
const outfile = join(out, "nav-safe.mjs");
await build({ entryPoints: [join(root, "shell/nav-safe.ts")], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
const NS = await import(pathToFileURL(outfile).href);

test("R198 nav caps: shell, SDK registration and manifest schema agree with the shared table", () => {
  assert.equal(NS.NAV_MAX_PER_EXT, T.nav.maxEntries);
  assert.equal(NS.NAV_MAX_ID, T.nav.maxId);
  assert.equal(NS.NAV_MAX_TITLE, T.nav.maxTitle);
  assert.equal(NS.NAV_MAX_SECTION, T.nav.maxSection);
  assert.equal(NS.NAV_MAX_ROUTE, T.nav.maxRoute);
  const host = readFileSync(join(root, "packages/sdk/src/host.ts"), "utf8");
  const num = (re) => Number(re.exec(host)?.[1]);
  assert.equal(num(/export const MAX_NAV_PER_EXT = (\d+)/), T.registration.maxPerExt);
  assert.equal(num(/const ROUTE_MAX = (\d+)/), T.registration.maxRoute);
  assert.equal(num(/ID_MAX = (\d+)/), T.registration.maxId);
  assert.equal(num(/NAV_ID_MAX = (\d+)/), T.registration.maxNavId, "R199-01: registerNav holds the id to the same number as the manifest");
  assert.equal(T.registration.maxNavId, T.nav.maxId);
  assert.equal(num(/const TEXT_MAX = (\d+)/), T.registration.maxTitle);
  assert.equal(T.registration.maxPerExt, T.nav.maxEntries, "registration and manifest allow the same number of entries");
  const nav = JSON.parse(readFileSync(join(root, "schema/extension.manifest.schema.json"), "utf8")).properties.contributes.properties.nav;
  const p = nav.items.properties;
  assert.deepEqual([nav.maxItems, p.id.maxLength, p.title.maxLength, p.section.maxLength, p.route.maxLength],
    [T.nav.maxEntries, T.nav.maxId, T.nav.maxTitle, T.nav.maxSection, T.nav.maxRoute]);
});

test("R198 nav caps: usableNav keeps exactly what the table allows and refuses one more", () => {
  NS._resetReported();
  const mk = (n, o = {}) => Array.from({ length: n }, (_, i) => ({ id: "n" + i, title: "T", route: "/r" + i, ext: "a.b", ...o }));
  assert.equal(NS.usableNav(mk(T.nav.maxEntries), () => {}).length, T.nav.maxEntries);
  assert.equal(NS.usableNav(mk(T.nav.maxEntries + 1), () => {}).length, T.nav.maxEntries);
  assert.equal(NS.usableNav([{ id: "i".repeat(T.nav.maxId), title: "t", route: "/x", ext: "a.b" }], () => {}).length, 1);
  assert.equal(NS.usableNav([{ id: "i".repeat(T.nav.maxId + 1), title: "t", route: "/x", ext: "a.b" }], () => {}).length, 0);
  assert.equal(NS.usableNav([{ id: "x", title: "t", route: "/" + "r".repeat(T.nav.maxRoute - 1), ext: "a.b" }], () => {}).length, 1);
  assert.equal(NS.usableNav([{ id: "x", title: "t", route: "/" + "r".repeat(T.nav.maxRoute), ext: "a.b" }], () => {}).length, 0);
  const t = NS.usableNav([{ id: "x", title: "t".repeat(T.nav.maxTitle + 5), section: "s".repeat(T.nav.maxSection + 5), route: "/x", ext: "a.b" }], () => {})[0];
  assert.equal(t.title.length, T.nav.maxTitle);
  assert.equal(t.section.length, T.nav.maxSection);
});

test("R198-02 usableNav de-duplicates by (extension, id) before counting: 13 declared + 13 re-registered + 5 new shows 18", () => {
  NS._resetReported();
  const mk = (from, to, ext = "a.b") => Array.from({ length: to - from }, (_, i) => ({ id: "n" + (from + i), title: "T" + (from + i), route: "/r" + (from + i), ext }));
  const logs = [];
  const out = NS.usableNav([...mk(0, 13), ...mk(0, 13), ...mk(13, 18)], (m) => logs.push(m));
  assert.deepEqual(out.map((n) => n.id), [...mk(0, 18)].map((n) => n.id), "the first entry of a duplicated id is kept, the new ones are not lost");
  assert.equal(logs.length, 0);
  // 24 distinct entries declared and registered again: all 24
  assert.equal(NS.usableNav([...mk(0, 24), ...mk(0, 24)], () => {}).length, 24);
  // the same id under another extension is a different entry
  assert.equal(NS.usableNav([...mk(0, 2, "a.b"), ...mk(0, 2, "c.d")], () => {}).length, 4);
  // an invalid first entry does not hide a valid later one with the same id
  assert.equal(NS.usableNav([{ id: "n0", title: 5, route: "/x", ext: "a.b" }, ...mk(0, 1)], () => {}).length, 1);
});
