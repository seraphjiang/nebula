// R126-02: every extension that turns a failed ctx.api.fetch response into an error does it with failedRequest (_shared/src/plain.ts), so the error carries the
// status and the Retry-After wait, and a rate refusal (429) reads the same plain sentence and counts down on Try again everywhere. A source scan: a new hand-rolled
// `new Error(... request failed (${r.status}) ...)` or `Object.assign(new Error(` on a response fails here.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const walk = (d) => readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? (n === "node_modules" || n === "dist" ? [] : walk(p)) : /\.tsx?$/.test(n) ? [p] : []; });
const dirs = [...readdirSync(join(root, "extensions")).map((e) => join(root, "extensions", e, "web/src")), join(root, "extensions/_shared/src"), join(root, "shell/views")]
  .filter((d) => { try { return statSync(d).isDirectory(); } catch { return false; } });
const files = dirs.flatMap((d) => walk(d).map((f) => ({ f: f.replace(root + "/", ""), src: readFileSync(f, "utf8") })));
// the developer tools show the raw path, status and code on purpose (they are for people who read API errors); plain.ts is where failedRequest itself is made
const EXEMPT = ["extensions/devtools/", "extensions/_shared/src/plain.ts"];

const FIXED_NODE = (n) => ts.isStringLiteralLike(n) || (ts.isParenthesizedExpression(n) && FIXED_NODE(n.expression)); // a fixed sentence: no variable in it (a template with no substitution is a string literal)
const CLIENT_PROPS = new Set(["fetch", "fetchApi", "http"]);
/** R139-01: a parsed scan, not a pattern. In a file that makes a request (fetch, ctx.api.fetch, fetchApi, deps.http, or an alias of one of them), every error built from the
 * response (any `new XError(...)`, `Object.assign(new Error(...), ...)`, `Promise.reject(...)`) must go through failedRequest, whatever the payload is called and however the ok test reads. */
