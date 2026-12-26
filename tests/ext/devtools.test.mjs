// Unit tests for the pure logic of the developer tools extension (extensions/devtools): curl export without secrets, trace links,
// schema form fields and input coercion, redaction summary, bundle classification, config rows.
import { test } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const out = join(mkdtempSync(join(tmpdir(), "devtools-logic-")), "logic.mjs");
await build({ entryPoints: [join(root, "extensions/devtools/web/src/logic.ts")], outfile: out, bundle: true, format: "esm", logLevel: "silent" });
const L = await import(pathToFileURL(out).href);

const req = { at: 1, method: "POST", path: "/v1/datasources?q&limit", status: 201, ms: 5, requestId: "r1", traceId: "0123456789abcdef0123456789abcdef", source: "shell" };

test("curl has no secret: token variable, VALUE placeholders, body file, idempotency key, trace id", () => {
  const c = L.toCurl(req, "http://127.0.0.1:9/", "/p");
  assert.match(c, /-X POST 'http:\/\/127\.0\.0\.1:9\/p\/v1\/datasources\?q=VALUE&limit=VALUE'/);
  assert.match(c, /Authorization: Bearer \$NEBULA_TOKEN/);
  assert.match(c, /Idempotency-Key: \$\(uuidgen\)/);
  assert.match(c, /--data '@body\.json'/);
  assert.match(c, /traceparent: 00-0123456789abcdef0123456789abcdef-/);
  assert.doesNotMatch(L.toCurl({ ...req, method: "GET" }, "http://h"), /--data|Idempotency/);
  // a path that tries to break out of the quoting is quoted
  assert.match(L.toCurl({ ...req, path: "/v1/x'; rm -rf /" }, "http://h"), /'http:\/\/h\/v1\/x'\\''; rm -rf \/'/);
});

test("trace link: template needs http(s) and {traceId}; ids must be 32 hex; javascript: is refused", () => {
  const id = req.traceId;
  assert.equal(L.traceLink("http://jaeger:16686/trace/{traceId}", id), `http://jaeger:16686/trace/${id}`);
  assert.equal(L.traceLink("javascript:alert({traceId})", id), "");
  assert.equal(L.traceLink("http://x/trace", id), "");
  assert.equal(L.traceLink("http://x/{traceId}", "nothex"), "");
  assert.equal(L.traceLink("", id), "");
});

test("schema form: one field per property, enums, booleans, numbers with bounds, nested as JSON; input is coerced and validated", () => {
  const f = L.fieldsOf({ type: "object", required: ["id", "n"], properties: { id: { type: "string" }, n: { type: "integer", minimum: 1, maximum: 5 }, on: { type: "boolean" }, k: { enum: ["a", "b"] }, o: { type: "object" } } });
  assert.deepEqual(f.map((x) => [x.name, x.type, x.required]), [["id", "string", true], ["n", "number", true], ["on", "boolean", false], ["k", "enum", false], ["o", "json", false]]);
  assert.deepEqual(L.inputFrom(f, { id: "x", n: "3", on: true, k: "a", o: '{"a":1}' }), { id: "x", n: 3, on: true, k: "a", o: { a: 1 } });
  assert.deepEqual(L.inputFrom(f, { id: " x ", n: "3" }), { id: " x ", n: 3 }, "empty optionals are left out");
  assert.throws(() => L.inputFrom(f, { n: "3" }), /id is required/);
  assert.throws(() => L.inputFrom(f, { id: "x", n: "abc" }), /must be a number/);
  assert.throws(() => L.inputFrom(f, { id: "x", n: "1", o: "{" }), /valid JSON/);
  assert.deepEqual(L.fieldsOf(undefined), []);
});

test("redaction summary counts the controls the context flagged", () => {
  const r = L.redactionSummary({ visible: { controls: [{ testid: "a" }, { testid: "pw", redacted: true }, { testid: "b", redacted: false }] } });
  assert.equal(r.total, 3); assert.deepEqual(r.redacted.map((c) => c.testid), ["pw"]);
  assert.deepEqual(L.redactionSummary(null), { redacted: [], total: 0 });
});

test("bundles: classified by path, other origins dropped, largest first", () => {
  const e = (name, enc, dec = enc * 3) => ({ name, initiatorType: "script", transferSize: enc, encodedBodySize: enc, decodedBodySize: dec, duration: 12.4 });
  const b = L.bundles([e("http://h/_shell/app.js", 1000), e("http://h/_shell/shell.css", 500), e("http://h/_ext/nebula.hello/web/index.js?v=1", 3000), e("http://h/v1/boot", 40), e("http://evil/x.js", 9999)], "http://h");
  assert.deepEqual(b.map((x) => [x.name, x.kind]), [["/_ext/nebula.hello/web/index.js", "extension"], ["/_shell/app.js", "shell"], ["/_shell/shell.css", "style"], ["/v1/boot", "api"]]);
});

test("config rows: filter by text and layer; a secret is [redacted] whatever the server sent", () => {
  const items = [{ key: "a.b", value: 1, source: "file", secret: false }, { key: "z.token", value: "hunter2", default: "x", source: "env", secret: true }, { key: "a.c", value: 2, source: "default", secret: false, description: "Beta thing" }];
  assert.deepEqual(L.configRows(items, "", "").map((c) => c.key), ["a.b", "a.c", "z.token"]);
  assert.deepEqual(L.configRows(items, "beta", "").map((c) => c.key), ["a.c"]);
  assert.deepEqual(L.configRows(items, "", "env").map((c) => c.value), ["[redacted]"]);
  assert.doesNotMatch(JSON.stringify(L.configRows(items, "", "")), /hunter2/);
  // a key that merely looks like a credential is masked too, even when the server did not flag it
  const odd = L.configRows([{ key: "db.password", value: "pw-sentinel", source: "file", secret: false }, { key: "x.api_key", value: "k-sentinel", source: "env", secret: false }, { key: "x.name", value: "visible", source: "env", secret: false }], "", "");
  assert.deepEqual(odd.map((c) => c.value), ["[redacted]", "[redacted]", "visible"]);
  assert.doesNotMatch(JSON.stringify(odd), /sentinel/);
});

test("isError: 4xx, 5xx and failed fetches", () => {
  assert.equal(L.isError({ status: 0 }), true); assert.equal(L.isError({ status: 404 }), true); assert.equal(L.isError({ status: 200 }), false);
});
