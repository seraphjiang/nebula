// X25.p39-1: every navigation entry, command and panel id a bundled extension registers from code must be one the host lets a non-first-party extension register:
// declared in the extension's manifest (contributes.nav, contributes.commands) or in its own namespace (its extension id + "."). Since R186 the SDK host
// refuses anything else unless the server says the extension is first-party, and the bundled apps (alerting, dashboards, metrics, trace, devtools, ...) are not
// (they do not set coreExtension), so an id outside the rule silently disappears on the hosted deployment. This test reads the code, so the next one cannot slip in.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync, readdirSync, existsSync, statSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const extRoot = join(root, "extensions");

const walk = (d) => readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? (n === "node_modules" ? [] : walk(p)) : [p]; });

/** The ids a source text registers: [{ kind, id, dynamic }]. The id must be the first property and a string literal (a template only counts by its literal start). */
export function registeredIds(src) {
  const out = [];
  for (const m of src.matchAll(/\bregister(Nav|Command|Panel)\(\s*([^)]{0,400})/g)) {
    const kind = m[1].toLowerCase(), rest = m[2];
    const lit = /^\{\s*id:\s*(?:"([^"]*)"|'([^']*)'|`([^`]*)`)/.exec(rest);
    if (!lit) { out.push({ kind, id: null, why: "the id is not the first property as a string literal: " + rest.slice(0, 60).replace(/\s+/g, " ") }); continue; }
    const id = lit[1] ?? lit[2] ?? lit[3];
    out.push({ kind, id, template: lit[3] !== undefined && lit[3].includes("${") });
  }
  return out;
}

/** The pages a source text registers: [{ path }] (path null when it is neither a string literal nor a const of the same file). R188-02: registerRoute is judged too. */
export function registeredRoutes(src) {
  const consts = Object.fromEntries([...src.matchAll(/\bconst\s+([A-Z_][A-Z0-9_]*)\s*=\s*(?:"([^"]*)"|'([^']*)')/g)].map((m) => [m[1], m[2] ?? m[3]]));
  const out = [];
  for (const m of src.matchAll(/\bregisterRoute\(\s*\{\s*path:\s*(?:"([^"]*)"|'([^']*)'|`([^`]*)`|([A-Za-z_]\w*))/g)) {
    const path = m[1] ?? m[2] ?? (m[3] !== undefined && !m[3].includes("${") ? m[3] : undefined) ?? consts[m[4]];
    out.push({ path: path ?? null });
  }
  return out;
}

const canonRoute = (r) => "/" + r.split("/").filter(Boolean).map((x) => (x.startsWith(":") && x.length > 1 ? ":" : x.toLowerCase())).join("/");

/** Whether the host lets a non-first-party extension register this page: at or under a page the manifest declares (contributes.nav[].route or contributes.routes). */
export function routeAllowed(path, manifest) {
  const c = manifest.contributes ?? {}, p = canonRoute(path);
  return [...(c.nav ?? []).map((n) => n?.route), ...(c.routes ?? [])].filter((r) => typeof r === "string").map(canonRoute).some((r) => p === r || p.startsWith(r + "/"));
}

/** Whether the host lets a non-first-party extension register this id. */
export function allowed(id, template, manifest) {
  const c = manifest.contributes ?? {};
  const declared = [...(c.nav ?? []), ...(c.commands ?? [])].map((x) => x?.id); // the schema has no contributes.panels and the host's declaredIdsOf reads nav and commands only (R188-04)
  if (!template && declared.includes(id)) return true;
  return id.startsWith(manifest.id + ".") && id.length > manifest.id.length + 1;
}

test("every id a bundled extension registers is declared in its manifest or in its own namespace", () => {
  const bad = [];
  let seen = 0;
  for (const dir of readdirSync(extRoot)) {
    const mf = join(extRoot, dir, "nebula.json"), src = join(extRoot, dir, "web/src");
    if (!existsSync(mf) || !existsSync(src)) continue;
    const manifest = JSON.parse(readFileSync(mf, "utf8"));
    for (const f of walk(src).filter((p) => /\.(ts|tsx)$/.test(p))) {
      for (const r of registeredIds(readFileSync(f, "utf8"))) {
        seen++;
        if (r.id === null) bad.push(`${dir}: ${r.kind} ${r.why}`);
        else if (!allowed(r.id, r.template, manifest)) bad.push(`${dir}: ${r.kind} id "${r.id}" is neither declared in the manifest contributes nor in the namespace "${manifest.id}."`);
      }
    }
  }
  assert.ok(seen >= 20, "the scan finds the registrations (it saw " + seen + ")");
  assert.deepEqual(bad, []);
});

test("every page a bundled extension registers is at or under a page its manifest declares (contributes.nav or contributes.routes)", () => {
  const bad = [];
  let seen = 0;
  for (const dir of readdirSync(extRoot)) {
    const mf = join(extRoot, dir, "nebula.json"), src = join(extRoot, dir, "web/src");
    if (!existsSync(mf) || !existsSync(src)) continue;
    const manifest = JSON.parse(readFileSync(mf, "utf8"));
    for (const f of walk(src).filter((p) => /\.(ts|tsx)$/.test(p))) {
      for (const r of registeredRoutes(readFileSync(f, "utf8"))) {
        seen++;
        if (r.path === null) bad.push(`${dir}: a registerRoute path that is not a string literal or a const`);
        else if (!routeAllowed(r.path, manifest)) bad.push(`${dir}: the page "${r.path}" is not at or under a declared page (contributes.nav route or contributes.routes)`);
      }
    }
  }
  assert.ok(seen >= 25, "the scan finds the pages (it saw " + seen + ")");
  assert.deepEqual(bad, []);
});

test("the reader and the rule: a declared id, a namespaced id and a foreign id", () => {
  const src = 'ctx.ui.registerNav({ id: "plain", title: "x" }); ctx.ui.registerCommand({ id: "a.b.open", run() {} }); ui.registerPanel(def); ctx.ui.registerNav({ id: `a.b.${n}` });';
  const ids = registeredIds(src);
  assert.deepEqual(ids.map((x) => [x.kind, x.id]), [["nav", "plain"], ["command", "a.b.open"], ["panel", null], ["nav", "a.b.${n}"]]);
  const m = { id: "a.b", contributes: { nav: [{ id: "declared" }] } };
  assert.equal(allowed("declared", false, m), true);
  assert.equal(allowed("a.b.open", false, m), true);
  assert.equal(allowed("a.b.", false, m), false, "the bare namespace is not an id");
  assert.equal(allowed("plain", false, m), false);
  assert.equal(allowed("a.bc.open", false, m), false, "a longer extension id is not this namespace");
  assert.equal(allowed("declared", true, m), false, "a template is judged by its namespace only");
});

test("R188-02: the route reader and rule: a literal, a const, a declared sub-page and a foreign page", () => {
  const src = 'const PAGE = "/settings/x"; ctx.ui.registerRoute({ path: "/a" }); ctx.ui.registerRoute({\n path: PAGE, mount }); registerRoute({ path: `/t/${n}` }); registerRoute({ path: dyn })';
  assert.deepEqual(registeredRoutes(src).map((r) => r.path), ["/a", "/settings/x", null, null]);
  const m = { contributes: { nav: [{ route: "/jobs" }], routes: ["/reports/:id/runs/:runId"] } };
  for (const [p, ok] of [["/jobs", true], ["/jobs/:id", true], ["/reports/:x/runs/:y", true], ["/reports/new", false], ["/jobs2", false], ["/", false]]) assert.equal(routeAllowed(p, m), ok, p);
});