export function scan(f, src) {
  if (EXEMPT.some((x) => f.includes(x))) return [];
  const sf = ts.createSourceFile(f, src, ts.ScriptTarget.Latest, true, f.endsWith("x") ? ts.ScriptKind.TSX : ts.ScriptKind.TS);
  const clients = new Set(["fetch", "fetchApi"]); // names that are a request function
  const calleeName = (e) => (ts.isIdentifier(e) ? e.text : ts.isPropertyAccessExpression(e) ? e.name.text : ts.isNonNullExpression(e) ? calleeName(e.expression) : ts.isParenthesizedExpression(e) ? calleeName(e.expression) : "");
  const isClientRef = (e) => (e ? CLIENT_PROPS.has(calleeName(e)) || (ts.isIdentifier(e) && clients.has(e.text)) || (ts.isCallExpression(e) && ts.isPropertyAccessExpression(e.expression) && e.expression.name.text === "bind" && isClientRef(e.expression.expression)) : false);
  const all = []; const visit = (n) => { all.push(n); ts.forEachChild(n, visit); }; visit(sf);
  // aliases: const go = ctx.api.fetch; const { fetch: go } = ctx.api; let go; go = fetch
  for (let pass = 0; pass < 3; pass++) for (const n of all) {
    if (ts.isVariableDeclaration(n) && n.initializer && isClientRef(n.initializer) && ts.isIdentifier(n.name)) clients.add(n.name.text);
    if (ts.isVariableDeclaration(n) && ts.isObjectBindingPattern(n.name) && n.initializer) for (const el of n.name.elements) if (CLIENT_PROPS.has((el.propertyName ?? el.name).text) && ts.isIdentifier(el.name)) clients.add(el.name.text);
    if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isIdentifier(n.left) && isClientRef(n.right)) clients.add(n.left.text);
  }
  const isFn = (n) => ts.isArrowFunction(n) || ts.isFunctionExpression(n) || ts.isFunctionDeclaration(n) || ts.isMethodDeclaration(n) || ts.isConstructorDeclaration(n) || ts.isGetAccessor(n) || ts.isSetAccessor(n);
  const scopeOf = (n) => { for (let p = n.parent; p; p = p.parent) if (isFn(p) || ts.isSourceFile(p)) return p; return sf; };
  // R140-03: a function imported from another module may hand back a Response: its result counts as one when the file reads it like a Response (.ok, .status, .headers, .json(), .text())
  const imported = new Set(); for (const n of all) if (ts.isImportDeclaration(n) && !n.importClause?.isTypeOnly) { const c = n.importClause; if (c?.name) imported.add(c.name.text); if (c?.namedBindings && ts.isNamedImports(c.namedBindings)) for (const e of c.namedBindings.elements) if (!e.isTypeOnly) imported.add(e.name.text); }
  const RESP_MEMBER = /^(ok|status|statusText|headers)$/;
  const readLikeResponse = (id, scope) => all.some((x) => ts.isPropertyAccessExpression(x) && ts.isIdentifier(x.expression) && x.expression.text === id && (RESP_MEMBER.test(x.name.text) || (/^(json|text)$/.test(x.name.text) && ts.isCallExpression(x.parent) && x.parent.expression === x)) && scopeOf(x) === scope);
  const importedCall = (e) => { while (e && (ts.isAwaitExpression(e) || ts.isParenthesizedExpression(e))) e = e.expression; return !!e && ts.isCallExpression(e) && ts.isIdentifier(e.expression) && imported.has(e.expression.text); };
  // R141-02: a function of this file that hands back a request (`const get = (p) => ctx.api.fetch(p)`, `async function get() { return fetchApi(...) }`, or another such function) is a request itself
  const wrappers = new Set();
  const bare = (e) => { while (e && (ts.isAwaitExpression(e) || ts.isParenthesizedExpression(e))) e = e.expression; return e; };
  const isRequestCall = (n) => ts.isCallExpression(n) && (isClientRef(n.expression) || (ts.isIdentifier(n.expression) && wrappers.has(n.expression.text)));
  for (let pass = 0; pass < 3; pass++) for (const n of all) {
    const fn = ts.isFunctionDeclaration(n) ? n : ts.isVariableDeclaration(n) && n.initializer && (ts.isArrowFunction(n.initializer) || ts.isFunctionExpression(n.initializer)) ? n.initializer : null;
    const name = ts.isFunctionDeclaration(n) ? n.name?.text : ts.isVariableDeclaration(n) && ts.isIdentifier(n.name) ? n.name.text : "";
    if (!fn || !name || !fn.body) continue;
    const rets = ts.isBlock(fn.body) ? all.filter((x) => ts.isReturnStatement(x) && x.expression && scopeOf(x) === fn).map((x) => x.expression) : [fn.body];
    if (rets.some((e) => isRequestCall(bare(e)))) wrappers.add(name);
  }
  const typedResponse = (t) => !!t && /\bResponse\b/.test(t.getText(sf));
  const wrapped = all.some((n) => ts.isVariableDeclaration(n) && n.initializer && ts.isIdentifier(n.name) && importedCall(n.initializer) && readLikeResponse(n.name.text, scopeOf(n)));
  if (!wrapped && !all.some((n) => isRequestCall(n) || (ts.isParameter(n) && typedResponse(n.type)))) return [];
  // what came from a response: the result of a request, its json()/text(), a Response parameter, the parameter of a .then callback on such a value
  const tainted = new Map(); // name -> the functions (or the file) it is a response value in: names are per function, so a loop variable elsewhere is not a response
  const taint = (name, scope) => { if (!tainted.has(name)) tainted.set(name, new Set()); tainted.get(name).add(scope); };
  const isTainted = (id) => { const sc = tainted.get(id.text); if (!sc) return false; for (let p = id.parent; p; p = p.parent) { if (ts.isCatchClause(p) && p.variableDeclaration && ts.isIdentifier(p.variableDeclaration.name) && p.variableDeclaration.name.text === id.text) return false; if (sc.has(p)) return true; } return false; }; // a caught error is not a response
  const mentions = (n) => { let hit = false; const v = (x) => { if (hit) return; if (isRequestCall(x) || (ts.isIdentifier(x) && isTainted(x))) hit = true; else if (!isFn(x)) ts.forEachChild(x, v); }; v(n); return hit; };
  const bind = (name, scope) => { if (ts.isIdentifier(name)) taint(name.text, scope); else for (const el of name.elements) if (ts.isBindingElement(el)) bind(el.name, scope); };
  for (let pass = 0; pass < 4; pass++) for (const n of all) {
    if (ts.isVariableDeclaration(n) && ((n.initializer && mentions(n.initializer)) || typedResponse(n.type))) bind(n.name, scopeOf(n));
    if (ts.isVariableDeclaration(n) && n.initializer && ts.isIdentifier(n.name) && importedCall(n.initializer) && readLikeResponse(n.name.text, scopeOf(n))) taint(n.name.text, scopeOf(n));
    if (ts.isParameter(n) && typedResponse(n.type)) bind(n.name, scopeOf(n));
    if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isIdentifier(n.left) && mentions(n.right)) taint(n.left.text, scopeOf(n));
    if (ts.isCallExpression(n) && ts.isPropertyAccessExpression(n.expression) && /^(then|catch|finally)$/.test(n.expression.name.text) && mentions(n.expression.expression))
      for (const a of n.arguments) if (ts.isArrowFunction(a) || ts.isFunctionExpression(a)) for (const p of a.parameters) bind(p.name, a);
  }
  const helper = /\b(?:failedRequest|retryAfterSeconds|waitOf)\(/.test(src);
  const out = []; const say = (n, what) => out.push(`${f}:${ts.getLineAndCharacterOfPosition(sf, n.getStart(sf)).line + 1}: ${what}`);
  // the failure itself: the response, its status or headers, its body read as text or json, or the server's message, hint, code or error on a response value
  const fromFailure = (n) => { let hit = false; const v = (x) => { if (hit) return; if (ts.isIdentifier(x) && isTainted(x) && x.parent && !ts.isPropertyAccessExpression(x.parent)) hit = true; else if (isRequestCall(x)) hit = true;
    else if (ts.isPropertyAccessExpression(x) && ((/^(status|statusText|ok|headers|text|json)$/.test(x.name.text) && mentions(x.expression)) || (/^(message|hint|code|error)$/.test(x.name.text) && mentions(x.expression)))) hit = true; else if (!isFn(x) || x === n) ts.forEachChild(x, v); }; v(n); return hit; };
  const madeError = (e) => ts.isIdentifier(e) && all.some((d) => ts.isVariableDeclaration(d) && ts.isIdentifier(d.name) && d.name.text === e.text && !!d.initializer && (isErrNew(d.initializer) || /\bfailedRequest\(/.test(d.initializer.getText(sf)))); // a stored error is judged where it is built
  const isErrNew = (n) => ts.isNewExpression(n) && ts.isIdentifier(n.expression) && /(?:Error|^DOMException)$/.test(n.expression.text);
  const caught = (n) => { for (let p = n.parent; p; p = p.parent) if (ts.isCatchClause(p) && p.variableDeclaration && ts.isIdentifier(p.variableDeclaration.name)) return p.variableDeclaration.name.text; return ""; };
  for (const n of all) {
    if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken && ts.isPropertyAccessExpression(n.left) && /^(status|hint|code|retryAfter|details|message)$/.test(n.left.name.text) && fromFailure(n.right)) say(n, `a response is put on an error by hand: ${n.left.getText(sf)} = ${n.right.getText(sf).slice(0, 40)}`);
    if (isErrNew(n)) {
      const c = caught(n); // a caught error rewrapped: the new error drops the status and the wait
      if (c && !n.arguments?.every(FIXED_NODE) && (n.arguments ?? []).some((a) => { let hit = false; const v = (x) => { if (hit) return; if (ts.isPropertyAccessExpression(x) && ts.isIdentifier(x.expression) && x.expression.text === c && /^(message|hint|status|code|retryAfter)$/.test(x.name.text)) hit = true; else ts.forEachChild(x, v); }; v(a); return hit; })) { say(n, `a caught error is rewrapped without its status and wait: new ${n.expression.text}(...)`); continue; }
    }
    if (isErrNew(n)) {
      const args = n.arguments ?? [];
      if (args.every(FIXED_NODE) || !args.some(fromFailure)) continue; // a fixed sentence, or nothing of the failure itself (a value read from a good answer may be named in a message)
      if (n.expression.text === "ApiError" && helper) continue; // the shell's own error type, which carries the wait itself
      say(n, `an error built from a response by hand: new ${n.expression.text}(${args.map((a) => a.getText(sf)).join(", ").slice(0, 60)})`);
    } else if (ts.isThrowStatement(n) && n.expression && !isErrNew(n.expression) && !madeError(n.expression) && !/\bfailedRequest\(/.test(n.expression.getText(sf)) && fromFailure(n.expression)) {
      say(n, `a response is thrown by hand: throw ${n.expression.getText(sf).slice(0, 50)}`);
    } else if (ts.isCallExpression(n) && ts.isPropertyAccessExpression(n.expression)) {
      const o = calleeName(n.expression.expression), m = n.expression.name.text;
      if (o === "Object" && m === "assign" && n.arguments.length > 1 && !(ts.isCallExpression(n.arguments[0]) && calleeName(n.arguments[0].expression) === "failedRequest") && n.arguments.slice(1).some(mentions)) say(n, "Object.assign puts a response on an error by hand");
      if (o === "Promise" && m === "reject" && n.arguments.some(mentions)) say(n, "Promise.reject throws a response body");
    }
  }
  return out;
}

test("no extension builds an error from a failed response by hand", () => {
  assert.deepEqual(files.flatMap(({ f, src }) => scan(f, src)), []);
});

test("the scan catches the ways round it: another variable name, the throw on the next line, Object.assign(new Error(...), {...})", () => {
  const bypassA = 'export async function a(ctx) {\n  const resp = await ctx.api.fetch("/v1/x");\n  const j = await resp.json();\n  if (!resp.ok) {\n    throw new Error(j.message ?? "failed " + resp.status);\n  }\n  return j;\n}\n';
  const bypassB = 'export async function b(ctx) {\n  const r = await ctx.api.fetch("/v1/x");\n  const j = await r.json();\n  if (!r.ok) {\n    throw Object.assign(new Error(j.message), { hint: j.hint, status: r.status });\n  }\n  return j;\n}\n';
  const bypassC = 'export async function c(ctx) {\n  const r = await ctx.api.fetch("/v1/x");\n  if (!r.ok) throw new Error(`HTTP ${r.status}`);\n}\n';
  const bypassD = 'async function d(ctx) { const r = await ctx.api.fetch("/v1/x"); const j = await r.json(); const msg = new Error(`${j.message} (${r.status})`); return msg; }\n';
  for (const [name, src] of [["a.ts", bypassA], ["b.ts", bypassB], ["c.ts", bypassC], ["d.ts", bypassD]]) assert.ok(scan("extensions/zz/web/src/" + name, src).length > 0, name + " must fail the scan");
  // what stays allowed: failedRequest, a fixed sentence, a message that is not a response
  const fine = 'async function e(ctx) { const r = await ctx.api.fetch("/v1/x"); const j = await r.json(); if (!r.ok) throw failedRequest(r, j); if (!j) throw new Error("This page has nothing to show."); throw new Error(`unknown datasource ${j.id}`); }\n';
  assert.deepEqual(scan("extensions/zz/web/src/e.ts", fine), []);
  assert.deepEqual(scan("extensions/devtools/web/src/app.tsx", bypassA), [], "the developer tools are the one named exemption");
});

test("R139-01: the parsed scan catches every way round that pass 139 listed, and what the old patterns missed", () => {
  const head = (body) => `export async function z(ctx, deps) {\n  const r = await ctx.api.fetch("/v1/x");\n${body}\n}\n`;
  const bypasses = {
    "another payload name": head('  const payload = await r.json();\n  if (r.status >= 400) throw new Error(payload.message);'),
    "r.ok === false": head('  if (r.ok === false) throw new Error(String(await r.text()));'),
    "!(r.ok)": head('  if (!(r.ok)) throw new Error(String(await r.text()));'),
    "!r?.ok": head('  if (!r?.ok) throw new Error(String(await r.text()));'),
    "a fixed sentence with the response on it": head('  const j = await r.json();\n  if (!r.ok) throw Object.assign(new Error("Could not load."), { status: r.status, hint: j.hint, code: j.code });'),
    "a custom error class": head('  const j = await r.json();\n  if (!r.ok) throw new HttpError(r.status, j.message);'),
    "Promise.reject of the body": head('  if (!r.ok) return Promise.reject(await r.json());'),
    "a message built in a variable first": head('  const j = await r.json();\n  const msg = j.message ?? "x";\n  if (!r.ok) throw new Error(msg);'),
    "a .then callback": 'export function t(ctx) { return ctx.api.fetch("/v1/x").then(async (q) => { const b = await q.json(); if (!q.ok) throw new Error(b.message); return b; }); }\n',
    "an alias of ctx.api.fetch": 'export async function a(ctx) { const go = ctx.api.fetch; const q = await go("/v1/x"); if (!q.ok) throw new Error(`HTTP ${q.status}`); }\n',
    "a destructured alias": 'export async function a(ctx) { const { fetch: go } = ctx.api; const q = await go("/v1/x"); if (!q.ok) throw new Error(`HTTP ${q.status}`); }\n',
    "deps.http": 'export async function h(deps) { const q = await deps.http("/v1/x"); if (!q.ok) throw new Error(await q.text()); }\n',
    "a Response parameter": 'export async function p(q: Response) { if (!q.ok) throw new Error(`HTTP ${q.status}`); }\n',
    "throw await r.json()": head('  if (!r.ok) throw await r.json();'),
    "throw r": head('  if (!r.ok) throw r;'),
    "a thrown object literal": head('  const j = await r.json();\n  if (!r.ok) throw { status: r.status, message: j.message, hint: j.hint };'),
    "Object.assign({}, ...)": head('  const j = await r.json();\n  if (!r.ok) throw Object.assign({}, { message: j.message, status: r.status });'),
    "new DOMException": head('  if (!r.ok) throw new DOMException(await r.text());'),
    "a Response from an imported wrapper": 'import { get } from "./http";\nexport async function w() { const r = await get("/v1/x"); if (!r.ok) throw new Error(`HTTP ${r.status}`); }\n',
    "a stored error mutated by hand": head('  const j = await r.json();\n  const e = new Error("Could not load.");\n  e.status = r.status; e.hint = j.hint; e.code = j.code;\n  if (!r.ok) throw e;'),
    "Object.assign onto a stored error": head('  const j = await r.json();\n  const e = new Error("Could not load.");\n  if (!r.ok) throw Object.assign(e, { hint: j.hint, status: r.status });'),
    "a caught error rewrapped": head('  try { await r.json(); } catch (e) { throw new Error(e.message + " " + e.hint + " " + e.status); }'),
    "a same-file wrapper (arrow)": 'const get = (p) => ctx.api.fetch(p);\nexport async function w() { const r = await get("/x"); const j = await r.json(); if (!r.ok) throw new Error(j.message); }\n',
    "a same-file wrapper (declared, nested)": 'async function raw(ctx, p) { return ctx.api.fetch(p); }\nasync function get(ctx, p) { return await raw(ctx, p); }\nexport async function w(ctx) { const r = await get(ctx, "/x"); const j = await r.json(); if (!r.ok) throw new Error(j.message); }\n',
    "a view client": 'export async function v(f) { const res = await fetch("/v1/x"); const e = await res.json(); if (!res.ok) throw new ApiError(res.status, e.code, e.message); }\n',
  };
  for (const [name, src] of Object.entries(bypasses)) assert.ok(scan("shell/views/zz.ts", src).length > 0, name + " must fail the scan");
  // allowed: a helper, a fixed sentence, a value read from a good answer, a class that carries the wait itself
  const fine = {
    helper: head('  if (!r.ok) throw failedRequest(r, await r.json());'),
    fixed: head('  if (!r.ok) throw new Error("Could not load.");'),
    "a value of a good answer": head('  const j = await r.json();\n  if (!j.id) throw new Error(`unknown datasource ${j.id}`);'),
    "ApiError with the wait": 'const waitOf = (v) => 0;\nexport async function v(f) { const res = await fetch("/v1/x"); const e = await res.json(); if (!res.ok) throw new ApiError(res.status, e.code, e.message, e.hint, waitOf(res.headers.get("Retry-After"))); }\n',
    "a caught error rethrown": head('  try { await r.json(); } catch (e) { throw e; }'),
    "the helper error extended": head('  const j = await r.json();\n  if (!r.ok) throw Object.assign(failedRequest(r, j), { details: j.details });'),
    "an imported helper used on data": 'import { plain } from "./model";\nexport async function w(e) { const p = plain(e); throw { ...p, text: p.text + "." }; }\n',
    "a caught error rethrown unchanged": head('  try { await r.json(); } catch (e) { throw e; }'),
    "a caught error given a fixed sentence": head('  try { await r.json(); } catch (e) { throw new Error("Could not read the answer."); }'),
    "a wrapper whose result is data": 'const get = async (p) => (await ctx.api.fetch(p)).json();\nexport async function w() { const d = await get("/x"); if (!d.id) throw new Error(`unknown ${d.id}`); }\n',
    "no request in the file": 'export const m = (j) => { if (!j.ok) throw new Error(j.message); };\n',
  };
  for (const [name, src] of Object.entries(fine)) assert.deepEqual(scan("shell/views/zz.ts", src), [], name);
  assert.ok(files.some(({ f }) => f === "shell/views/api.ts"), "shell/views is in the scanned set");
});

test("every extension that reads a failed response goes through failedRequest or carries the wait itself", () => {
  // the request clients named here are the ones that must use the helper; a client that is added later is caught by the scan above
  const clients = files.filter(({ f, src }) => /\.ok\b/.test(src) && /(?:api\.fetch|fetchApi)\(/.test(src) && !EXEMPT.some((x) => f.includes(x)) && /\bthrow\b/.test(src));
  const without = clients.filter(({ src }) => !/failedRequest\(|retryAfterSeconds\(/.test(src) && /new\s+(?:Api)?Error\s*\(/.test(afterAll(src)));
  assert.deepEqual(without.map((c) => c.f), []);
  function afterAll(src) { return [...src.matchAll(/!\s*\w+\.ok\b\s*\)?/g)].map((m) => afterNotOk(src, m.index + m[0].length)).join("\n"); }
});

test("the extensions that were moved onto the shared helpers use them", () => {
  const MOVED = ["access/web/src/store.ts", "access/web/src/approvals-model.ts", "access/web/src/notifications-model.ts", "alerting/web/src/store.ts", "center/web/src/store.ts", "jobs/web/src/store.ts",
    "workflows/web/src/store.ts", "migrate/web/src/store.ts", "sample-data/web/src/store.ts", "feedback/web/src/draft.ts", "feedback/web/src/inbox-store.ts"];
  for (const m of MOVED) assert.match(readFileSync(join(root, "extensions", m), "utf8"), /failedRequest\(r, /, m);
  assert.match(readFileSync(join(root, "extensions/datasources/web/src/api.ts"), "utf8"), /retryAfterSeconds\(res\.headers/);
});

test("the sentence mapper of every moved extension answers a 429 with the shared sentence and the wait", async () => {
  const { build } = await import("esbuild");
  const { mkdtempSync } = await import("node:fs"); const { tmpdir } = await import("node:os"); const { pathToFileURL } = await import("node:url");
  const dir = mkdtempSync(join(tmpdir(), "failed-req-"));
  const load = async (entry, name) => { const outfile = join(dir, name + ".mjs"); await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] }); return import(pathToFileURL(outfile).href); };
  const P = await load("extensions/_shared/src/plain.ts", "plain");
  const res = { status: 429, headers: { get: (n) => (n === "Retry-After" ? "7" : null) } };
  const e = P.failedRequest(res, { message: "too many requests", code: "rate_limited" });
  assert.equal(e.status, 429); assert.equal(e.retryAfter, 7);
  const sentence = P.humanError(e).summary;
  const mappers = [["extensions/access/web/src/model.ts", "plainError"], ["extensions/access/web/src/approvals-model.ts", "said"], ["extensions/access/web/src/notifications-model.ts", "said"],
    ["extensions/alerting/web/src/model.ts", "said"], ["extensions/center/web/src/model.ts", "said"], ["extensions/jobs/web/src/model.ts", "said"], ["extensions/workflows/web/src/model.ts", "said"]];
  for (const [file, fn] of mappers) {
    const M = await load(file, file.replace(/\W/g, "_"));
    const out = M[fn](e);
    assert.equal(out.text, sentence, file); assert.equal(out.retryAfter, 7, file);
    assert.doesNotMatch(out.text, /\/v1\/|rate_limited|token/, file);
  }
  assert.equal(P.failureText(e).text, sentence); assert.equal(P.failureText(e).retryAfter, 7);
  assert.equal(P.failureText(new Error("plain words")).text, "plain words");
});

test("a hint is said once: failedRequest plus every sentence mapper never repeats the server's hint, and keeps the full stop", async () => {
  const { build } = await import("esbuild");
  const { mkdtempSync } = await import("node:fs"); const { tmpdir } = await import("node:os"); const { pathToFileURL } = await import("node:url");
  const dir = mkdtempSync(join(tmpdir(), "hint-once-"));
  const load = async (entry, name) => { const outfile = join(dir, name + ".mjs"); await build({ entryPoints: [join(root, entry)], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent", external: ["preact", "preact/*", "@nebula/*"] }); return import(pathToFileURL(outfile).href); };
  const P = await load("extensions/_shared/src/plain.ts", "plain2");
  const mappers = [["extensions/access/web/src/model.ts", "plainError"], ["extensions/access/web/src/approvals-model.ts", "said"], ["extensions/access/web/src/notifications-model.ts", "said"],
    ["extensions/alerting/web/src/model.ts", "said"], ["extensions/center/web/src/model.ts", "said"], ["extensions/jobs/web/src/model.ts", "said"], ["extensions/workflows/web/src/model.ts", "said"]];
  const HINT = "Check the spelling of the name.";
  for (const status of [400, 403, 404, 409, 422, 500]) {
    for (const message of ["That thing cannot be added", "That thing cannot be added."]) {
      const e = P.failedRequest({ status, headers: { get: () => null } }, { message, hint: HINT }, { rawCode: true });
      assert.equal(e.hint, HINT);
      for (const [file, fn] of mappers) {
        const M = await load(file, file.replace(/\W/g, "_") + "_h");
        const text = M[fn](e).text;
        assert.ok(text.split(HINT).length <= 2, `${file} ${status}: the hint is said once: ${text}`);
        // Access prints the server's own message and hint as the server sent them (its unit test pins "bad scope use read"): the stop belongs to the server there
        if (!file.endsWith("access/web/src/model.ts") && message.endsWith(".")) assert.doesNotMatch(text, /\.\.|[^.!?:]\s+Check the spelling/, `${file} ${status}: ${text}`);
      }
    }
  }
  // the hint is carried on the error (a page may show it beside the sentence) and a page that builds its own sentence reads message only
  assert.equal(P.failureText(P.failedRequest({ status: 500 }, { message: "It broke", hint: HINT })).text, "It broke");
});

test("R138-03: a failure without a message reads as it did before: Request failed (404).", async () => {
  const { build } = await import("esbuild");
  const { mkdtempSync } = await import("node:fs"); const { tmpdir } = await import("node:os"); const { pathToFileURL } = await import("node:url");
  const outfile = join(mkdtempSync(join(tmpdir(), "fr-")), "plain.mjs");
  await build({ entryPoints: [join(root, "extensions/_shared/src/plain.ts")], outfile, bundle: true, format: "esm", platform: "node", logLevel: "silent" });
  const P = await import(pathToFileURL(outfile).href);
  assert.equal(P.failedRequest({ status: 404 }).message, "Request failed (404).");
  assert.equal(P.failedRequest({ status: 502 }, {}).message, "Request failed (502).");
  assert.equal(P.failedRequest({ status: 404 }, { message: "No such thing." }).message, "No such thing.");
});
