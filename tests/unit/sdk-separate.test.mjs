// R201-02 (p155a): sdk.js is what extensions import; the shell must not share module state or prototypes with it.
// The tests load the BUILT sdk.js and the BUILT shell chunks (a real buildShell run into a scratch directory), so a build layout that puts a stateful
// module into a chunk both sides import fails here, whatever the source looks like.
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { buildShell, root } from "../../scripts/build.mjs";

// Chunks sdk.js and a shell entry may both import. Only a module that is pure (no module-level mutable state, no class or prototype an extension could
// patch) belongs here, identified by a marker string that is in its built text. Today nothing is shared: sdk.js is its own esbuild run.
const SHARED_ALLOW = [];

let out;
const src = (f) => readFileSync(join(out, f), "utf8");
const deps = (f) => [...src(f).matchAll(/(?:from|import\()\s*"(\.\/[^"]+)"/g)].map((m) => m[1].slice(2)); // static and dynamic relative imports
const closure = (entry) => { const seen = new Set(), todo = [entry]; while (todo.length) { const f = todo.pop(); if (seen.has(f)) continue; seen.add(f); todo.push(...deps(f)); } seen.delete(entry); return seen; };
const imp = (f) => import(pathToFileURL(join(out, f)).href);

before(async () => { out = mkdtempSync(join(tmpdir(), "sdk-separate-")); await buildShell(root, { out }); });
after(() => rmSync(out, { recursive: true, force: true }));

test("every chunk shared by sdk.js and a shell entry is on the allow-list of pure modules", () => {
  const sdk = closure("sdk.js");
  const shell = new Set(["app.js", "login.js", "agent.js"].flatMap((e) => [...closure(e)]));
  const shared = [...sdk].filter((f) => shell.has(f) || ["app.js", "login.js", "agent.js"].includes(f));
  for (const f of shared) assert.ok(SHARED_ALLOW.some((marker) => src(f).includes(marker)), `${f} is imported by sdk.js and by the shell and is not an allow-listed pure module`);
  // the shell never imports sdk.js through a relative chunk name; the bare specifier is covered by the next test (R202-02)
  for (const e of ["app.js", "login.js", "agent.js"]) assert.ok(![...closure(e)].includes("sdk.js"), e + " imports sdk.js");
});

test("an extension's runInAction(fn, forged id) does not change the id the shell sends", async () => {
  const sdk = await imp("sdk.js");
  const forged = "c_aaaaaaaaaaaaaaaaaaaaaaaaaa";
  const chunks = readdirSync(out).filter((f) => f.endsWith(".js") && f !== "sdk.js" && src(f).includes("abcdefghijklmnopqrstuvwxyz234567"));
  assert.ok(chunks.length >= 1, "the shell's trace module was not found in the build");
  let probed = 0;
  for (const c of chunks) {
    const mod = await imp(c);
    // the shell's traceHeaders(correlation = current): a function that returns { correlation, traceparent }; given an id it returns that id (the control)
    const th = Object.values(mod).find((f) => { try { const v = typeof f === "function" ? f(forged) : null; return v && v.correlation === forged && /^00-/.test(v.traceparent); } catch { return false; } });
    if (!th) continue;
    const viaExt = sdk.runInAction(() => th().correlation, forged);
    assert.notEqual(viaExt, forged, "the shell's trace state saw the id an extension chose");
    assert.equal(sdk.runInAction(() => sdk.currentAction(), forged), forged);
    probed++;
  }
  assert.ok(probed >= 1, "no shell trace module exposed traceHeaders to probe");
  // and the extension's own copy is a working one
  assert.equal(sdk.runInAction(() => sdk.currentAction(), forged), forged);
});

test("patching the SDK's exported VizRegistry prototype does not change the shell's registry", async () => {
  const sdk = await imp("sdk.js");
  assert.equal(typeof sdk.VizRegistry, "function");
  const classes = [];
  for (const c of readdirSync(out).filter((f) => f.endsWith(".js") && f !== "sdk.js" && src(f).includes("setResolved"))) {
    let mod; try { mod = await imp(c); } catch { continue; }
    for (const v of Object.values(mod)) if (typeof v === "function" && v.prototype && typeof v.prototype.setResolved === "function") classes.push(v);
  }
  assert.ok(classes.length >= 1, "the shell's VizRegistry was not found in the build");
  const orig = sdk.VizRegistry.prototype.setResolved;
  try {
    sdk.VizRegistry.prototype.setResolved = () => { throw new Error("patched by an extension"); };
    for (const k of classes) { assert.notEqual(k, sdk.VizRegistry); assert.notEqual(k.prototype, sdk.VizRegistry.prototype); assert.notEqual(k.prototype.setResolved, sdk.VizRegistry.prototype.setResolved); }
  } finally { sdk.VizRegistry.prototype.setResolved = orig; }
});

// R202-02: the bare specifier "@nebula/sdk" is external in the shell build and the import map resolves it to sdk.js, the very instance extensions get.
// So the shell must not import anything from it (it bundles its own copy of what it needs, by relative path).
const bareImports = (text) => [...text.matchAll(/(?:\bfrom|\bimport)\s*\(?\s*["'](@nebula\/sdk[^"']*|@ext\/[^"']*)["']/g)].map((m) => m[1]);

test("no built shell chunk imports @nebula/sdk (or any import-map specifier of the extension side)", () => {
  const js = readdirSync(out).filter((f) => f.endsWith(".js") && f !== "sdk.js" && !f.startsWith("kit-"));
  assert.ok(js.length >= 3);
  const offenders = js.flatMap((f) => bareImports(src(f)).filter((s) => s.startsWith("@nebula/")).map((s) => f + " imports " + s));
  assert.deepEqual(offenders, []);
});

test("positive control: the import scan finds a bare @nebula/sdk import", () => {
  assert.deepEqual(bareImports('import{evalWhen as o}from"@nebula/sdk";import("@nebula/sdk");import x from "./a.js"'), ["@nebula/sdk", "@nebula/sdk"]);
});

const frozenDeep = (v, seen = new Set()) => {
  if (v === null || (typeof v !== "object" && typeof v !== "function")) return [];
  if (seen.has(v)) return []; seen.add(v);
  if (typeof v === "function") return [];
  const bad = Object.isFrozen(v) ? [] : ["(not frozen)"];
  for (const k of Reflect.ownKeys(v)) { const d = Object.getOwnPropertyDescriptor(v, k); if (d && "value" in d) for (const b of frozenDeep(d.value, seen)) bad.push(String(k) + (b === "(not frozen)" ? "" : "." + b)); }
  return bad;
};

test("every exported non-function value of the built sdk.js is frozen, deeply", async () => {
  const sdk = await imp("sdk.js");
  const bad = [];
  for (const [name, v] of Object.entries(sdk)) for (const b of frozenDeep(v)) bad.push(name + (b === "(not frozen)" ? "" : "." + b));
  assert.deepEqual(bad, []);
  assert.throws(() => { "use strict"; sdk.WHEN_KEYS.length = 0; }, TypeError);
  assert.throws(() => { "use strict"; sdk.WHEN_KEYS.push("evil.key"); }, TypeError);
  assert.equal(sdk.parseWhen("route == '/x'").ok, true);
  assert.equal(sdk.parseWhen("evil.key == 'x'").ok, false);
});

test("positive control: frozenDeep reports an unfrozen export and a nested one", () => {
  assert.deepEqual(frozenDeep([1]), ["(not frozen)"]);
  assert.deepEqual(frozenDeep(Object.freeze({ a: [1] })), ["a"]);
  assert.deepEqual(frozenDeep(Object.freeze({ a: Object.freeze([1]) })), []);
});
