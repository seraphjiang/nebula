// R126-02: every extension that turns a failed ctx.api.fetch response into an error does it with failedRequest (_shared/src/plain.ts), so the error carries the
// status and the Retry-After wait, and a rate refusal (429) reads the same plain sentence and counts down on Try again everywhere. A source scan: a new hand-rolled
// `new Error(... request failed (${r.status}) ...)` or `Object.assign(new Error(` on a response fails here.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const walk = (d) => readdirSync(d).flatMap((n) => { const p = join(d, n); return statSync(p).isDirectory() ? (n === "node_modules" ? [] : walk(p)) : /\.tsx?$/.test(n) ? [p] : []; });
const files = readdirSync(join(root, "extensions")).filter((e) => { try { return statSync(join(root, "extensions", e, "web/src")).isDirectory(); } catch { return false; } })
  .flatMap((e) => walk(join(root, "extensions", e, "web/src")).map((f) => ({ ext: e, f, src: readFileSync(f, "utf8") })));

test("no extension builds an error from a failed response by hand", () => {
  const bad = files.filter(({ src }) => /new Error\([^)]*(?:equest failed|Could not send)\s*\(\$\{[a-z]+\.status\}/i.test(src) || /new ApiError\(\s*res\.status\b/.test(src) && !/retryAfterSeconds/.test(src));
  assert.deepEqual(bad.map((b) => b.f.replace(root + "/", "")), []);
});

test("every request client that reads a failed response uses failedRequest (or carries the wait itself)", () => {
  // a file that calls ctx.api.fetch and tests `!r.ok` / `!res.ok` must throw through failedRequest, or return the status to its caller (the helpers that only look)
  const offenders = [];
  // the developer tools show the raw path, status and code on purpose (they are for people who read API errors): the one exemption
  const EXEMPT = ["extensions/devtools/"];
  for (const { f, src } of files) {
    if (EXEMPT.some((x) => f.includes(x))) continue;
    if (!/api\.fetch\(/.test(src) && !/fetchApi\(/.test(src)) continue;
    if (!/throw[^;\n]*(?:new Error|Object\.assign\(new Error)/.test(src.split("\n").filter((l) => /!r\.ok|!res\.ok/.test(l)).join("\n")) && true) continue;
    offenders.push(f.replace(root + "/", ""));
  }
  assert.deepEqual(offenders, []);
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
