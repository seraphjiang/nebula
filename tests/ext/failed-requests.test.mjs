// R126-02: every extension that turns a failed ctx.api.fetch response into an error does it with failedRequest (_shared/src/plain.ts), so the error carries the
// status and the Retry-After wait, and a rate refusal (429) reads the same plain sentence and counts down on Try again everywhere. A source scan: a new hand-rolled
// `new Error(... request failed (${r.status}) ...)` or `Object.assign(new Error(` on a response fails here.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const walk = (d) => readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? (n === "node_modules" || n === "dist" ? [] : walk(p)) : /\.tsx?$/.test(n) ? [p] : []; });
const dirs = [...readdirSync(join(root, "extensions")).map((e) => join(root, "extensions", e, "web/src")), join(root, "extensions/_shared/src")]
  .filter((d) => { try { return statSync(d).isDirectory(); } catch { return false; } });
const files = dirs.flatMap((d) => walk(d).map((f) => ({ f: f.replace(root + "/", ""), src: readFileSync(f, "utf8") })));
// the developer tools show the raw path, status and code on purpose (they are for people who read API errors); plain.ts is where failedRequest itself is made
const EXEMPT = ["extensions/devtools/", "extensions/_shared/src/plain.ts"];

/** The text between the parenthesis that opens at `open` and its match (quotes and template strings are skipped). */
function parens(src, open) {
  let d = 0, q = "";
  for (let i = open; i < src.length; i++) {
    const c = src[i];
    if (q) { if (c === "\\") i++; else if (c === q) q = ""; continue; }
    if (c === '"' || c === "'" || c === "`") { q = c; continue; }
    if (c === "(") d++; else if (c === ")" && --d === 0) return src.slice(open + 1, i);
  }
  return src.slice(open + 1);
}
/** The statement or block that follows `if (!X.ok)`: a brace block, or everything up to the next `;`. */
function afterNotOk(src, from) {
  let i = from; while (/\s/.test(src[i] ?? "")) i++;
  if (src[i] === "{") { let d = 0; for (let k = i; k < src.length; k++) { if (src[k] === "{") d++; else if (src[k] === "}" && --d === 0) return src.slice(i, k + 1); } return src.slice(i); }
  const e = src.indexOf(";", i); return src.slice(i, e < 0 ? undefined : e + 1);
}
const FIXED = /^\s*(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`[^`$]*`)\s*$/; // a fixed sentence: no variable in it
const SERVER_TEXT = /\b\w+\??\.(?:status|statusText)\b|\b(?:j|x|e|err|body|data|res|resp|response)\??\.(?:message|hint|code|error)\b/; // an error text built from a response
/** What a source file does by hand that failedRequest does: any name for the response, the block on the next line, any shape of the error. */
export function scan(f, src) {
  if (EXEMPT.some((x) => f.includes(x))) return [];
  const calls = /\b(?:api\.fetch|fetchApi|\bfetch)\(/.test(src);
  if (!calls) return [];
  const out = [];
  const ok = /failedRequest\(|retryAfterSeconds\(/;
  const errors = (text) => [...text.matchAll(/new\s+(Api)?Error\s*\(/g)].map((m) => ({ api: !!m[1], arg: parens(text, m.index + m[0].length - 1) })).filter((e) => !FIXED.test(e.arg)); // a fixed sentence is allowed anywhere
  for (const m of src.matchAll(/!\s*(\w+)\.ok\b\s*\)?/g)) {
    const body = afterNotOk(src, m.index + m[0].length);
    if (errors(body).some((e) => !(e.api && ok.test(src))) && !ok.test(body)) out.push(`${f}: a failed response (${m[1]}.ok) becomes an error by hand`);
  }
  for (const m of src.matchAll(/new\s+(Api)?Error\s*\(/g)) {
    const arg = parens(src, m.index + m[0].length - 1);
    if (!FIXED.test(arg) && SERVER_TEXT.test(arg) && !(m[1] && ok.test(src))) out.push(`${f}: an error text built from a response: new Error(${arg.slice(0, 60)})`);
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
